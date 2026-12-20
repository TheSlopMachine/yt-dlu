package media

import (
	"context"
	"encoding/json"
	"iter"
	"strings"
	"sync"
	"time"
)

// SchemaVersion is the current JSON and domain schema version.
const SchemaVersion = 1

// Protocol identifies a media transport or manifest protocol.
type Protocol string

const (
	ProtocolHTTP      Protocol = "http"
	ProtocolHTTPS     Protocol = "https"
	ProtocolHLS       Protocol = "hls"
	ProtocolDASH      Protocol = "dash"
	ProtocolFMP4      Protocol = "fmp4"
	ProtocolISM       Protocol = "ism"
	ProtocolRTMP      Protocol = "rtmp"
	ProtocolRTMPE     Protocol = "rtmpe"
	ProtocolRTMPS     Protocol = "rtmps"
	ProtocolWebSocket Protocol = "websocket"
	ProtocolMHTML     Protocol = "mhtml"
)

// NormalizeProtocol maps common manifest and URL scheme aliases to canonical
// Protocol values ("m3u8" -> "hls", "mpd" -> "dash", "ws"/"wss" -> "websocket").
func NormalizeProtocol(value string) Protocol {
	normalized := strings.ToLower(strings.TrimSpace(value))
	switch normalized {
	case "m3u8", "m3u8_native", "hls":
		return ProtocolHLS
	case "mpd", "http_dash_segments", "dash":
		return ProtocolDASH
	case "ws", "wss", "websocket":
		return ProtocolWebSocket
	case "http":
		return ProtocolHTTP
	case "https":
		return ProtocolHTTPS
	case "fmp4":
		return ProtocolFMP4
	case "ism":
		return ProtocolISM
	case "rtmp":
		return ProtocolRTMP
	case "rtmpe":
		return ProtocolRTMPE
	case "rtmps":
		return ProtocolRTMPS
	case "mhtml":
		return ProtocolMHTML
	default:
		return Protocol(normalized)
	}
}

// Container identifies a media container format.
type Container string

const (
	ContainerUnknown Container = ""
	ContainerMP4     Container = "mp4"
	ContainerMKV     Container = "mkv"
	ContainerWebM    Container = "webm"
	ContainerM4A     Container = "m4a"
	ContainerMP3     Container = "mp3"
	ContainerOpus    Container = "opus"
	ContainerFLAC    Container = "flac"
	ContainerMPEGTS  Container = "mpegts"
	ContainerOGG     Container = "ogg"
)

// NormalizeContainer maps common container aliases ("ts" -> "mpegts", "matroska" -> "mkv").
func NormalizeContainer(value string) Container {
	normalized := strings.ToLower(strings.TrimSpace(value))
	switch normalized {
	case "ts", "mpeg-ts", "mpegts":
		return ContainerMPEGTS
	case "matroska", "mkv":
		return ContainerMKV
	case "mp4", "m4v":
		return ContainerMP4
	case "webm":
		return ContainerWebM
	case "m4a":
		return ContainerM4A
	case "mp3":
		return ContainerMP3
	case "opus":
		return ContainerOpus
	case "flac":
		return ContainerFLAC
	case "ogg", "oga", "ogv":
		return ContainerOGG
	default:
		return Container(normalized)
	}
}

// CodecFamily identifies a normalized video or audio codec family.
type CodecFamily string

const (
	CodecUnknown CodecFamily = ""
	CodecH264    CodecFamily = "h264"
	CodecH265    CodecFamily = "h265"
	CodecVP9     CodecFamily = "vp9"
	CodecAV1     CodecFamily = "av1"
	CodecAAC     CodecFamily = "aac"
	CodecOpus    CodecFamily = "opus"
	CodecVorbis  CodecFamily = "vorbis"
	CodecMP3     CodecFamily = "mp3"
	CodecFLAC    CodecFamily = "flac"
)

// Codec pairs a normalized family with the raw manifest profile string.
type Codec struct {
	Family  CodecFamily `json:"family"`
	Profile string      `json:"profile,omitempty"`
}

