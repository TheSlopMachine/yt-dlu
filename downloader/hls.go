package downloader

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/TheSlopMachine/yt-dlu/cache"
	"github.com/TheSlopMachine/yt-dlu/extract/manifest"
	"github.com/TheSlopMachine/yt-dlu/media"
	"github.com/TheSlopMachine/yt-dlu/transport"
)

const (
	defaultHLSMaxBodyBytes = 16 << 20 // 16 MiB safety cap per playlist
	defaultHLSPollFallback = 2 * time.Second
)

// HLSDownloader downloads HLS (m3u8) VOD, EVENT, and LIVE playlists in pure Go.
// It supports AES-128 CBC decryption natively and fails closed on DRM schemes.
type HLSDownloader struct {
	client transport.Doer
}

// NewHLSDownloader constructs an HLS downloader backed by client.
func NewHLSDownloader(client transport.Doer) *HLSDownloader {
	return &HLSDownloader{client: client}
}

// Name returns the downloader identifier.
func (downloader *HLSDownloader) Name() string { return "hls" }

// Protocols returns supported canonical protocols.
func (downloader *HLSDownloader) Protocols() []media.Protocol {
	return []media.Protocol{media.ProtocolHLS}
}

// Capabilities describes HLSDownloader's runtime guarantees.
func (downloader *HLSDownloader) Capabilities() media.Capabilities {
	return media.Capabilities{
		SupportsPipe:   true,
		SupportsResume: true,
		SupportsLive:   true,
		Idempotent:     true,
	}
}

// Open fetches and parses the HLS playlist and returns a streaming StreamReader.
func (downloader *HLSDownloader) Open(ctx context.Context, request Request) (StreamReader, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if downloader.client == nil {
		return nil, media.New(media.ErrInvalidInput, "hls", request.Format.URL, "HLS downloader requires a non-nil transport.Doer")
	}
	if request.Format.DRMProtected {
		return nil, media.New(media.ErrDRMProtected, "hls", request.Format.URL, "format is DRM-protected and cannot be downloaded")
	}
	if request.Format.URL == "" {
		return nil, media.New(media.ErrInvalidInput, "hls", "", "HLS playlist URL is empty")
	}
	request = request.normalized()

	playlistURL := request.Format.URL
	playlist, err := fetchHLSPlaylist(ctx, downloader.client, playlistURL, request.Format.Headers)
	if err != nil {
		return nil, err
	}
	if playlist.HasDRM {
		return nil, media.New(media.ErrDRMProtected, "hls", playlistURL, "HLS playlist uses unsupported DRM encryption")
	}

	if playlist.IsMaster {
		selected, ok := selectBestHLSVariant(playlist.Variants)
		if !ok {
			return nil, media.New(media.ErrNotFound, "hls", playlistURL, "HLS master playlist contains no playable variants")
		}
		playlistURL = selected.URI
		playlist, err = fetchHLSPlaylist(ctx, downloader.client, playlistURL, request.Format.Headers)
		if err != nil {
			return nil, err
		}
		if playlist.HasDRM {
			return nil, media.New(media.ErrDRMProtected, "hls", playlistURL, "selected HLS variant uses unsupported DRM encryption")
		}
	}

	for _, segment := range playlist.Segments {
		if segment.Key != nil && segment.Key.IsDRM {
			return nil, media.New(media.ErrDRMProtected, "hls", playlistURL, "HLS segment uses unsupported DRM key")
		}
	}

	streamCtx, cancel := context.WithCancel(ctx)
	isLive := !playlist.EndList && (playlist.PlaylistType == manifest.HLSTypeLive || playlist.PlaylistType == manifest.HLSTypeEvent)
	metadata := StreamMetadata{
		Protocol:      media.ProtocolHLS,
		Container:     request.Format.Container,
		TotalBytes:    -1,
		IsLive:        isLive,
		AcceptsRanges: false,
	}

	pipeReader, pipeWriter := io.Pipe()
	reader := &hlsStreamReader{
		pipeReader: pipeReader,
		pipeWriter: pipeWriter,
		cancel:     cancel,
		metadata:   metadata,
		request:    request,
		startedAt:  time.Now(),
		totalSegs:  len(playlist.Segments),
	}

	if isLive {
		go reader.runLive(streamCtx, downloader.client, playlistURL, playlist)
	} else {
		go reader.runVOD(streamCtx, downloader.client, playlist)
	}
	return reader, nil
}

