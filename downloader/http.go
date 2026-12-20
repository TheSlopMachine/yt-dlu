package downloader

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/TheSlopMachine/yt-dlu/media"
	"github.com/TheSlopMachine/yt-dlu/transport"
)

// HTTPDownloader downloads progressive HTTP and HTTPS streams with optional
// concurrent byte-range chunking and a bounded in-order reorder ring.
type HTTPDownloader struct {
	client transport.Doer
}

// NewHTTPDownloader constructs a progressive HTTP(S) downloader using client.
func NewHTTPDownloader(client transport.Doer) *HTTPDownloader {
	return &HTTPDownloader{client: client}
}

// Name returns the downloader identifier.
func (downloader *HTTPDownloader) Name() string { return "http" }

// Protocols returns supported canonical protocols.
func (downloader *HTTPDownloader) Protocols() []media.Protocol {
	return []media.Protocol{media.ProtocolHTTP, media.ProtocolHTTPS}
}

// Capabilities describes HTTPDownloader's runtime guarantees.
func (downloader *HTTPDownloader) Capabilities() media.Capabilities {
	return media.Capabilities{
		SupportsPipe:   true,
		SupportsResume: true,
		SupportsLive:   true,
		Idempotent:     true,
	}
}

// Open starts a streaming HTTP(S) transfer and returns a pull-based StreamReader.
func (downloader *HTTPDownloader) Open(ctx context.Context, request Request) (StreamReader, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if downloader.client == nil {
		return nil, media.New(media.ErrInvalidInput, "http", request.Format.URL, "HTTP downloader requires a non-nil transport.Doer")
	}
	if request.Format.DRMProtected {
		failure := media.New(media.ErrDRMProtected, "http", request.Format.URL, "format is DRM-protected and cannot be downloaded")
		failure.Hint = "Select a non-DRM format."
		return nil, failure
	}
	if request.Format.URL == "" {
		return nil, media.New(media.ErrInvalidInput, "http", "", "format URL is empty")
	}
	request = request.normalized()
	refresher := newFormatRefresher(request.Format, request.Refresh, request.MaxRefreshAttempts)

	initialResponse, activeFormat, forcedRange, err := downloader.openInitialResponse(ctx, request, refresher)
	if err != nil {
		return nil, err
	}

	metadata := parseStreamMetadata(activeFormat, initialResponse, request.StartByte)
	if request.EndByte > 0 {
		metadata.TotalBytes = request.EndByte - request.StartByte + 1
	}

	streamCtx, cancel := context.WithCancel(ctx)
	useChunked := metadata.AcceptsRanges &&
		metadata.TotalBytes >= request.ChunkThreshold &&
		request.Concurrency > 1 &&
		!metadata.IsLive
	if forcedRange && metadata.AcceptsRanges && metadata.TotalBytes > 0 && !metadata.IsLive {
		// CDNs that reject bare GETs often cap individual byte-range requests (e.g. ~1 MiB).
		if request.ChunkBytes > maxForcedRangeBytes {
			request.ChunkBytes = maxForcedRangeBytes
		}
		useChunked = true
	}

	if useChunked {
		// Close the probe body; chunk workers fetch exact bounded ranges.
		_ = initialResponse.Body.Close()
		rangeEnd := request.StartByte + metadata.TotalBytes - 1
		return newChunkedStreamReader(streamCtx, cancel, downloader.client, request, refresher, metadata, request.StartByte, rangeEnd), nil
	}

	return newSequentialStreamReader(streamCtx, cancel, downloader.client, request, refresher, metadata, initialResponse.Body, request.StartByte), nil
}

const maxForcedRangeBytes = 1 << 20 // 1 MiB

