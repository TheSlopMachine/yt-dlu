package downloader

import (
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/TheSlopMachine/yt-dlu/extract/manifest"
	"github.com/TheSlopMachine/yt-dlu/media"
	"github.com/TheSlopMachine/yt-dlu/transport"
)

const (
	defaultDASHMaxBodyBytes = 16 << 20 // 16 MiB
	defaultDASHPollFallback = 2 * time.Second
)

// DASHDownloader downloads MPEG-DASH (mpd) static and dynamic manifests in pure Go.
// It fails closed on DRM ContentProtection schemes.
type DASHDownloader struct {
	client transport.Doer
}

// NewDASHDownloader constructs a DASH downloader backed by client.
func NewDASHDownloader(client transport.Doer) *DASHDownloader {
	return &DASHDownloader{client: client}
}

// Name returns the downloader identifier.
func (downloader *DASHDownloader) Name() string { return "dash" }

// Protocols returns supported canonical protocols.
func (downloader *DASHDownloader) Protocols() []media.Protocol {
	return []media.Protocol{media.ProtocolDASH}
}

// Capabilities describes DASHDownloader's runtime guarantees.
func (downloader *DASHDownloader) Capabilities() media.Capabilities {
	return media.Capabilities{
		SupportsPipe:   true,
		SupportsResume: true,
		SupportsLive:   true,
		Idempotent:     true,
	}
}

type dashItem struct {
	url       string
	startByte int64
	endByte   int64
	hasRange  bool
	isInit    bool
	periodID  string
	number    int64
}

// Open fetches and parses the DASH MPD manifest and returns a streaming StreamReader.
func (downloader *DASHDownloader) Open(ctx context.Context, request Request) (StreamReader, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if downloader.client == nil {
		return nil, media.New(media.ErrInvalidInput, "dash", request.Format.URL, "DASH downloader requires a non-nil transport.Doer")
	}
	if request.Format.DRMProtected {
		return nil, media.New(media.ErrDRMProtected, "dash", request.Format.URL, "format is DRM-protected and cannot be downloaded")
	}
	if request.Format.URL == "" {
		return nil, media.New(media.ErrInvalidInput, "dash", "", "DASH manifest URL is empty")
	}
	request = request.normalized()

	parsed, err := fetchDASHManifest(ctx, downloader.client, request.Format.URL, request.Format.Headers)
	if err != nil {
		return nil, err
	}
	if parsed.HasDRM {
		return nil, media.New(media.ErrDRMProtected, "dash", request.Format.URL, "DASH manifest uses unsupported DRM content protection")
	}

	items, err := collectDASHItems(parsed, request.Format.ID)
	if err != nil {
		return nil, err
	}

	streamCtx, cancel := context.WithCancel(ctx)
	metadata := StreamMetadata{
		Protocol:      media.ProtocolDASH,
		Container:     request.Format.Container,
		TotalBytes:    -1,
		IsLive:        parsed.IsLive,
		AcceptsRanges: false,
	}

	pipeReader, pipeWriter := io.Pipe()
	reader := &dashStreamReader{
		pipeReader: pipeReader,
		pipeWriter: pipeWriter,
		cancel:     cancel,
		metadata:   metadata,
		request:    request,
		startedAt:  time.Now(),
		totalItems: len(items),
	}

	if parsed.IsLive {
		go reader.runLive(streamCtx, downloader.client, parsed, items)
	} else {
		go reader.runStatic(streamCtx, downloader.client, items)
	}
	return reader, nil
}

func fetchDASHManifest(ctx context.Context, client transport.Doer, rawURL string, headers []media.Header) (*manifest.DASHManifest, error) {
	body, err := fetchSmallBytes(ctx, client, rawURL, headers, defaultDASHMaxBodyBytes)
	if err != nil {
		return nil, err
	}
	return manifest.ParseDASH(body, rawURL)
}

