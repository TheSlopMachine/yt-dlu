package downloader

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sync"
	"syscall"
	"time"

	"github.com/TheSlopMachine/yt-dlu/cache"
	"github.com/TheSlopMachine/yt-dlu/media"
)

// formatRefresher coordinates concurrent CDN URL refreshes through a singleflight
// group and enforces a hard refresh ceiling per transfer.
type formatRefresher struct {
	group       cache.Group
	refreshFunc RefreshFunc
	maxAttempts int

	mutex       sync.Mutex
	attempts    int
	current     media.Format
	refreshSeen map[int]media.Format
}

func newFormatRefresher(initial media.Format, refreshFunc RefreshFunc, maxAttempts int) *formatRefresher {
	return &formatRefresher{
		refreshFunc: refreshFunc,
		maxAttempts: maxAttempts,
		current:     cloneFormat(initial),
		refreshSeen: make(map[int]media.Format),
	}
}

func (refresher *formatRefresher) format() media.Format {
	refresher.mutex.Lock()
	defer refresher.mutex.Unlock()
	return cloneFormat(refresher.current)
}

func (refresher *formatRefresher) currentVersion() int {
	refresher.mutex.Lock()
	defer refresher.mutex.Unlock()
	return refresher.attempts
}

// refresh returns a refreshed format when staleVersion matches the active version.
// Multiple workers hitting 403 on the same version trigger only one RefreshFunc call.
func (refresher *formatRefresher) refresh(ctx context.Context, staleVersion int) (media.Format, error) {
	if refresher.refreshFunc == nil {
		return media.Format{}, media.New(media.ErrAuthRequired, "downloader", refresher.current.URL, "signed stream URL expired and no refresh callback is configured")
	}

	refresher.mutex.Lock()
	if refresher.attempts > staleVersion {
		updated := cloneFormat(refresher.current)
		refresher.mutex.Unlock()
		return updated, nil
	}
	if refresher.attempts >= refresher.maxAttempts {
		refresher.mutex.Unlock()
		return media.Format{}, media.New(media.ErrExhausted, "downloader", refresher.current.URL, "maximum CDN URL refresh attempts reached")
	}
	formatID := refresher.current.ID
	refresher.mutex.Unlock()

	key := fmtRefreshKey(formatID, staleVersion)
	value, _, err := refresher.group.Do(ctx, key, func(callCtx context.Context) (any, error) {
		updated, refreshErr := refresher.refreshFunc(callCtx, formatID)
		if refreshErr != nil {
			return nil, refreshErr
		}
		if updated.URL == "" {
			return nil, media.New(media.ErrProtocol, "downloader", refresher.current.URL, "refresh callback returned empty stream URL")
		}
		refresher.mutex.Lock()
		refresher.attempts++
		refresher.current = cloneFormat(updated)
		refresher.refreshSeen[refresher.attempts] = cloneFormat(updated)
		result := cloneFormat(updated)
		refresher.mutex.Unlock()
		return result, nil
	})
	if err != nil {
		return media.Format{}, err
	}
	updated, _ := value.(media.Format)
	return cloneFormat(updated), nil
}

func fmtRefreshKey(formatID string, version int) string {
	return formatID + ":" + time.Unix(int64(version), 0).UTC().Format(time.RFC3339)
}

func cloneFormat(format media.Format) media.Format {
	copied := format
	copied.Headers = media.CloneHeaders(format.Headers)
	copied.RequestSpec.Headers = media.CloneHeaders(format.RequestSpec.Headers)
	return copied
}

// readWithStall performs one Read on reader with an independent stall timeout.
func readWithStall(ctx context.Context, reader io.ReadCloser, target []byte, timeout time.Duration) (int, error) {
	if timeout <= 0 {
		return reader.Read(target)
	}
	type readResult struct {
		count int
		err   error
	}
	resultChannel := make(chan readResult, 1)
	go func() {
		count, err := reader.Read(target)
		resultChannel <- readResult{count: count, err: err}
	}()

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case outcome := <-resultChannel:
		return outcome.count, outcome.err
	case <-timer.C:
		_ = reader.Close()
		failure := media.New(media.ErrProtocol, "downloader", "", "stream read stalled past timeout")
		failure.Retryable = true
		return 0, failure
	case <-ctx.Done():
		_ = reader.Close()
		return 0, media.Wrap(media.ErrCanceled, "downloader", "", "stream read canceled", ctx.Err())
	}
}

func isBrokenPipe(err error) bool {
	return errors.Is(err, io.ErrClosedPipe) || errors.Is(err, syscall.EPIPE)
}

func isExpiredURLStatus(statusCode int) bool {
	return statusCode == http.StatusForbidden || statusCode == http.StatusGone
}

func isTransientStatus(statusCode int) bool {
	return statusCode == http.StatusRequestTimeout ||
		statusCode == http.StatusTooManyRequests ||
		statusCode == http.StatusInternalServerError ||
		statusCode == http.StatusBadGateway ||
		statusCode == http.StatusServiceUnavailable ||
		statusCode == http.StatusGatewayTimeout
}

func sleepBackoff(ctx context.Context, attempt int) error {
	delay := time.Duration(1<<min(attempt, 5)) * 100 * time.Millisecond
	if delay > 3*time.Second {
		delay = 3 * time.Second
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return media.Wrap(media.ErrCanceled, "downloader", "", "retry wait canceled", ctx.Err())
	case <-timer.C:
		return nil
	}
}