func fetchHLSPlaylist(ctx context.Context, client transport.Doer, rawURL string, headers []media.Header) (*manifest.HLSPlaylist, error) {
	body, err := fetchSmallBytes(ctx, client, rawURL, headers, defaultHLSMaxBodyBytes)
	if err != nil {
		return nil, err
	}
	return manifest.ParseHLS(body, rawURL)
}

func selectBestHLSVariant(variants []manifest.HLSVariant) (manifest.HLSVariant, bool) {
	if len(variants) == 0 {
		return manifest.HLSVariant{}, false
	}
	best := variants[0]
	for _, candidate := range variants[1:] {
		if candidate.Bandwidth > best.Bandwidth {
			best = candidate
		}
	}
	return best, true
}

type hlsStreamReader struct {
	pipeReader *io.PipeReader
	pipeWriter *io.PipeWriter
	cancel     context.CancelFunc
	metadata   StreamMetadata
	request    Request
	startedAt  time.Time

	totalSegs    int
	segmentsDone atomic.Int64
	downloaded   atomic.Int64
	keyGroup     cache.Group
	keyMutex     sync.Mutex
	keys         map[string][]byte
	mapGroup     cache.Group
	mapMutex     sync.Mutex
	maps         map[string][]byte
	closeOnce    sync.Once
}

func (reader *hlsStreamReader) Metadata() StreamMetadata { return reader.metadata }
func (reader *hlsStreamReader) CanSeek() bool            { return false }

func (reader *hlsStreamReader) Seek(_ int64, _ int) (int64, error) {
	return 0, media.New(media.ErrUnsupported, "hls", reader.request.Format.URL, "HLS stream does not support seeking")
}

func (reader *hlsStreamReader) Progress() media.Progress {
	bytesDown := reader.downloaded.Load()
	segsDone := int(reader.segmentsDone.Load())
	progress := buildProgress(bytesDown, -1, time.Since(reader.startedAt).Seconds(), 1)
	progress.SegmentsDone = segsDone
	progress.SegmentsTotal = reader.totalSegs
	return progress
}

func (reader *hlsStreamReader) Read(target []byte) (int, error) {
	count, err := reader.pipeReader.Read(target)
	if count > 0 {
		reader.downloaded.Add(int64(count))
		reader.request.emit(media.EventProgress, "", reader.Progress(), nil)
	}
	if err != nil && !errors.Is(err, io.EOF) && isBrokenPipe(err) {
		_ = reader.Close()
		return count, media.Wrap(media.ErrCanceled, "hls", reader.request.Format.URL, "HLS pipe closed by reader", err)
	}
	return count, err
}

func (reader *hlsStreamReader) Close() error {
	var closeErr error
	reader.closeOnce.Do(func() {
		reader.cancel()
		closeErr = reader.pipeReader.Close()
		_ = reader.pipeWriter.Close()
	})
	return closeErr
}