func collectDASHItems(parsed *manifest.DASHManifest, formatID string) ([]dashItem, error) {
	var items []dashItem
	for _, period := range parsed.Periods {
		rep, ok := selectDASHRepresentation(period, formatID)
		if !ok {
			continue
		}
		if rep.HasDRM {
			return nil, media.New(media.ErrDRMProtected, "dash", parsed.BaseURL, "selected DASH representation is DRM-protected")
		}
		if rep.InitializationURL != "" {
			startByte, endByte, hasRange := parseDASHByteRange(rep.InitializationRange)
			items = append(items, dashItem{
				url:       rep.InitializationURL,
				startByte: startByte,
				endByte:   endByte,
				hasRange:  hasRange,
				isInit:    true,
				periodID:  period.ID,
			})
		}
		for _, segment := range rep.Segments {
			startByte, endByte, hasRange := parseDASHByteRange(segment.ByteRange)
			items = append(items, dashItem{
				url:       segment.URL,
				startByte: startByte,
				endByte:   endByte,
				hasRange:  hasRange,
				periodID:  period.ID,
				number:    segment.Number,
			})
		}
	}
	if len(items) == 0 {
		return nil, media.New(media.ErrNotFound, "dash", parsed.BaseURL, "DASH manifest contains no downloadable segments")
	}
	return items, nil
}

func selectDASHRepresentation(period manifest.DASHPeriod, formatID string) (manifest.DASHRepresentation, bool) {
	if formatID != "" {
		for _, set := range period.AdaptationSets {
			for _, rep := range set.Representations {
				if rep.ID == formatID {
					return rep, true
				}
			}
		}
	}
	var best manifest.DASHRepresentation
	found := false
	for _, set := range period.AdaptationSets {
		for _, rep := range set.Representations {
			if rep.HasDRM {
				continue
			}
			if !found || rep.Bandwidth > best.Bandwidth {
				best = rep
				found = true
			}
		}
	}
	return best, found
}

func parseDASHByteRange(raw string) (int64, int64, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, 0, false
	}
	startText, endText, ok := strings.Cut(trimmed, "-")
	if !ok {
		return 0, 0, false
	}
	start, err := strconv.ParseInt(strings.TrimSpace(startText), 10, 64)
	if err != nil || start < 0 {
		return 0, 0, false
	}
	end, err := strconv.ParseInt(strings.TrimSpace(endText), 10, 64)
	if err != nil || end < start {
		return 0, 0, false
	}
	return start, end, true
}

type dashStreamReader struct {
	pipeReader   *io.PipeReader
	pipeWriter   *io.PipeWriter
	cancel       context.CancelFunc
	metadata     StreamMetadata
	request      Request
	startedAt    time.Time
	totalItems   int
	segmentsDone atomic.Int64
	downloaded   atomic.Int64
	closeOnce    sync.Once
}

func (reader *dashStreamReader) Metadata() StreamMetadata { return reader.metadata }
func (reader *dashStreamReader) CanSeek() bool            { return false }

func (reader *dashStreamReader) Seek(_ int64, _ int) (int64, error) {
	return 0, media.New(media.ErrUnsupported, "dash", reader.request.Format.URL, "DASH stream does not support seeking")
}

func (reader *dashStreamReader) Progress() media.Progress {
	bytesDown := reader.downloaded.Load()
	progress := buildProgress(bytesDown, -1, time.Since(reader.startedAt).Seconds(), 1)
	progress.SegmentsDone = int(reader.segmentsDone.Load())
	progress.SegmentsTotal = reader.totalItems
	return progress
}

func (reader *dashStreamReader) Read(target []byte) (int, error) {
	count, err := reader.pipeReader.Read(target)
	if count > 0 {
		reader.downloaded.Add(int64(count))
		reader.request.emit(media.EventProgress, "", reader.Progress(), nil)
	}
	if err != nil && !errors.Is(err, io.EOF) && isBrokenPipe(err) {
		_ = reader.Close()
		return count, media.Wrap(media.ErrCanceled, "dash", reader.request.Format.URL, "DASH pipe closed by reader", err)
	}
	return count, err
}