// LiveStatus describes whether a media item is VOD, live, or upcoming.
type LiveStatus string

const (
	LiveNotLive  LiveStatus = "not_live"
	LiveActive   LiveStatus = "live"
	LiveUpcoming LiveStatus = "upcoming"
	LiveWasLive  LiveStatus = "was_live"
	LivePostLive LiveStatus = "post_live"
)

// Availability describes platform access visibility.
type Availability string

const (
	AvailabilityPublic         Availability = "public"
	AvailabilityUnlisted       Availability = "unlisted"
	AvailabilityPrivate        Availability = "private"
	AvailabilitySubscriberOnly Availability = "subscriber_only"
)

// TrackRole identifies the role of a track inside a StreamPlan.
type TrackRole string

const (
	TrackVideo    TrackRole = "video"
	TrackAudio    TrackRole = "audio"
	TrackSubtitle TrackRole = "subtitle"
	TrackCombined TrackRole = "combined"
)

// MuxStrategy describes how tracks in a StreamPlan are combined.
type MuxStrategy string

const (
	MuxNone       MuxStrategy = "none"
	MuxPureGoFMP4 MuxStrategy = "pure_go_fmp4"
	MuxFFmpegPipe MuxStrategy = "ffmpeg_pipe"
	MuxFFmpegFile MuxStrategy = "ffmpeg_file"
)

// Header is an immutable HTTP header name/value pair.
type Header struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// RequestSpec is a declarative, immutable HTTP request description.
type RequestSpec struct {
	Method          string        `json:"method,omitempty"`
	URL             string        `json:"url"`
	Headers         []Header      `json:"headers,omitempty"`
	Body            []byte        `json:"body,omitempty"`
	FollowRedirects *bool         `json:"follow_redirects,omitempty"`
	Profile         string        `json:"profile,omitempty"`
	Timeout         time.Duration `json:"-"`
}

// ResponseMeta carries immutable metadata from an HTTP response.
type ResponseMeta struct {
	URL          string        `json:"url"`
	StatusCode   int           `json:"status_code"`
	Headers      []Header      `json:"headers,omitempty"`
	ETag         string        `json:"etag,omitempty"`
	LastModified string        `json:"last_modified,omitempty"`
	FromCache    bool          `json:"from_cache,omitempty"`
	Duration     time.Duration `json:"-"`
}

// Capabilities advertises runtime requirements for extractors, downloaders,
// and pipeline stages.
type Capabilities struct {
	SupportsPipe      bool `json:"supports_pipe"`
	NeedsSeek         bool `json:"needs_seek"`
	NeedsExternalTool bool `json:"needs_external_tool"`
	SupportsResume    bool `json:"supports_resume"`
	SupportsLive      bool `json:"supports_live"`
	SupportsPlaylist  bool `json:"supports_playlist"`
	SupportsAuth      bool `json:"supports_auth"`
	Idempotent        bool `json:"idempotent"`
}

// Format describes one downloadable stream representation.
type Format struct {
	ID            string      `json:"id"`
	URL           string      `json:"url"`
	ManifestURL   string      `json:"manifest_url,omitempty"`
	Protocol      Protocol    `json:"protocol"`
	Container     Container   `json:"container"`
	VideoCodec    Codec       `json:"video_codec"`
	AudioCodec    Codec       `json:"audio_codec"`
	Width         int         `json:"width,omitempty"`
	Height        int         `json:"height,omitempty"`
	FrameRate     float64     `json:"frame_rate,omitempty"`
	DynamicRange  string      `json:"dynamic_range,omitempty"`
	Bitrate       int64       `json:"bitrate,omitempty"`
	VideoBitrate  int64       `json:"video_bitrate,omitempty"`
	AudioBitrate  int64       `json:"audio_bitrate,omitempty"`
	SampleRate    int         `json:"sample_rate,omitempty"`
	AudioChannels int         `json:"audio_channels,omitempty"`
	SizeBytes     int64       `json:"size_bytes,omitempty"`
	SizeIsApprox  bool        `json:"size_is_approx,omitempty"`
	Language      string      `json:"language,omitempty"`
	Preference    int         `json:"preference,omitempty"`
	DRMProtected  bool        `json:"drm_protected,omitempty"`
	ExpiresAt     *time.Time  `json:"expires_at,omitempty"`
	Headers       []Header    `json:"headers,omitempty"`
	RequestSpec   RequestSpec `json:"request_spec,omitzero"`
}