func (downloader *HTTPDownloader) openInitialResponse(
	ctx context.Context,
	request Request,
	refresher *formatRefresher,
) (*http.Response, media.Format, bool, error) {
	forceRange := false
	for attempt := 0; attempt <= request.MaxRetries; attempt++ {
		version := refresher.currentVersion()
		activeFormat := refresher.format()
		includeRange := forceRange || request.StartByte > 0 || request.EndByte > 0
		probeEnd := request.EndByte
		if forceRange && probeEnd == 0 {
			chunkSize := request.ChunkBytes
			if chunkSize <= 0 || chunkSize > maxForcedRangeBytes {
				chunkSize = maxForcedRangeBytes
			}
			probeEnd = request.StartByte + chunkSize - 1
		}
		httpRequest, err := buildRangeRequest(ctx, activeFormat, request.StartByte, probeEnd, includeRange)
		if err != nil {
			return nil, media.Format{}, false, err
		}

		response, err := downloader.client.Do(httpRequest)
		if err != nil {
			if attempt < request.MaxRetries && isRetryableTransportError(err) {
				request.emit(media.EventRetry, "retrying initial HTTP request", media.Progress{Attempt: attempt + 1}, nil)
				if sleepErr := sleepBackoff(ctx, attempt); sleepErr != nil {
					return nil, media.Format{}, false, sleepErr
				}
				continue
			}
			return nil, media.Format{}, false, err
		}

		if response.StatusCode == http.StatusForbidden && !forceRange && request.StartByte == 0 && request.EndByte == 0 {
			_ = response.Body.Close()
			forceRange = true
			continue
		}

		if isExpiredURLStatus(response.StatusCode) && request.Refresh != nil {
			_ = response.Body.Close()
			refreshed, refreshErr := refresher.refresh(ctx, version)
			if refreshErr != nil {
				return nil, media.Format{}, false, refreshErr
			}
			request.emit(media.EventRefreshURL, "refreshed expired stream URL", media.Progress{Attempt: attempt + 1}, nil)
			activeFormat = refreshed
			continue
		}

		if response.StatusCode == http.StatusOK || response.StatusCode == http.StatusPartialContent {
			return response, activeFormat, forceRange, nil
		}

		status := response.StatusCode
		_ = response.Body.Close()
		if isTransientStatus(status) && attempt < request.MaxRetries {
			request.emit(media.EventRetry, fmt.Sprintf("retrying HTTP status %d", status), media.Progress{Attempt: attempt + 1}, nil)
			if sleepErr := sleepBackoff(ctx, attempt); sleepErr != nil {
				return nil, media.Format{}, false, sleepErr
			}
			continue
		}

		return nil, media.Format{}, false, mapHTTPStatusError(activeFormat.URL, status)
	}
	return nil, media.Format{}, false, media.New(media.ErrExhausted, "http", request.Format.URL, "exhausted retries opening HTTP stream")
}

func buildRangeRequest(ctx context.Context, format media.Format, startByte, endByte int64, includeRange bool) (*http.Request, error) {
	httpRequest, err := http.NewRequestWithContext(ctx, http.MethodGet, format.URL, nil)
	if err != nil {
		return nil, media.Wrap(media.ErrInvalidInput, "http", format.URL, "invalid stream URL", err)
	}
	for _, header := range format.Headers {
		httpRequest.Header.Add(header.Name, header.Value)
	}
	// Identity encoding keeps Content-Length and Content-Range offsets exact.
	httpRequest.Header.Set("Accept-Encoding", "identity")
	if includeRange {
		if endByte > 0 {
			httpRequest.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", startByte, endByte))
		} else {
			httpRequest.Header.Set("Range", fmt.Sprintf("bytes=%d-", startByte))
		}
	}
	return httpRequest, nil
}

func parseStreamMetadata(format media.Format, response *http.Response, startByte int64) StreamMetadata {
	acceptsRanges := strings.EqualFold(response.Header.Get("Accept-Ranges"), "bytes") ||
		response.StatusCode == http.StatusPartialContent
	totalBytes := int64(-1)
	if contentRange := response.Header.Get("Content-Range"); contentRange != "" {
		if parsedTotal := parseContentRangeTotal(contentRange); parsedTotal >= 0 {
			totalBytes = parsedTotal - startByte
		}
	} else if response.ContentLength >= 0 {
		totalBytes = response.ContentLength
	}
	if totalBytes < 0 && format.SizeBytes > 0 {
		totalBytes = format.SizeBytes - startByte
	}
	return StreamMetadata{
		Protocol:       media.NormalizeProtocol(string(format.Protocol)),
		Container:      format.Container,
		TotalBytes:     totalBytes,
		IsLive:         totalBytes < 0 && format.SizeBytes == 0 && !acceptsRanges,
		AcceptsRanges:  acceptsRanges,
		ContentType:    response.Header.Get("Content-Type"),
		InitialBitrate: format.Bitrate,
		ETag:           response.Header.Get("ETag"),
		LastModified:   response.Header.Get("Last-Modified"),
	}
}