func (reader *hlsStreamReader) runVOD(ctx context.Context, client transport.Doer, playlist *manifest.HLSPlaylist) {
	segments := playlist.Segments
	if len(segments) == 0 {
		_ = reader.pipeWriter.Close()
		return
	}

	window := reader.request.Concurrency
	if window < 1 {
		window = 1
	}
	if window > len(segments) {
		window = len(segments)
	}

	type segmentOutcome struct {
		data []byte
		err  error
	}

	var mutex sync.Mutex
	condition := sync.NewCond(&mutex)
	results := make(map[int]segmentOutcome, window)
	nextSchedule := 0
	nextEmit := 0
	var fatalErr error

	workerCtx, cancelWorkers := context.WithCancel(ctx)
	defer cancelWorkers()

	var waitGroup sync.WaitGroup
	for worker := 0; worker < window; worker++ {
		waitGroup.Add(1)
		go func() {
			defer waitGroup.Done()
			for {
				mutex.Lock()
				for fatalErr == nil && nextSchedule < len(segments) && nextSchedule-nextEmit >= window {
					condition.Wait()
				}
				if fatalErr != nil || nextSchedule >= len(segments) {
					mutex.Unlock()
					return
				}
				index := nextSchedule
				nextSchedule++
				mutex.Unlock()

				data, err := reader.fetchHLSSegment(workerCtx, client, segments[index])
				mutex.Lock()
				if err != nil {
					if fatalErr == nil {
						fatalErr = err
						cancelWorkers()
					}
				} else {
					results[index] = segmentOutcome{data: data}
				}
				condition.Broadcast()
				mutex.Unlock()
			}
		}()
	}

	var lastMapKey string
	var skippedBytes int64
	var writeErr error

	for nextEmit < len(segments) {
		mutex.Lock()
		for {
			if outcome, ready := results[nextEmit]; ready {
				delete(results, nextEmit)
				segment := segments[nextEmit]
				nextEmit++
				condition.Broadcast()
				mutex.Unlock()

				if segment.Discontinuity {
					lastMapKey = ""
					reader.request.emit(media.EventProgress, "HLS discontinuity encountered", reader.Progress(), nil)
				}
				if segment.Map != nil {
					mapKey := mapCacheKey(segment.Map)
					if mapKey != lastMapKey {
						mapBytes, mapErr := reader.fetchHLSMap(workerCtx, client, segment.Map)
						if mapErr != nil {
							writeErr = mapErr
							break
						}
						if err := writeAllWithSkip(reader.pipeWriter, mapBytes, &skippedBytes, reader.request.StartByte); err != nil {
							writeErr = err
							break
						}
						lastMapKey = mapKey
					}
				}
				if err := writeAllWithSkip(reader.pipeWriter, outcome.data, &skippedBytes, reader.request.StartByte); err != nil {
					writeErr = err
					break
				}
				reader.segmentsDone.Add(1)
				break
			}
			if fatalErr != nil {
				writeErr = fatalErr
				mutex.Unlock()
				break
			}
			condition.Wait()
		}
		if writeErr != nil {
			cancelWorkers()
			mutex.Lock()
			condition.Broadcast()
			mutex.Unlock()
			break
		}
	}

	waitGroup.Wait()
	if writeErr != nil {
		_ = reader.pipeWriter.CloseWithError(writeErr)
		return
	}
	_ = reader.pipeWriter.Close()
}

