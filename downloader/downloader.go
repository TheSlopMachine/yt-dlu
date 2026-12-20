// Package downloader implements the streaming-first media transfer engine.
// It depends on media, cache, template, and transport, and never imports extractor.
package downloader

import (
	"context"
	"fmt"
	"io"
	"sort"
	"sync"
	"time"

	"github.com/TheSlopMachine/yt-dlu/media"
	"github.com/TheSlopMachine/yt-dlu/transport"
)

// OutputMode selects direct streaming or resumable file transfer semantics.
type OutputMode int

const (
	// ModeStream delivers bytes in order with no temporary files.
	ModeStream OutputMode = iota
	// ModeFile writes to a resumable .part file with a .part.state sidecar.
	ModeFile
)

const (
	defaultConcurrency        = 4
	defaultChunkBytes         = 4 << 20  // 4 MiB
	defaultBufferBytes        = 16 << 20 // 16 MiB
	defaultChunkThreshold     = 4 << 20  // 4 MiB
	defaultStallTimeout       = 20 * time.Second
	defaultMaxRetries         = 4
	defaultMaxRefreshAttempts = 2
	defaultReadFrameBytes     = 64 << 10 // 64 KiB
)

// RefreshFunc re-resolves a format when a signed CDN URL expires mid-transfer.
// Provided by ytdlu.Client so downloader never imports extractor.
type RefreshFunc func(ctx context.Context, formatID string) (media.Format, error)

// StreamMetadata describes the active transfer before and during reads.
type StreamMetadata struct {
	Protocol       media.Protocol
	Container      media.Container
	TotalBytes     int64 // -1 when unknown or live.
	IsLive         bool
	AcceptsRanges  bool
	ContentType    string
	InitialBitrate int64
	ETag           string
	LastModified   string
}

// StreamReader is a pull-based media byte stream with explicit lifecycle and metadata.
type StreamReader interface {
	io.ReadCloser
	Metadata() StreamMetadata
	Progress() media.Progress
	CanSeek() bool
	Seek(offset int64, whence int) (int64, error)
}

// Request configures a single transfer.
type Request struct {
	Format             media.Format
	Plan               media.StreamPlan
	Mode               OutputMode
	Concurrency        int
	ChunkBytes         int64
	BufferBytes        int64
	ChunkThreshold     int64
	StallTimeout       time.Duration
	MaxRetries         int
	MaxRefreshAttempts int
	StartByte          int64
	EndByte            int64 // 0 means until EOF.
	ETag               string
	LastModified       string
	Refresh            RefreshFunc
	OnEvent            func(media.Event)
}

func (request Request) normalized() Request {
	if request.Concurrency <= 0 {
		request.Concurrency = defaultConcurrency
	}
	if request.ChunkBytes <= 0 {
		request.ChunkBytes = defaultChunkBytes
	}
	if request.BufferBytes <= 0 {
		request.BufferBytes = defaultBufferBytes
	}
	if request.ChunkThreshold <= 0 {
		request.ChunkThreshold = defaultChunkThreshold
	}
	if request.StallTimeout <= 0 {
		request.StallTimeout = defaultStallTimeout
	}
	if request.MaxRetries <= 0 {
		request.MaxRetries = defaultMaxRetries
	}
	if request.MaxRefreshAttempts <= 0 {
		request.MaxRefreshAttempts = defaultMaxRefreshAttempts
	}
	return request
}

func (request Request) emit(kind media.EventKind, message string, progress media.Progress, failure *media.Error) {
	if request.OnEvent == nil {
		return
	}
	request.OnEvent(media.Event{
		SchemaVersion: media.SchemaVersion,
		Kind:          kind,
		Timestamp:     time.Now().UTC(),
		MediaID:       request.Plan.MediaID,
		URL:           media.RedactURL(request.Format.URL),
		Progress:      progress,
		Message:       message,
		Error:         failure,
	})
}

// Downloader handles one or more stream protocols.
type Downloader interface {
	Name() string
	Protocols() []media.Protocol
	Capabilities() media.Capabilities
	Open(ctx context.Context, request Request) (StreamReader, error)
}

// Registry selects a downloader for a canonical media.Protocol.
// There is no global registry; every client owns its own instance.
type Registry struct {
	mutex       sync.RWMutex
	downloaders map[media.Protocol]Downloader
}

// NewRegistry creates an empty protocol downloader registry.
func NewRegistry() *Registry {
	return &Registry{
		downloaders: make(map[media.Protocol]Downloader),
	}
}

// DefaultRegistry creates a registry populated with the built-in pure-Go downloaders
// plus the shell-free external ffmpeg delegate for RTMP/RTMPS/RTMPE.
func DefaultRegistry(client transport.Doer) *Registry {
	registry := NewRegistry()
	if client != nil {
		registry.Register(NewHTTPDownloader(client))
		registry.Register(NewHLSDownloader(client))
		registry.Register(NewDASHDownloader(client))
		registry.Register(NewFMP4Downloader(client))
		registry.Register(NewISMDownloader(client))
		registry.Register(NewMHTMLDownloader(client))
	}
	registry.Register(NewExternalFFmpegDownloader(""))
	return registry
}

// Register binds downloader to all protocols it declares.
func (registry *Registry) Register(downloader Downloader) {
	if downloader == nil {
		return
	}
	registry.mutex.Lock()
	defer registry.mutex.Unlock()
	for _, protocol := range downloader.Protocols() {
		normalized := media.NormalizeProtocol(string(protocol))
		registry.downloaders[normalized] = downloader
	}
}

// Lookup finds the downloader registered for protocol (normalizing aliases first).
func (registry *Registry) Lookup(protocol media.Protocol) (Downloader, error) {
	normalized := media.NormalizeProtocol(string(protocol))
	registry.mutex.RLock()
	found, ok := registry.downloaders[normalized]
	registry.mutex.RUnlock()
	if !ok {
		return nil, media.New(
			media.ErrUnsupported,
			"downloader",
			"",
			fmt.Sprintf("no downloader registered for protocol %q", protocol),
		)
	}
	return found, nil
}

// Protocols returns all registered canonical protocol keys in sorted order.
func (registry *Registry) Protocols() []media.Protocol {
	registry.mutex.RLock()
	defer registry.mutex.RUnlock()
	protocols := make([]media.Protocol, 0, len(registry.downloaders))
	for protocol := range registry.downloaders {
		protocols = append(protocols, protocol)
	}
	sort.Slice(protocols, func(left, right int) bool {
		return protocols[left] < protocols[right]
	})
	return protocols
}