func parseContentRangeTotal(header string) int64 {
	slash := strings.LastIndexByte(header, '/')
	if slash < 0 || slash+1 >= len(header) {
		return -1
	}
	totalText := strings.TrimSpace(header[slash+1:])
	if totalText == "*" {
		return -1
	}
	total, err := strconv.ParseInt(totalText, 10, 64)
	if err != nil || total < 0 {
		return -1
	}
	return total
}

func isRetryableTransportError(err error) bool {
	if errors.Is(err, context.Canceled) || isBrokenPipe(err) {
		return false
	}
	var mediaError *media.Error
	if errors.As(err, &mediaError) {
		return mediaError.Retryable
	}
	return true
}

func mapHTTPStatusError(rawURL string, status int) error {
	if status == http.StatusNotFound || status == http.StatusGone {
		failure := media.New(media.ErrNotFound, "http", rawURL, fmt.Sprintf("upstream returned HTTP %d", status))
		failure.HTTPStatus = status
		return failure
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		failure := media.New(media.ErrAuthRequired, "http", rawURL, fmt.Sprintf("upstream returned HTTP %d", status))
		failure.HTTPStatus = status
		return failure
	}
	if status == http.StatusTooManyRequests {
		failure := media.New(media.ErrRateLimited, "http", rawURL, "upstream rate limited request")
		failure.HTTPStatus = status
		failure.Retryable = true
		return failure
	}
	failure := media.New(media.ErrProtocol, "http", rawURL, fmt.Sprintf("unexpected HTTP status %d", status))
	failure.HTTPStatus = status
	failure.Retryable = isTransientStatus(status)
	return failure
}

// sequentialStreamReader reads a single HTTP body with mid-stream range resume.
type sequentialStreamReader struct {
	ctx       context.Context
	cancel    context.CancelFunc
	client    transport.Doer
	request   Request
	refresher *formatRefresher
	metadata  StreamMetadata

	mutex      sync.Mutex
	body       io.ReadCloser
	offset     int64
	downloaded int64
	startedAt  time.Time
	closed     bool
	retries    int
}

func newSequentialStreamReader(
	ctx context.Context,
	cancel context.CancelFunc,
	client transport.Doer,
	request Request,
	refresher *formatRefresher,
	metadata StreamMetadata,
	body io.ReadCloser,
	startOffset int64,
) *sequentialStreamReader {
	return &sequentialStreamReader{
		ctx:       ctx,
		cancel:    cancel,
		client:    client,
		request:   request,
		refresher: refresher,
		metadata:  metadata,
		body:      body,
		offset:    startOffset,
		startedAt: time.Now(),
	}
}

func (stream *sequentialStreamReader) Metadata() StreamMetadata { return stream.metadata }
func (stream *sequentialStreamReader) CanSeek() bool            { return false }

func (stream *sequentialStreamReader) Seek(_ int64, _ int) (int64, error) {
	return 0, media.New(media.ErrUnsupported, "http", stream.request.Format.URL, "stream does not support seeking")
}

func (stream *sequentialStreamReader) Progress() media.Progress {
	stream.mutex.Lock()
	downloaded := stream.downloaded
	elapsed := time.Since(stream.startedAt).Seconds()
	attempts := stream.retries + 1
	stream.mutex.Unlock()
	return buildProgress(downloaded, stream.metadata.TotalBytes, elapsed, attempts)
}

func (stream *sequentialStreamReader) Read(target []byte) (int, error) {
	for {
		stream.mutex.Lock()
		if stream.closed {
			stream.mutex.Unlock()
			return 0, io.EOF
		}
		body := stream.body
		offset := stream.offset
		stream.mutex.Unlock()

		count, err := readWithStall(stream.ctx, body, target, stream.request.StallTimeout)
		if count > 0 {
			stream.mutex.Lock()
			closed := stream.closed
			if !closed {
				stream.offset += int64(count)
				stream.downloaded += int64(count)
			}
			progress := buildProgress(stream.downloaded, stream.metadata.TotalBytes, time.Since(stream.startedAt).Seconds(), stream.retries+1)
			stream.mutex.Unlock()
			if !closed && stream.ctx.Err() == nil {
				stream.request.emit(media.EventProgress, "", progress, nil)
			}
			return count, nil
		}
		if err == nil {
			continue
		}
		if errors.Is(err, io.EOF) {
			if stream.metadata.TotalBytes > 0 && stream.downloaded < stream.metadata.TotalBytes && stream.metadata.AcceptsRanges {
				if resumeErr := stream.reconnect(offset); resumeErr != nil {
					return 0, resumeErr
				}
				continue
			}
			return 0, io.EOF
		}
		if isBrokenPipe(err) || errors.Is(err, context.Canceled) {
			_ = stream.Close()
			return 0, media.Wrap(media.ErrCanceled, "http", stream.request.Format.URL, "stream canceled", err)
		}
		if stream.metadata.AcceptsRanges && isRetryableTransportError(err) {
			if resumeErr := stream.reconnect(offset); resumeErr == nil {
				continue
			} else {
				return 0, resumeErr
			}
		}
		return 0, err
	}
}