func (reader *hlsStreamReader) runLive(ctx context.Context, client transport.Doer, playlistURL string, initial *manifest.HLSPlaylist) {
	current := initial
	lastSequence := int64(-1)
	var lastMapKey string
	var skippedBytes int64

	// Start near the live edge (last 3 segments) when a sliding window has many items.
	if current.PlaylistType == manifest.HLSTypeLive && len(current.Segments) > 3 {
		lastSequence = current.Segments[len(current.Segments)-3].Sequence - 1
	}

	for {
		if ctx.Err() != nil {
			_ = reader.pipeWriter.CloseWithError(media.Wrap(media.ErrCanceled, "hls", playlistURL, "live HLS canceled", ctx.Err()))
			return
		}
		fetchedNew := false
		for _, segment := range current.Segments {
			if segment.Sequence <= lastSequence {
				continue
			}
			fetchedNew = true
			if segment.Key != nil && segment.Key.IsDRM {
				_ = reader.pipeWriter.CloseWithError(media.New(media.ErrDRMProtected, "hls", playlistURL, "live HLS segment uses unsupported DRM key"))
				return
			}
			if segment.Discontinuity {
				lastMapKey = ""
				reader.request.emit(media.EventProgress, "HLS discontinuity encountered", reader.Progress(), nil)
			}
			if segment.Map != nil {
				mapKey := mapCacheKey(segment.Map)
				if mapKey != lastMapKey {
					mapBytes, mapErr := reader.fetchHLSMap(ctx, client, segment.Map)
					if mapErr != nil {
						_ = reader.pipeWriter.CloseWithError(mapErr)
						return
					}
					if err := writeAllWithSkip(reader.pipeWriter, mapBytes, &skippedBytes, reader.request.StartByte); err != nil {
						_ = reader.pipeWriter.CloseWithError(err)
						return
					}
					lastMapKey = mapKey
				}
			}
			data, err := reader.fetchHLSSegment(ctx, client, segment)
			if err != nil {
				_ = reader.pipeWriter.CloseWithError(err)
				return
			}
			if err := writeAllWithSkip(reader.pipeWriter, data, &skippedBytes, reader.request.StartByte); err != nil {
				_ = reader.pipeWriter.CloseWithError(err)
				return
			}
			lastSequence = segment.Sequence
			reader.segmentsDone.Add(1)
		}

		if current.EndList {
			_ = reader.pipeWriter.Close()
			return
		}

		pollDelay := defaultHLSPollFallback
		if current.TargetDuration > 0 {
			pollDelay = time.Duration(current.TargetDuration * float64(time.Second) / 2)
			if pollDelay < 250*time.Millisecond {
				pollDelay = 250 * time.Millisecond
			}
		}
		if fetchedNew {
			pollDelay = pollDelay / 2
		}
		if err := sleepTimer(ctx, pollDelay); err != nil {
			_ = reader.pipeWriter.CloseWithError(err)
			return
		}
		updated, err := fetchHLSPlaylist(ctx, client, playlistURL, reader.request.Format.Headers)
		if err != nil {
			_ = reader.pipeWriter.CloseWithError(err)
			return
		}
		if updated.HasDRM {
			_ = reader.pipeWriter.CloseWithError(media.New(media.ErrDRMProtected, "hls", playlistURL, "live HLS playlist switched to DRM"))
			return
		}
		current = updated
	}
}

func (reader *hlsStreamReader) fetchHLSSegment(ctx context.Context, client transport.Doer, segment manifest.HLSSegment) ([]byte, error) {
	var startByte, endByte int64
	hasRange := false
	if segment.ByteRange != nil && segment.ByteRange.Length > 0 {
		hasRange = true
		startByte = segment.ByteRange.Offset
		endByte = startByte + segment.ByteRange.Length - 1
	}

	rawBytes, err := fetchSegmentWithRetry(ctx, client, segment.URI, reader.request.Format.Headers, startByte, endByte, hasRange, reader.request.MaxRetries)
	if err != nil {
		return nil, err
	}

	if segment.Key != nil && segment.Key.Method == manifest.HLSKeyAES128 {
		keyBytes, keyErr := reader.fetchHLSKey(ctx, client, segment.Key.URI)
		if keyErr != nil {
			return nil, keyErr
		}
		iv, ivErr := resolveHLSIV(segment.Key.IV, segment.Sequence)
		if ivErr != nil {
			return nil, ivErr
		}
		return decryptAES128CBC(rawBytes, keyBytes, iv, segment.URI)
	}
	return rawBytes, nil
}

