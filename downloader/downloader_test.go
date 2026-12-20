package downloader

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TheSlopMachine/yt-dlu/media"
	"github.com/TheSlopMachine/yt-dlu/transport"
)

func TestRegistryAliasesAndUnknownProtocol(test *testing.T) {
	client, _ := transport.New(transport.Options{})
	registry := DefaultRegistry(client)

	if _, err := registry.Lookup(media.ProtocolHTTPS); err != nil {
		test.Fatalf("expected https downloader registered: %v", err)
	}
	if _, err := registry.Lookup(media.Protocol("m3u8")); err != nil {
		test.Fatalf("expected alias m3u8 resolved to hls downloader: %v", err)
	}
	if _, err := registry.Lookup(media.Protocol("mpd")); err != nil {
		test.Fatalf("expected alias mpd resolved to dash downloader: %v", err)
	}
	if _, err := registry.Lookup(media.Protocol("rtmp")); err != nil {
		test.Fatalf("expected external ffmpeg delegate for rtmp, got %v", err)
	}
	if _, err := registry.Lookup(media.Protocol("ftp")); !errors.Is(err, media.ErrUnsupported) {
		test.Fatalf("expected ErrUnsupported for unregistered ftp, got %v", err)
	}
	if protocols := registry.Protocols(); len(protocols) != 10 {
		test.Fatalf("expected 10 registered protocols, got %v", protocols)
	}
}

func TestHTTPDownloaderRejectsDRM(test *testing.T) {
	client, _ := transport.New(transport.Options{})
	httpDownloader := NewHTTPDownloader(client)
	_, err := httpDownloader.Open(context.Background(), Request{
		Format: media.Format{
			ID:           "drm-1",
			URL:          "https://example.com/protected.mp4",
			Protocol:     media.ProtocolHTTPS,
			DRMProtected: true,
		},
	})
	if !errors.Is(err, media.ErrDRMProtected) {
		test.Fatalf("expected ErrDRMProtected, got %v", err)
	}
}

func TestChunkedDownloadOutOfOrderReassemblyAndBackpressure(test *testing.T) {
	payload := make([]byte, 1024*16)
	for index := range payload {
		payload[index] = byte(index % 251)
	}

	var maxInFlight atomic.Int32
	var currentInFlight atomic.Int32
	var chunkRequests atomic.Int32

	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		rangeHeader := request.Header.Get("Range")
		if rangeHeader == "" {
			writer.Header().Set("Accept-Ranges", "bytes")
			writer.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			writer.WriteHeader(http.StatusOK)
			_, _ = writer.Write(payload)
			return
		}
		chunkRequests.Add(1)
		inFlight := currentInFlight.Add(1)
		for {
			observed := maxInFlight.Load()
			if inFlight <= observed || maxInFlight.CompareAndSwap(observed, inFlight) {
				break
			}
		}
		defer currentInFlight.Add(-1)

		start, end, ok := parseTestRange(rangeHeader)
		if !ok || end >= len(payload) {
			writer.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		// Delay earlier chunks so later chunks finish out of order.
		if start == 0 {
			time.Sleep(40 * time.Millisecond)
		}
		slice := payload[start : end+1]
		writer.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
		writer.Header().Set("Content-Length", strconv.Itoa(len(slice)))
		writer.WriteHeader(http.StatusPartialContent)
		_, _ = writer.Write(slice)
	}))
	defer server.Close()

	client, _ := transport.New(transport.Options{})
	httpDownloader := NewHTTPDownloader(client)

	stream, err := httpDownloader.Open(context.Background(), Request{
		Format: media.Format{
			ID:       "fmt-1",
			URL:      server.URL,
			Protocol: media.ProtocolHTTP,
		},
		Mode:           ModeStream,
		Concurrency:    4,
		ChunkBytes:     1024,
		BufferBytes:    3 * 1024, // Hard cap of 3 slots.
		ChunkThreshold: 1024,
	})
	if err != nil {
		test.Fatalf("Open failed: %v", err)
	}
	defer func() { _ = stream.Close() }()

	if stream.CanSeek() {
		test.Fatalf("chunked pipe stream must not report CanSeek=true")
	}
	// Pause briefly before reading so backpressure bounds scheduled chunks.
	time.Sleep(80 * time.Millisecond)
	if observed := chunkRequests.Load(); observed > 3 {
		test.Fatalf("backpressure violated: %d chunks requested with 3-slot ring", observed)
	}

	got, err := io.ReadAll(stream)
	if err != nil {
		test.Fatalf("ReadAll failed: %v", err)
	}
	if !bytes.Equal(got, payload) {
		test.Fatalf("reassembled stream mismatch: got %d bytes, want %d", len(got), len(payload))
	}
	if maxInFlight.Load() > 3 {
		test.Fatalf("concurrency exceeded ring window: %d", maxInFlight.Load())
	}
}