func (stream *sequentialStreamReader) reconnect(offset int64) error {
	stream.mutex.Lock()
	if stream.closed {
		stream.mutex.Unlock()
		return media.New(media.ErrCanceled, "http", stream.request.Format.URL, "stream closed")
	}
	if stream.retries >= stream.request.MaxRetries {
		stream.mutex.Unlock()
		return media.New(media.ErrExhausted, "http", stream.request.Format.URL, "exhausted mid-stream resume retries")
	}
	stream.retries++
	attempt := stream.retries
	oldBody := stream.body
	stream.mutex.Unlock()

	if oldBody != nil {
		_ = oldBody.Close()
	}
	if err := sleepBackoff(stream.ctx, attempt-1); err != nil {
		return err
	}

	version := stream.refresher.currentVersion()
	activeFormat := stream.refresher.format()
	httpRequest, err := buildRangeRequest(stream.ctx, activeFormat, offset, stream.request.EndByte, true)
	if err != nil {
		return err
	}
	response, err := stream.client.Do(httpRequest)
	if err != nil {
		return err
	}
	if isExpiredURLStatus(response.StatusCode) && stream.request.Refresh != nil {
		_ = response.Body.Close()
		refreshed, refreshErr := stream.refresher.refresh(stream.ctx, version)
		if refreshErr != nil {
			return refreshErr
		}
		httpRequest, err = buildRangeRequest(stream.ctx, refreshed, offset, stream.request.EndByte, true)
		if err != nil {
			return err
		}
		response, err = stream.client.Do(httpRequest)
		if err != nil {
			return err
		}
	}
	if response.StatusCode != http.StatusPartialContent && !(offset == 0 && response.StatusCode == http.StatusOK) {
		status := response.StatusCode
		_ = response.Body.Close()
		return mapHTTPStatusError(activeFormat.URL, status)
	}

	stream.mutex.Lock()
	if stream.closed {
		stream.mutex.Unlock()
		_ = response.Body.Close()
		return media.New(media.ErrCanceled, "http", activeFormat.URL, "stream closed during reconnect")
	}
	stream.body = response.Body
	stream.mutex.Unlock()
	stream.request.emit(media.EventRetry, fmt.Sprintf("resumed stream at byte %d", offset), stream.Progress(), nil)
	return nil
}

func (stream *sequentialStreamReader) Close() error {
	stream.mutex.Lock()
	if stream.closed {
		stream.mutex.Unlock()
		return nil
	}
	stream.closed = true
	body := stream.body
	stream.body = nil
	stream.mutex.Unlock()

	stream.cancel()
	if body != nil {
		return body.Close()
	}
	return nil
}

type chunkSpec struct {
	index int
	start int64
	end   int64
}

type chunkResult struct {
	data []byte
	err  error
}

// chunkedStreamReader downloads byte-range chunks concurrently while delivering
// bytes strictly in order through a bounded reorder ring.
type chunkedStreamReader struct {
	ctx       context.Context
	cancel    context.CancelFunc
	client    transport.Doer
	request   Request
	refresher *formatRefresher
	metadata  StreamMetadata

	totalChunks int
	windowSlots int
	startedAt   time.Time

	mutex        sync.Mutex
	condition    *sync.Cond
	slots        map[int]chunkResult
	nextSchedule int
	nextExpected int
	currentData  []byte
	currentPos   int
	fatalErr     error
	closed       bool
	downloaded   atomic.Int64
	waitGroup    sync.WaitGroup
}