func (reader *hlsStreamReader) fetchHLSKey(ctx context.Context, client transport.Doer, keyURI string) ([]byte, error) {
	reader.keyMutex.Lock()
	if reader.keys != nil {
		if existing, ok := reader.keys[keyURI]; ok {
			reader.keyMutex.Unlock()
			return existing, nil
		}
	}
	reader.keyMutex.Unlock()

	value, _, err := reader.keyGroup.Do(ctx, keyURI, func(callCtx context.Context) (any, error) {
		keyData, fetchErr := fetchSmallBytes(callCtx, client, keyURI, reader.request.Format.Headers, 1024)
		if fetchErr != nil {
			return nil, fetchErr
		}
		if len(keyData) != 16 {
			return nil, media.New(media.ErrProtocol, "hls", keyURI, fmt.Sprintf("expected 16-byte AES-128 key, got %d bytes", len(keyData)))
		}
		reader.keyMutex.Lock()
		if reader.keys == nil {
			reader.keys = make(map[string][]byte)
		}
		reader.keys[keyURI] = keyData
		reader.keyMutex.Unlock()
		return keyData, nil
	})
	if err != nil {
		return nil, err
	}
	return value.([]byte), nil
}

func (reader *hlsStreamReader) fetchHLSMap(ctx context.Context, client transport.Doer, mapEntry *manifest.HLSMap) ([]byte, error) {
	cacheKey := mapCacheKey(mapEntry)
	reader.mapMutex.Lock()
	if reader.maps != nil {
		if existing, ok := reader.maps[cacheKey]; ok {
			reader.mapMutex.Unlock()
			return existing, nil
		}
	}
	reader.mapMutex.Unlock()

	value, _, err := reader.mapGroup.Do(ctx, cacheKey, func(callCtx context.Context) (any, error) {
		var startByte, endByte int64
		hasRange := false
		if mapEntry.ByteRange != nil && mapEntry.ByteRange.Length > 0 {
			hasRange = true
			startByte = mapEntry.ByteRange.Offset
			endByte = startByte + mapEntry.ByteRange.Length - 1
		}
		data, fetchErr := fetchSegmentWithRetry(callCtx, client, mapEntry.URI, reader.request.Format.Headers, startByte, endByte, hasRange, reader.request.MaxRetries)
		if fetchErr != nil {
			return nil, fetchErr
		}
		reader.mapMutex.Lock()
		if reader.maps == nil {
			reader.maps = make(map[string][]byte)
		}
		reader.maps[cacheKey] = data
		reader.mapMutex.Unlock()
		return data, nil
	})
	if err != nil {
		return nil, err
	}
	return value.([]byte), nil
}

func mapCacheKey(entry *manifest.HLSMap) string {
	if entry.ByteRange == nil {
		return entry.URI
	}
	return fmt.Sprintf("%s@%d:%d", entry.URI, entry.ByteRange.Offset, entry.ByteRange.Length)
}

func resolveHLSIV(rawIV string, sequence int64) ([]byte, error) {
	iv := make([]byte, aes.BlockSize)
	if rawIV == "" {
		binary.BigEndian.PutUint64(iv[8:], uint64(sequence))
		return iv, nil
	}
	cleaned := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(rawIV)), "0x")
	decoded, err := hex.DecodeString(cleaned)
	if err != nil || len(decoded) != aes.BlockSize {
		return nil, media.New(media.ErrProtocol, "hls", "", "invalid AES-128 IV in HLS playlist")
	}
	return decoded, nil
}

func decryptAES128CBC(ciphertext, key, iv []byte, rawURL string) ([]byte, error) {
	if len(ciphertext) == 0 || len(ciphertext)%aes.BlockSize != 0 {
		return nil, media.New(media.ErrProtocol, "hls", rawURL, "AES-128 segment length is not a multiple of block size")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, media.Wrap(media.ErrProtocol, "hls", rawURL, "failed creating AES-128 cipher", err)
	}
	plaintext := make([]byte, len(ciphertext))
	mode := cipher.NewCBCDecrypter(block, iv)
	mode.CryptBlocks(plaintext, ciphertext)
	return unpadPKCS7(plaintext, rawURL)
}