func (reader *dashStreamReader) Close() error {
	var closeErr error
	reader.closeOnce.Do(func() {
		reader.cancel()
		closeErr = reader.pipeReader.Close()
		_ = reader.pipeWriter.Close()
	})
	return closeErr
}

func (reader *dashStreamReader) runStatic(ctx context.Context, client transport.Doer, items []dashItem) {
	window := reader.request.Concurrency
	if window < 1 {
		window = 1
	}
	if window > len(items) {
		window = len(items)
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
				for fatalErr == nil && nextSchedule < len(items) && nextSchedule-nextEmit >= window {
					condition.Wait()
				}
				if fatalErr != nil || nextSchedule >= len(items) {
					mutex.Unlock()
					return
				}
				index := nextSchedule
				nextSchedule++
				mutex.Unlock()

				item := items[index]
				data, err := fetchSegmentWithRetry(workerCtx, client, item.url, reader.request.Format.Headers, item.startByte, item.endByte, item.hasRange, reader.request.MaxRetries)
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

	var skippedBytes int64
	var lastPeriodID string
	var writeErr error

	for nextEmit < len(items) {
		mutex.Lock()
		for {
			if outcome, ready := results[nextEmit]; ready {
				delete(results, nextEmit)
				item := items[nextEmit]
				nextEmit++
				condition.Broadcast()
				mutex.Unlock()

				if lastPeriodID != "" && item.periodID != lastPeriodID {
					reader.request.emit(media.EventProgress, "DASH period boundary crossed", reader.Progress(), nil)
				}
				lastPeriodID = item.periodID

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

func (reader *dashStreamReader) runLive(ctx context.Context, client transport.Doer, initial *manifest.DASHManifest, initialItems []dashItem) {
	seen := make(map[string]struct{})
	current := initial
	items := initialItems
	var skippedBytes int64

	for {
		if ctx.Err() != nil {
			_ = reader.pipeWriter.CloseWithError(media.Wrap(media.ErrCanceled, "dash", reader.request.Format.URL, "live DASH canceled", ctx.Err()))
			return
		}
		for _, item := range items {
			key := item.periodID + ":" + item.url
			if _, already := seen[key]; already {
				continue
			}
			data, err := fetchSegmentWithRetry(ctx, client, item.url, reader.request.Format.Headers, item.startByte, item.endByte, item.hasRange, reader.request.MaxRetries)
			if err != nil {
				_ = reader.pipeWriter.CloseWithError(err)
				return
			}
			if err := writeAllWithSkip(reader.pipeWriter, data, &skippedBytes, reader.request.StartByte); err != nil {
				_ = reader.pipeWriter.CloseWithError(err)
				return
			}
			seen[key] = struct{}{}
			reader.segmentsDone.Add(1)
		}

		if !current.IsLive {
			_ = reader.pipeWriter.Close()
			return
		}
		pollDelay := current.MinimumUpdatePeriod
		if pollDelay <= 0 {
			pollDelay = defaultDASHPollFallback
		}
		if err := sleepTimer(ctx, pollDelay); err != nil {
			_ = reader.pipeWriter.CloseWithError(err)
			return
		}
		updated, err := fetchDASHManifest(ctx, client, reader.request.Format.URL, reader.request.Format.Headers)
		if err != nil {
			_ = reader.pipeWriter.CloseWithError(err)
			return
		}
		if updated.HasDRM {
			_ = reader.pipeWriter.CloseWithError(media.New(media.ErrDRMProtected, "dash", reader.request.Format.URL, "live DASH switched to DRM"))
			return
		}
		nextItems, err := collectDASHItems(updated, reader.request.Format.ID)
		if err != nil {
			_ = reader.pipeWriter.CloseWithError(err)
			return
		}
		current = updated
		items = nextItems
	}
}