func newChunkedStreamReader(
	ctx context.Context,
	cancel context.CancelFunc,
	client transport.Doer,
	request Request,
	refresher *formatRefresher,
	metadata StreamMetadata,
	startByte, endByte int64,
) *chunkedStreamReader {
	chunkSize := request.ChunkBytes
	if chunkSize <= 0 {
		chunkSize = defaultChunkBytes
	}
	totalBytes := endByte - startByte + 1
	totalChunks := int((totalBytes + chunkSize - 1) / chunkSize)

	windowSlots := int(request.BufferBytes / chunkSize)
	if windowSlots < 1 {
		windowSlots = 1
	}
	if windowSlots > totalChunks {
		windowSlots = totalChunks
	}
	workers := request.Concurrency
	if workers > windowSlots {
		workers = windowSlots
	}

	reader := &chunkedStreamReader{
		ctx:         ctx,
		cancel:      cancel,
		client:      client,
		request:     request,
		refresher:   refresher,
		metadata:    metadata,
		totalChunks: totalChunks,
		windowSlots: windowSlots,
		startedAt:   time.Now(),
		slots:       make(map[int]chunkResult, windowSlots),
	}
	reader.condition = sync.NewCond(&reader.mutex)

	for worker := 0; worker < workers; worker++ {
		reader.waitGroup.Add(1)
		go reader.runWorker(startByte, endByte, chunkSize)
	}
	return reader
}

func (reader *chunkedStreamReader) Metadata() StreamMetadata { return reader.metadata }
func (reader *chunkedStreamReader) CanSeek() bool            { return false }

func (reader *chunkedStreamReader) Seek(_ int64, _ int) (int64, error) {
	return 0, media.New(media.ErrUnsupported, "http", reader.request.Format.URL, "chunked pipe stream does not support seeking")
}

func (reader *chunkedStreamReader) Progress() media.Progress {
	downloaded := reader.downloaded.Load()
	return buildProgress(downloaded, reader.metadata.TotalBytes, time.Since(reader.startedAt).Seconds(), 1)
}

func (reader *chunkedStreamReader) nextChunk(startByte, endByte, chunkSize int64) (chunkSpec, bool) {
	reader.mutex.Lock()
	defer reader.mutex.Unlock()

	for {
		if reader.closed || reader.fatalErr != nil || reader.nextSchedule >= reader.totalChunks {
			return chunkSpec{}, false
		}
		// Backpressure gate: wait until consumer advances nextExpected and frees a ring slot.
		if reader.nextSchedule-reader.nextExpected >= reader.windowSlots {
			reader.condition.Wait()
			continue
		}
		index := reader.nextSchedule
		reader.nextSchedule++
		chunkStart := startByte + int64(index)*chunkSize
		chunkEnd := chunkStart + chunkSize - 1
		if chunkEnd > endByte {
			chunkEnd = endByte
		}
		return chunkSpec{index: index, start: chunkStart, end: chunkEnd}, true
	}
}

func (reader *chunkedStreamReader) runWorker(startByte, endByte, chunkSize int64) {
	defer reader.waitGroup.Done()
	for {
		spec, ok := reader.nextChunk(startByte, endByte, chunkSize)
		if !ok {
			return
		}
		data, err := reader.fetchChunkWithRetry(spec)

		reader.mutex.Lock()
		if err != nil {
			if reader.fatalErr == nil {
				reader.fatalErr = err
				reader.cancel()
			}
		} else if !reader.closed {
			reader.slots[spec.index] = chunkResult{data: data}
		}
		reader.condition.Broadcast()
		reader.mutex.Unlock()
	}
}

