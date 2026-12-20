package downloader

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/TheSlopMachine/yt-dlu/media"
	"github.com/TheSlopMachine/yt-dlu/transport"
)

const mhtmlBoundary = "yt-dlu-storyboard-boundary"

// MHTMLDownloader streams storyboard/tiled image URLs into an RFC 2557 MHTML archive
// without buffering the entire archive in memory.
type MHTMLDownloader struct {
	client transport.Doer
}

// NewMHTMLDownloader constructs an MHTML storyboard downloader backed by client.
func NewMHTMLDownloader(client transport.Doer) *MHTMLDownloader {
	return &MHTMLDownloader{client: client}
}

// Name returns the downloader identifier.
func (downloader *MHTMLDownloader) Name() string { return "mhtml" }

// Protocols returns supported canonical protocols.
func (downloader *MHTMLDownloader) Protocols() []media.Protocol {
	return []media.Protocol{media.ProtocolMHTML}
}

// Capabilities describes MHTMLDownloader's runtime guarantees.
func (downloader *MHTMLDownloader) Capabilities() media.Capabilities {
	return media.Capabilities{
		SupportsPipe: true,
		Idempotent:   true,
	}
}

// Open streams an RFC 2557 multipart/related MHTML document containing request.Format.URL.
func (downloader *MHTMLDownloader) Open(ctx context.Context, request Request) (StreamReader, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if downloader.client == nil {
		return nil, media.New(media.ErrInvalidInput, "mhtml", request.Format.URL, "MHTML downloader requires a non-nil transport.Doer")
	}
	if request.Format.URL == "" {
		return nil, media.New(media.ErrInvalidInput, "mhtml", "", "MHTML source URL is empty")
	}
	request = request.normalized()

	urls := strings.Split(request.Format.URL, "\n")
	cleaned := make([]string, 0, len(urls))
	for _, item := range urls {
		trimmed := strings.TrimSpace(item)
		if trimmed != "" {
			cleaned = append(cleaned, trimmed)
		}
	}
	if len(cleaned) == 0 {
		return nil, media.New(media.ErrInvalidInput, "mhtml", "", "MHTML source URL list is empty")
	}

	streamCtx, cancel := context.WithCancel(ctx)
	pipeReader, pipeWriter := io.Pipe()
	reader := &mhtmlStreamReader{
		pipeReader: pipeReader,
		pipeWriter: pipeWriter,
		cancel:     cancel,
		request:    request,
		startedAt:  time.Now(),
		totalTiles: len(cleaned),
		metadata: StreamMetadata{
			Protocol:    media.ProtocolMHTML,
			TotalBytes:  -1,
			ContentType: "multipart/related; boundary=" + mhtmlBoundary,
		},
	}

	go reader.run(streamCtx, downloader.client, cleaned)
	return reader, nil
}

type mhtmlStreamReader struct {
	pipeReader *io.PipeReader
	pipeWriter *io.PipeWriter
	cancel     context.CancelFunc
	request    Request
	metadata   StreamMetadata
	startedAt  time.Time
	totalTiles int
	tilesDone  atomic.Int64
	downloaded atomic.Int64
	closeOnce  sync.Once
}

func (reader *mhtmlStreamReader) Metadata() StreamMetadata { return reader.metadata }
func (reader *mhtmlStreamReader) CanSeek() bool            { return false }

func (reader *mhtmlStreamReader) Seek(_ int64, _ int) (int64, error) {
	return 0, media.New(media.ErrUnsupported, "mhtml", reader.request.Format.URL, "MHTML stream does not support seeking")
}

func (reader *mhtmlStreamReader) Progress() media.Progress {
	progress := buildProgress(reader.downloaded.Load(), -1, time.Since(reader.startedAt).Seconds(), 1)
	progress.SegmentsDone = int(reader.tilesDone.Load())
	progress.SegmentsTotal = reader.totalTiles
	return progress
}

