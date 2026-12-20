package ytdlu

import (
	"context"
	"io"
	"sync"
	"time"
)

// rateLimitedReader paces reads to approximately bytesPerSecond while
// honoring context cancellation promptly.
type rateLimitedReader struct {
	reader         io.ReadCloser
	ctx            context.Context
	bytesPerSecond float64
	burst          float64

	mutex      sync.Mutex
	tokens     float64
	lastRefill time.Time
}

func newRateLimitedReader(ctx context.Context, reader io.ReadCloser, bytesPerSecond int64) io.ReadCloser {
	if bytesPerSecond <= 0 || reader == nil {
		return reader
	}
	burst := float64(bytesPerSecond)
	if burst < 32<<10 {
		burst = float64(32 << 10)
	}
	return &rateLimitedReader{
		reader:         reader,
		ctx:            ctx,
		bytesPerSecond: float64(bytesPerSecond),
		burst:          burst,
		tokens:         burst,
		lastRefill:     time.Now(),
	}
}

func (limited *rateLimitedReader) Read(buffer []byte) (int, error) {
	if err := limited.ctx.Err(); err != nil {
		return 0, err
	}
	count, err := limited.reader.Read(buffer)
	if count > 0 {
		if waitErr := limited.consume(count); waitErr != nil {
			return count, waitErr
		}
	}
	return count, err
}

func (limited *rateLimitedReader) Close() error {
	return limited.reader.Close()
}

func (limited *rateLimitedReader) consume(bytesRead int) error {
	limited.mutex.Lock()
	now := time.Now()
	elapsed := now.Sub(limited.lastRefill).Seconds()
	limited.lastRefill = now
	limited.tokens += elapsed * limited.bytesPerSecond
	if limited.tokens > limited.burst {
		limited.tokens = limited.burst
	}
	limited.tokens -= float64(bytesRead)
	deficit := -limited.tokens
	limited.mutex.Unlock()

	if deficit <= 0 {
		return nil
	}
	waitDuration := time.Duration(deficit / limited.bytesPerSecond * float64(time.Second))
	if waitDuration <= 0 {
		return nil
	}
	timer := time.NewTimer(waitDuration)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-limited.ctx.Done():
		return limited.ctx.Err()
	}
}