func (reader *chunkedStreamReader) fetchChunkWithRetry(spec chunkSpec) ([]byte, error) {
	expected := spec.end - spec.start + 1
	for attempt := 0; attempt <= reader.request.MaxRetries; attempt++ {
		if err := reader.ctx.Err(); err != nil {
			return nil, media.Wrap(media.ErrCanceled, "http", reader.request.Format.URL, "chunk fetch canceled", err)
		}

		version := reader.refresher.currentVersion()
		activeFormat := reader.refresher.format()
		httpRequest, err := buildRangeRequest(reader.ctx, activeFormat, spec.start, spec.end, true)
		if err != nil {
			return nil, err
		}

		response, err := reader.client.Do(httpRequest)
		if err != nil {
			if attempt < reader.request.MaxRetries && isRetryableTransportError(err) {
				if sleepErr := sleepBackoff(reader.ctx, attempt); sleepErr != nil {
					return nil, sleepErr
				}
				continue
			}
			return nil, err
		}

		if isExpiredURLStatus(response.StatusCode) && reader.request.Refresh != nil {
			_ = response.Body.Close()
			if _, refreshErr := reader.refresher.refresh(reader.ctx, version); refreshErr != nil {
				return nil, refreshErr
			}
			if reader.ctx.Err() == nil {
				reader.request.emit(media.EventRefreshURL, "refreshed expired stream URL during chunk transfer", reader.Progress(), nil)
			}
			continue
		}

		if response.StatusCode != http.StatusPartialContent {
			status := response.StatusCode
			_ = response.Body.Close()
			if isTransientStatus(status) && attempt < reader.request.MaxRetries {
				if sleepErr := sleepBackoff(reader.ctx, attempt); sleepErr != nil {
					return nil, sleepErr
				}
				continue
			}
			return nil, mapHTTPStatusError(activeFormat.URL, status)
		}

		buffer := make([]byte, 0, expected)
		scratch := make([]byte, defaultReadFrameBytes)
		var readErr error
		for int64(len(buffer)) < expected {
			count, stepErr := readWithStall(reader.ctx, response.Body, scratch, reader.request.StallTimeout)
			if count > 0 {
				buffer = append(buffer, scratch[:count]...)
			}
			if stepErr != nil {
				readErr = stepErr
				break
			}
		}
		_ = response.Body.Close()

		if int64(len(buffer)) == expected {
			return buffer, nil
		}
		if readErr == nil {
			readErr = media.New(media.ErrProtocol, "http", activeFormat.URL, "chunk ended before expected byte count")
		}
		if attempt < reader.request.MaxRetries && isRetryableTransportError(readErr) {
			if sleepErr := sleepBackoff(reader.ctx, attempt); sleepErr != nil {
				return nil, sleepErr
			}
			continue
		}
		return nil, readErr
	}
	return nil, media.New(media.ErrExhausted, "http", reader.request.Format.URL, fmt.Sprintf("exhausted retries for chunk %d", spec.index))
}

func (reader *chunkedStreamReader) Read(target []byte) (int, error) {
	for {
		if reader.currentPos < len(reader.currentData) {
			copied := copy(target, reader.currentData[reader.currentPos:])
			reader.currentPos += copied
			total := reader.downloaded.Add(int64(copied))
			reader.request.emit(media.EventProgress, "", buildProgress(total, reader.metadata.TotalBytes, time.Since(reader.startedAt).Seconds(), 1), nil)
			if reader.currentPos >= len(reader.currentData) {
				reader.currentData = nil
				reader.currentPos = 0
			}
			return copied, nil
		}

		reader.mutex.Lock()
		for {
			if reader.closed {
				reader.mutex.Unlock()
				return 0, io.EOF
			}
			if slot, ready := reader.slots[reader.nextExpected]; ready {
				delete(reader.slots, reader.nextExpected)
				reader.nextExpected++
				reader.currentData = slot.data
				reader.currentPos = 0
				reader.condition.Broadcast()
				reader.mutex.Unlock()
				break
			}
			if reader.fatalErr != nil {
				err := reader.fatalErr
				reader.mutex.Unlock()
				return 0, err
			}
			if reader.nextExpected >= reader.totalChunks {
				reader.mutex.Unlock()
				return 0, io.EOF
			}
			reader.condition.Wait()
		}
	}
}

func (reader *chunkedStreamReader) Close() error {
	reader.mutex.Lock()
	if reader.closed {
		reader.mutex.Unlock()
		return nil
	}
	reader.closed = true
	reader.slots = nil
	reader.currentData = nil
	reader.condition.Broadcast()
	reader.mutex.Unlock()

	reader.cancel()
	reader.waitGroup.Wait()
	return nil
}

func buildProgress(downloaded, total int64, elapsedSeconds float64, attempt int) media.Progress {
	var percent float64
	var bytesPerSecond int64
	var eta time.Duration
	if total > 0 {
		percent = float64(downloaded) / float64(total) * 100
		if percent > 100 {
			percent = 100
		}
	}
	if elapsedSeconds > 0 {
		bytesPerSecond = int64(float64(downloaded) / elapsedSeconds)
		if total > downloaded && bytesPerSecond > 0 {
			eta = time.Duration(float64(total-downloaded)/float64(bytesPerSecond)) * time.Second
		}
	}
	reportedTotal := total
	if reportedTotal < 0 {
		reportedTotal = 0
	}
	return media.Progress{
		BytesDownloaded: downloaded,
		BytesTotal:      reportedTotal,
		Percent:         percent,
		BytesPerSecond:  bytesPerSecond,
		ETA:             eta,
		Attempt:         attempt,
	}
}