func TestSingleflightRefreshOnConcurrent403(test *testing.T) {
	payload := bytes.Repeat([]byte("A"), 8*1024)
	var expired atomic.Bool
	expired.Store(true)

	var refreshCalls atomic.Int32
	var freshServerURL string

	freshServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		rangeHeader := request.Header.Get("Range")
		if rangeHeader == "" {
			writer.Header().Set("Accept-Ranges", "bytes")
			writer.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			writer.WriteHeader(http.StatusOK)
			_, _ = writer.Write(payload)
			return
		}
		start, end, _ := parseTestRange(rangeHeader)
		slice := payload[start : end+1]
		writer.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
		writer.Header().Set("Content-Length", strconv.Itoa(len(slice)))
		writer.WriteHeader(http.StatusPartialContent)
		_, _ = writer.Write(slice)
	}))
	defer freshServer.Close()
	freshServerURL = freshServer.URL

	staleServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Header.Get("Range") == "" {
			writer.Header().Set("Accept-Ranges", "bytes")
			writer.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			writer.WriteHeader(http.StatusOK)
			_, _ = writer.Write(payload)
			return
		}
		if expired.Load() {
			writer.WriteHeader(http.StatusForbidden)
			return
		}
		writer.WriteHeader(http.StatusOK)
	}))
	defer staleServer.Close()

	client, _ := transport.New(transport.Options{})
	httpDownloader := NewHTTPDownloader(client)

	stream, err := httpDownloader.Open(context.Background(), Request{
		Format: media.Format{
			ID:       "expiring-1",
			URL:      staleServer.URL,
			Protocol: media.ProtocolHTTP,
		},
		Concurrency:        4,
		ChunkBytes:         2048,
		BufferBytes:        8192,
		ChunkThreshold:     1024,
		MaxRefreshAttempts: 2,
		Refresh: func(_ context.Context, formatID string) (media.Format, error) {
			refreshCalls.Add(1)
			time.Sleep(30 * time.Millisecond)
			expired.Store(false)
			return media.Format{
				ID:       formatID,
				URL:      freshServerURL,
				Protocol: media.ProtocolHTTP,
			}, nil
		},
	})
	if err != nil {
		test.Fatalf("Open failed: %v", err)
	}
	defer func() { _ = stream.Close() }()

	got, err := io.ReadAll(stream)
	if err != nil {
		test.Fatalf("ReadAll after refresh failed: %v", err)
	}
	if !bytes.Equal(got, payload) {
		test.Fatalf("payload mismatch after URL refresh")
	}
	if calls := refreshCalls.Load(); calls != 1 {
		test.Fatalf("expected exactly 1 singleflight refresh call, got %d", calls)
	}
}