func (reader *mhtmlStreamReader) Read(target []byte) (int, error) {
	count, err := reader.pipeReader.Read(target)
	if count > 0 {
		reader.downloaded.Add(int64(count))
		reader.request.emit(media.EventProgress, "", reader.Progress(), nil)
	}
	if err != nil && !errors.Is(err, io.EOF) && isBrokenPipe(err) {
		_ = reader.Close()
		return count, media.Wrap(media.ErrCanceled, "mhtml", reader.request.Format.URL, "MHTML pipe closed by reader", err)
	}
	return count, err
}

func (reader *mhtmlStreamReader) Close() error {
	var closeErr error
	reader.closeOnce.Do(func() {
		reader.cancel()
		closeErr = reader.pipeReader.Close()
		_ = reader.pipeWriter.Close()
	})
	return closeErr
}

func (reader *mhtmlStreamReader) run(ctx context.Context, client transport.Doer, tileURLs []string) {
	header := fmt.Sprintf(
		"MIME-Version: 1.0\r\nContent-Type: multipart/related; boundary=\"%s\"\r\n\r\n",
		mhtmlBoundary,
	)
	if _, err := io.WriteString(reader.pipeWriter, header); err != nil {
		_ = reader.pipeWriter.CloseWithError(err)
		return
	}

	for index, tileURL := range tileURLs {
		if ctx.Err() != nil {
			_ = reader.pipeWriter.CloseWithError(media.Wrap(media.ErrCanceled, "mhtml", tileURL, "MHTML stream canceled", ctx.Err()))
			return
		}
		httpRequest, err := http.NewRequestWithContext(ctx, http.MethodGet, tileURL, nil)
		if err != nil {
			_ = reader.pipeWriter.CloseWithError(media.Wrap(media.ErrInvalidInput, "mhtml", tileURL, "invalid tile URL", err))
			return
		}
		for _, hdr := range reader.request.Format.Headers {
			httpRequest.Header.Add(hdr.Name, hdr.Value)
		}
		response, err := client.Do(httpRequest)
		if err != nil {
			_ = reader.pipeWriter.CloseWithError(err)
			return
		}
		if response.StatusCode != http.StatusOK {
			status := response.StatusCode
			_ = response.Body.Close()
			_ = reader.pipeWriter.CloseWithError(mapHTTPStatusError(tileURL, status))
			return
		}
		contentType := response.Header.Get("Content-Type")
		if contentType == "" {
			contentType = mime.TypeByExtension(path.Ext(httpRequest.URL.Path))
		}
		if contentType == "" {
			contentType = "application/octet-stream"
		}

		partHeader := fmt.Sprintf(
			"--%s\r\nContent-ID: <tile-%d>\r\nContent-Location: %s\r\nContent-Type: %s\r\nContent-Transfer-Encoding: base64\r\n\r\n",
			mhtmlBoundary, index, tileURL, contentType,
		)
		if _, err := io.WriteString(reader.pipeWriter, partHeader); err != nil {
			_ = response.Body.Close()
			_ = reader.pipeWriter.CloseWithError(err)
			return
		}

		encoder := base64.NewEncoder(base64.StdEncoding, reader.pipeWriter)
		_, copyErr := io.Copy(encoder, response.Body)
		closeEncErr := encoder.Close()
		_ = response.Body.Close()
		if copyErr != nil {
			_ = reader.pipeWriter.CloseWithError(copyErr)
			return
		}
		if closeEncErr != nil {
			_ = reader.pipeWriter.CloseWithError(closeEncErr)
			return
		}
		if _, err := io.WriteString(reader.pipeWriter, "\r\n"); err != nil {
			_ = reader.pipeWriter.CloseWithError(err)
			return
		}
		reader.tilesDone.Add(1)
	}

	if _, err := fmt.Fprintf(reader.pipeWriter, "--%s--\r\n", mhtmlBoundary); err != nil {
		_ = reader.pipeWriter.CloseWithError(err)
		return
	}
	_ = reader.pipeWriter.Close()
}
