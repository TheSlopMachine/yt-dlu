package ytdlu

import (
	"io"
	"sync"

	"github.com/TheSlopMachine/yt-dlu/downloader"
	"github.com/TheSlopMachine/yt-dlu/media"
)

// Stream is a pull-based media byte stream opened by Client.Open.
// Callers own calling Close to release workers, buffers, and network connections.
type Stream struct {
	body      io.ReadCloser
	readers   []downloader.StreamReader
	media     *media.Media
	plan      media.StreamPlan
	closeOnce sync.Once
	closeErr  error
}

// Read pulls the next chunk of media bytes into buffer.
func (stream *Stream) Read(buffer []byte) (int, error) {
	return stream.body.Read(buffer)
}

// Close stops upstream workers, muxer processes, and releases stream resources idempotently.
func (stream *Stream) Close() error {
	if stream == nil {
		return nil
	}
	stream.closeOnce.Do(func() {
		if stream.body != nil {
			stream.closeErr = stream.body.Close()
		}
		for _, reader := range stream.readers {
			if reader != nil && io.ReadCloser(reader) != stream.body {
				_ = reader.Close()
			}
		}
	})
	return stream.closeErr
}

// Media returns the resolved immutable metadata for this stream.
func (stream *Stream) Media() *media.Media {
	return stream.media
}

// Plan returns the selected StreamPlan backing this stream.
func (stream *Stream) Plan() media.StreamPlan {
	return stream.plan
}

// Metadata returns live transport metadata for the primary stream.
func (stream *Stream) Metadata() downloader.StreamMetadata {
	if len(stream.readers) == 0 || stream.readers[0] == nil {
		return downloader.StreamMetadata{Container: stream.plan.TargetContainer}
	}
	return stream.readers[0].Metadata()
}

// Progress returns the current byte and segment progress snapshot.
func (stream *Stream) Progress() media.Progress {
	if len(stream.readers) == 0 || stream.readers[0] == nil {
		return media.Progress{}
	}
	if len(stream.readers) == 1 {
		return stream.readers[0].Progress()
	}
	var combined media.Progress
	for _, reader := range stream.readers {
		if reader == nil {
			continue
		}
		progress := reader.Progress()
		combined.BytesDownloaded += progress.BytesDownloaded
		if progress.BytesTotal > 0 {
			combined.BytesTotal += progress.BytesTotal
		}
		combined.BytesPerSecond += progress.BytesPerSecond
		if progress.ETA > combined.ETA {
			combined.ETA = progress.ETA
		}
	}
	if combined.BytesTotal > 0 {
		combined.Percent = float64(combined.BytesDownloaded) * 100 / float64(combined.BytesTotal)
	}
	return combined
}

// CanSeek reports whether Seek is supported on this stream.
func (stream *Stream) CanSeek() bool {
	if len(stream.readers) != 1 || stream.readers[0] == nil {
		return false
	}
	return stream.readers[0].CanSeek()
}

// Seek moves the stream offset when supported by the underlying reader.
func (stream *Stream) Seek(offset int64, whence int) (int64, error) {
	if len(stream.readers) != 1 || stream.readers[0] == nil {
		return 0, media.New(media.ErrUnsupported, "ytdlu", "", "muxed stream does not support seeking")
	}
	return stream.readers[0].Seek(offset, whence)
}