func unpadPKCS7(data []byte, rawURL string) ([]byte, error) {
	if len(data) == 0 {
		return nil, media.New(media.ErrProtocol, "hls", rawURL, "empty decrypted AES-128 payload")
	}
	padding := int(data[len(data)-1])
	if padding == 0 || padding > aes.BlockSize || padding > len(data) {
		return nil, media.New(media.ErrProtocol, "hls", rawURL, "invalid PKCS#7 padding in AES-128 segment")
	}
	for index := len(data) - padding; index < len(data); index++ {
		if int(data[index]) != padding {
			return nil, media.New(media.ErrProtocol, "hls", rawURL, "corrupt PKCS#7 padding in AES-128 segment")
		}
	}
	return data[:len(data)-padding], nil
}

func fetchSmallBytes(ctx context.Context, client transport.Doer, rawURL string, headers []media.Header, limit int64) ([]byte, error) {
	httpRequest, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, media.Wrap(media.ErrInvalidInput, "downloader", rawURL, "invalid URL", err)
	}
	for _, header := range headers {
		httpRequest.Header.Add(header.Name, header.Value)
	}
	response, err := client.Do(httpRequest)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, mapHTTPStatusError(rawURL, response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return nil, media.Wrap(media.ErrProtocol, "downloader", rawURL, "failed reading response body", err)
	}
	if int64(len(data)) > limit {
		return nil, media.New(media.ErrProtocol, "downloader", rawURL, "manifest or key exceeded size limit")
	}
	return data, nil
}

func fetchSegmentWithRetry(
	ctx context.Context,
	client transport.Doer,
	rawURL string,
	headers []media.Header,
	startByte, endByte int64,
	hasRange bool,
	maxRetries int,
) ([]byte, error) {
	format := media.Format{URL: rawURL, Headers: headers}
	for attempt := 0; attempt <= maxRetries; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, media.Wrap(media.ErrCanceled, "downloader", rawURL, "segment fetch canceled", err)
		}
		httpRequest, err := buildRangeRequest(ctx, format, startByte, endByte, hasRange)
		if err != nil {
			return nil, err
		}
		response, err := client.Do(httpRequest)
		if err != nil {
			if attempt < maxRetries && isRetryableTransportError(err) {
				if sleepErr := sleepBackoff(ctx, attempt); sleepErr != nil {
					return nil, sleepErr
				}
				continue
			}
			return nil, err
		}
		if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusPartialContent {
			status := response.StatusCode
			_ = response.Body.Close()
			if isTransientStatus(status) && attempt < maxRetries {
				if sleepErr := sleepBackoff(ctx, attempt); sleepErr != nil {
					return nil, sleepErr
				}
				continue
			}
			return nil, mapHTTPStatusError(rawURL, status)
		}
		data, readErr := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if readErr != nil {
			if attempt < maxRetries && isRetryableTransportError(readErr) {
				if sleepErr := sleepBackoff(ctx, attempt); sleepErr != nil {
					return nil, sleepErr
				}
				continue
			}
			return nil, media.Wrap(media.ErrProtocol, "downloader", rawURL, "failed reading segment body", readErr)
		}
		return data, nil
	}
	return nil, media.New(media.ErrExhausted, "downloader", rawURL, "exhausted segment retries")
}

func writeAllWithSkip(writer *io.PipeWriter, data []byte, consumed *int64, startOffset int64) error {
	if len(data) == 0 {
		return nil
	}
	if *consumed < startOffset {
		remainingSkip := startOffset - *consumed
		if remainingSkip >= int64(len(data)) {
			*consumed += int64(len(data))
			return nil
		}
		data = data[remainingSkip:]
		*consumed += remainingSkip
	}
	_, err := bytes.NewReader(data).WriteTo(writer)
	if err != nil {
		return err
	}
	*consumed += int64(len(data))
	return nil
}

func sleepTimer(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return media.Wrap(media.ErrCanceled, "downloader", "", "poll wait canceled", ctx.Err())
	case <-timer.C:
		return nil
	}
}