// HasVideo reports whether the format carries video data.
func (format Format) HasVideo() bool {
	return format.VideoCodec.Family != CodecUnknown || format.Height > 0
}

// HasAudio reports whether the format carries audio data.
func (format Format) HasAudio() bool {
	return format.AudioCodec.Family != CodecUnknown
}

// IsCombined reports whether the format carries both video and audio.
func (format Format) IsCombined() bool {
	return format.HasVideo() && format.HasAudio()
}

// IsAudioOnly reports whether the format carries audio without video.
func (format Format) IsAudioOnly() bool {
	return format.HasAudio() && !format.HasVideo()
}

// IsVideoOnly reports whether the format carries video without audio.
func (format Format) IsVideoOnly() bool {
	return format.HasVideo() && !format.HasAudio()
}

// Clone returns a copy of format with independent header slices.
func (format Format) Clone() Format {
	copied := format
	copied.Headers = CloneHeaders(format.Headers)
	copied.RequestSpec.Headers = CloneHeaders(format.RequestSpec.Headers)
	if len(format.RequestSpec.Body) > 0 {
		copied.RequestSpec.Body = append([]byte(nil), format.RequestSpec.Body...)
	}
	if format.ExpiresAt != nil {
		expiry := format.ExpiresAt.UTC()
		copied.ExpiresAt = &expiry
	}
	return copied
}

// Track binds a selected Format to a role inside a StreamPlan.
type Track struct {
	Role     TrackRole `json:"role"`
	Format   Format    `json:"format"`
	Language string    `json:"language,omitempty"`
	Default  bool      `json:"default,omitempty"`
	Forced   bool      `json:"forced,omitempty"`
}

// StreamPlan is the executable result produced by format selection.
type StreamPlan struct {
	MediaID              string      `json:"media_id"`
	Tracks               []Track     `json:"tracks"`
	TargetContainer      Container   `json:"target_container"`
	MuxStrategy          MuxStrategy `json:"mux_strategy"`
	Streamable           bool        `json:"streamable"`
	RequiresExternalTool bool        `json:"requires_external_tool"`
}

// Subtitle describes one manual or automatic caption track.
type Subtitle struct {
	Language  string   `json:"language"`
	Name      string   `json:"name,omitempty"`
	Format    string   `json:"format"`
	URL       string   `json:"url"`
	Automatic bool     `json:"automatic,omitempty"`
	Headers   []Header `json:"headers,omitempty"`
}

// Chapter marks one timeline segment of a Media item.
type Chapter struct {
	Title string
	Start time.Duration
	End   time.Duration
}

// Thumbnail describes one preview image candidate.
type Thumbnail struct {
	ID         string `json:"id,omitempty"`
	URL        string `json:"url"`
	Width      int    `json:"width,omitempty"`
	Height     int    `json:"height,omitempty"`
	Preference int    `json:"preference,omitempty"`
}

// SponsorSegment describes an optional skip, mute, or chapter segment.
type SponsorSegment struct {
	Category   string
	Action     string
	Start      time.Duration
	End        time.Duration
	Confidence float64
}

// Extension carries optional namespaced JSON payloads without bloating Media.
type Extension struct {
	Namespace string          `json:"namespace"`
	Payload   json.RawMessage `json:"payload"`
}