func TestDownloadToFileResumeAndETagRestart(test *testing.T) {
	payload := bytes.Repeat([]byte("0123456789"), 200) // 2,000 bytes
	var etag atomic.Value
	etag.Store(`"v1"`)
	var seenRanges []string
	var mutex sync.Mutex

	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Accept-Ranges", "bytes")
		writer.Header().Set("ETag", etag.Load().(string))
		rangeHeader := request.Header.Get("Range")
		if rangeHeader != "" {
			mutex.Lock()
			seenRanges = append(seenRanges, rangeHeader)
			mutex.Unlock()
			start, _, _ := parseTestRange(rangeHeader)
			slice := payload[start:]
			writer.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(payload)-1, len(payload)))
			writer.Header().Set("Content-Length", strconv.Itoa(len(slice)))
			writer.WriteHeader(http.StatusPartialContent)
			_, _ = writer.Write(slice)
			return
		}
		writer.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		writer.WriteHeader(http.StatusOK)
		_, _ = writer.Write(payload)
	}))
	defer server.Close()

	client, _ := transport.New(transport.Options{})
	httpDownloader := NewHTTPDownloader(client)
	directory := test.TempDir()
	destination := filepath.Join(directory, "video.bin")

	// Seed a valid partial file and sidecar state (with zero secrets).
	if err := os.WriteFile(destination+".part", payload[:500], 0o644); err != nil {
		test.Fatalf("seed .part failed: %v", err)
	}
	if err := writePartState(destination+".part.state", PartState{
		SchemaVersion:  partStateSchemaVersion,
		FormatID:       "fmt-file",
		TotalBytes:     int64(len(payload)),
		CompletedBytes: 500,
		ETag:           `"v1"`,
	}); err != nil {
		test.Fatalf("seed .part.state failed: %v", err)
	}

	result, err := DownloadToFile(context.Background(), httpDownloader, Request{
		Format: media.Format{
			ID:       "fmt-file",
			URL:      server.URL + "?token=secret-should-not-persist",
			Protocol: media.ProtocolHTTP,
		},
		Concurrency: 1,
	}, destination)
	if err != nil {
		test.Fatalf("DownloadToFile resume failed: %v", err)
	}
	if !result.Resumed || result.Restarted || result.Bytes != int64(len(payload)) {
		test.Fatalf("unexpected resume result: %+v", result)
	}
	content, err := os.ReadFile(destination)
	if err != nil || !bytes.Equal(content, payload) {
		test.Fatalf("resumed file content mismatch")
	}
	if _, err := os.Stat(destination + ".part.state"); !os.IsNotExist(err) {
		test.Fatalf("expected .part.state removed after atomic commit")
	}
	mutex.Lock()
	firstRange := seenRanges[0]
	mutex.Unlock()
	if firstRange != "bytes=500-" {
		test.Fatalf("expected resume from byte 500, got %q", firstRange)
	}

	// Now verify ETag mismatch discards stale partial file and restarts cleanly.
	destinationTwo := filepath.Join(directory, "video-restarted.bin")
	etag.Store(`"v2"`)
	_ = os.WriteFile(destinationTwo+".part", bytes.Repeat([]byte("X"), 500), 0o644)
	_ = writePartState(destinationTwo+".part.state", PartState{
		SchemaVersion:  partStateSchemaVersion,
		FormatID:       "fmt-file",
		TotalBytes:     int64(len(payload)),
		CompletedBytes: 500,
		ETag:           `"v1"`,
	})

	restartedResult, err := DownloadToFile(context.Background(), httpDownloader, Request{
		Format: media.Format{
			ID:       "fmt-file",
			URL:      server.URL,
			Protocol: media.ProtocolHTTP,
		},
		Concurrency: 1,
	}, destinationTwo)
	if err != nil {
		test.Fatalf("DownloadToFile restart failed: %v", err)
	}
	if !restartedResult.Restarted || restartedResult.Resumed {
		test.Fatalf("expected Restarted=true Resumed=false, got %+v", restartedResult)
	}
	restartedContent, _ := os.ReadFile(destinationTwo)
	if !bytes.Equal(restartedContent, payload) {
		test.Fatalf("restarted file content mismatch")
	}
}