// Media represents one playable or downloadable item. Once returned by an
// extractor, callers treat *Media as read-only.
type Media struct {
	SchemaVersion int
	ID            string
	Extractor     string
	WebURL        string
	OriginalURL   string
	Title         string
	Description   string
	Uploader      string
	UploaderID    string
	ChannelURL    string
	PublishedAt   *time.Time
	Duration      time.Duration
	LiveStatus    LiveStatus
	Availability  Availability
	AgeLimit      int
	Tags          []string
	Language      string
	Formats       []Format
	Subtitles     []Subtitle
	Chapters      []Chapter
	Thumbnails    []Thumbnail
	Extensions    []Extension
	FetchedAt     time.Time
}

// Collection represents a lazy, cursor-backed sequence of Media items.
type Collection struct {
	ID             string
	Extractor      string
	WebURL         string
	Title          string
	Description    string
	Uploader       string
	TotalCountHint int

	iteratorFactory func(ctx context.Context) iter.Seq2[*Media, error]
	cursorMutex     sync.RWMutex
	cursor          string
}

// CollectionOption configures a Collection created with NewCollection.
type CollectionOption func(*Collection)

// WithCollectionMetadata sets optional human-readable metadata on a Collection.
func WithCollectionMetadata(title, description, uploader string, totalCountHint int) CollectionOption {
	return func(collection *Collection) {
		collection.Title = title
		collection.Description = description
		collection.Uploader = uploader
		collection.TotalCountHint = totalCountHint
	}
}

// WithCollectionCursor sets the initial opaque pagination cursor on a Collection.
func WithCollectionCursor(cursor string) CollectionOption {
	return func(collection *Collection) {
		collection.cursor = cursor
	}
}

// NewCollection constructs a lazy Collection backed by iteratorFactory.
func NewCollection(
	id string,
	extractor string,
	webURL string,
	iteratorFactory func(ctx context.Context) iter.Seq2[*Media, error],
	options ...CollectionOption,
) *Collection {
	collection := &Collection{
		ID:              id,
		Extractor:       extractor,
		WebURL:          webURL,
		TotalCountHint:  -1,
		iteratorFactory: iteratorFactory,
	}
	for _, option := range options {
		if option != nil {
			option(collection)
		}
	}
	return collection
}

// Items yields entries lazily using Go's range-over-func iterator.
// Breaking out of the loop cancels further pagination immediately.
func (collection *Collection) Items(ctx context.Context) iter.Seq2[*Media, error] {
	if collection == nil || collection.iteratorFactory == nil {
		return func(func(*Media, error) bool) {}
	}
	return collection.iteratorFactory(ctx)
}

// Cursor returns the latest opaque pagination cursor recorded for resumption.
func (collection *Collection) Cursor() string {
	if collection == nil {
		return ""
	}
	collection.cursorMutex.RLock()
	defer collection.cursorMutex.RUnlock()
	return collection.cursor
}

// SetCursor updates the opaque pagination cursor in a concurrency-safe way.
func (collection *Collection) SetCursor(cursor string) {
	if collection == nil {
		return
	}
	collection.cursorMutex.Lock()
	defer collection.cursorMutex.Unlock()
	collection.cursor = cursor
}

// EventKind identifies the lifecycle stage of an emitted Event.
type EventKind string

const (
	EventResolveStart EventKind = "resolve_start"
	EventResolved     EventKind = "resolved"
	EventPlanned      EventKind = "planned"
	EventStart        EventKind = "start"
	EventProgress     EventKind = "progress"
	EventRetry        EventKind = "retry"
	EventRefreshURL   EventKind = "refresh_url"
	EventMuxStart     EventKind = "mux_start"
	EventComplete     EventKind = "complete"
	EventError        EventKind = "error"
)

// Progress reports byte and segment progress for one track or stream.
type Progress struct {
	TrackRole       TrackRole
	BytesDownloaded int64
	BytesTotal      int64
	Percent         float64
	BytesPerSecond  int64
	ETA             time.Duration
	SegmentsDone    int
	SegmentsTotal   int
	Attempt         int
}

// Event is a structured snapshot emitted to library observers and NDJSON logs.
type Event struct {
	SchemaVersion int
	Kind          EventKind
	Timestamp     time.Time
	MediaID       string
	URL           string
	Progress      Progress
	Message       string
	Error         *Error
}