func TestSequentialReadStallReconnect(test *testing.T) {
	payload := []byte("hello-resumed-stream")
	var attempts atomic.Int32

	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		count := attempts.Add(1)
		writer.Header().Set("Accept-Ranges", "bytes")
		if count == 1 {
			writer.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			writer.WriteHeader(http.StatusOK)
			_, _ = writer.Write(payload[:5])
			if flusher, ok := writer.(http.Flusher); ok {
				flusher.Flush()
			}
			// Stall past deadline without closing.
			time.Sleep(300 * time.Millisecond)
			return
		}
		start, _, _ := parseTestRange(request.Header.Get("Range"))
		slice := payload[start:]
		writer.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(payload)-1, len(payload)))
		writer.Header().Set("Content-Length", strconv.Itoa(len(slice)))
		writer.WriteHeader(http.StatusPartialContent)
		_, _ = writer.Write(slice)
	}))
	defer server.Close()

	client, _ := transport.New(transport.Options{})
	httpDownloader := NewHTTPDownloader(client)

	stream, err := httpDownloader.Open(context.Background(), Request{
		Format: media.Format{
			ID:       "stall-1",
			URL:      server.URL,
			Protocol: media.ProtocolHTTP,
		},
		Concurrency:  1,
		StallTimeout: 60 * time.Millisecond,
		MaxRetries:   2,
	})
	if err != nil {
		test.Fatalf("Open failed: %v", err)
	}
	defer func() { _ = stream.Close() }()

	got, err := io.ReadAll(stream)
	if err != nil {
		test.Fatalf("ReadAll after stall reconnect failed: %v", err)
	}
	if !bytes.Equal(got, payload) {
		test.Fatalf("got %q, want %q", string(got), string(payload))
	}
	if attempts.Load() < 2 {
		test.Fatalf("expected reconnect attempt after stall, got %d", attempts.Load())
	}
}

func TestEarlyCloseCancelsCleanly(test *testing.T) {
	payload := bytes.Repeat([]byte("Z"), 64*1024)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		rangeHeader := request.Header.Get("Range")
		if rangeHeader == "" {
			writer.Header().Set("Accept-Ranges", "bytes")
			writer.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			writer.WriteHeader(http.StatusOK)
			return
		}
		start, end, _ := parseTestRange(rangeHeader)
		slice := payload[start : end+1]
		writer.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
		writer.Header().Set("Content-Length", strconv.Itoa(len(slice)))
		writer.WriteHeader(http.StatusPartialContent)
		_, _ = writer.Write(slice)
	}))
	defer server.Close()

	client, _ := transport.New(transport.Options{})
	httpDownloader := NewHTTPDownloader(client)

	stream, err := httpDownloader.Open(context.Background(), Request{
		Format: media.Format{
			ID:       "close-1",
			URL:      server.URL,
			Protocol: media.ProtocolHTTP,
		},
		Concurrency:    4,
		ChunkBytes:     2048,
		BufferBytes:    8192,
		ChunkThreshold: 1024,
	})
	if err != nil {
		test.Fatalf("Open failed: %v", err)
	}
	buffer := make([]byte, 128)
	if _, err := stream.Read(buffer); err != nil {
		test.Fatalf("initial Read failed: %v", err)
	}
	if err := stream.Close(); err != nil {
		test.Fatalf("Close failed: %v", err)
	}
	// Closing twice must be idempotent.
	if err := stream.Close(); err != nil {
		test.Fatalf("second Close failed: %v", err)
	}
}

func parseTestRange(header string) (int, int, bool) {
	if !strings.HasPrefix(header, "bytes=") {
		return 0, 0, false
	}
	parts := strings.SplitN(strings.TrimPrefix(header, "bytes="), "-", 2)
	start, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0, 0, false
	}
	if len(parts) < 2 || parts[1] == "" {
		return start, 0, true
	}
	end, err := strconv.Atoi(parts[1])
	if err != nil {
		return 0, 0, false
	}
	return start, end, true
}
