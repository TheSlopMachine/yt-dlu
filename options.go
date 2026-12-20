package ytdlu

import (
	"strings"
	"time"

	"github.com/TheSlopMachine/yt-dlu/cache"
	"github.com/TheSlopMachine/yt-dlu/challenge"
	"github.com/TheSlopMachine/yt-dlu/downloader"
	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/format"
	"github.com/TheSlopMachine/yt-dlu/media"
	"github.com/TheSlopMachine/yt-dlu/pipeline/archive"
	"github.com/TheSlopMachine/yt-dlu/pipeline/ffmpeg"
	"github.com/TheSlopMachine/yt-dlu/template"
	"github.com/TheSlopMachine/yt-dlu/transport"
)

const (
	defaultFormatSelector = "bestvideo+bestaudio/best"
	defaultOutputTemplate = "{{title}} [{{id}}].{{extension}}"
	defaultMaxEmbedDepth  = 3
)

// SiteInfo describes one registered extractor for callers and CLI listings.
type SiteInfo = extractor.SiteInfo

// Option configures a Client constructed with New.
type Option func(*clientSettings) error

type clientSettings struct {
	transport            transport.Transport
	registry             *extractor.Registry
	downloaders          *downloader.Registry
	cacheStore           cache.Store
	archiveStore         archive.Store
	muxer                *ffmpeg.Adapter
	challengeSolver      challenge.ChallengeSolver
	tokenProvider        challenge.TokenProvider
	targetContainer      media.Container
	subtitleLanguages    []string
	subtitleFormat       string
	audioFormat          string
	embedMetadata        bool
	embedChapters        bool
	writeMetadataSidecar bool
	writeChaptersSidecar bool
	headers              []media.Header
	maxRetries           int
	hasMaxRetries        bool
	resume               bool
	rateLimitBytesPerSec int64
	verbose              bool
	formatSelector       string
	compiledFormat       *format.Selector
	outputTemplate       string
	compiledOutput       *template.Template
	templateOptions      template.Options
	observer             func(media.Event)
	userAgent            string
	cookieJar            transport.CookieJar
	proxyProvider        transport.ProxyProvider
	concurrency          int
	bufferBytes          int64
	chunkBytes           int64
	requestTimeout       time.Duration
	stallTimeout         time.Duration
	maxEmbedDepth        int
}

func defaultClientSettings() clientSettings {
	return clientSettings{
		formatSelector:  defaultFormatSelector,
		outputTemplate:  defaultOutputTemplate,
		templateOptions: template.DefaultOptions(),
		maxEmbedDepth:   defaultMaxEmbedDepth,
		resume:          true,
	}
}

// WithTransport overrides the HTTP transport used by extractors and downloaders.
func WithTransport(value transport.Transport) Option {
	return func(settings *clientSettings) error {
		if value == nil {
			return media.New(media.ErrInvalidInput, "ytdlu", "", "transport must not be nil")
		}
		settings.transport = value
		return nil
	}
}

// WithRegistry overrides the extractor registry.
func WithRegistry(registry *extractor.Registry) Option {
	return func(settings *clientSettings) error {
		if registry == nil {
			return media.New(media.ErrInvalidInput, "ytdlu", "", "extractor registry must not be nil")
		}
		settings.registry = registry
		return nil
	}
}

// WithDownloaders overrides the protocol downloader registry.
func WithDownloaders(registry *downloader.Registry) Option {
	return func(settings *clientSettings) error {
		if registry == nil {
			return media.New(media.ErrInvalidInput, "ytdlu", "", "downloader registry must not be nil")
		}
		settings.downloaders = registry
		return nil
	}
}

// WithCache overrides the bounded TTL/LRU cache store.
func WithCache(store cache.Store) Option {
	return func(settings *clientSettings) error {
		if store == nil {
			return media.New(media.ErrInvalidInput, "ytdlu", "", "cache store must not be nil")
		}
		settings.cacheStore = store
		return nil
	}
}

// WithFormatSelector sets the default format selector expression.
func WithFormatSelector(expression string) Option {
	return func(settings *clientSettings) error {
		compiled, err := format.Parse(expression)
		if err != nil {
			return err
		}
		settings.formatSelector = expression
		settings.compiledFormat = compiled
		return nil
	}
}

// WithOutputTemplate sets the default output filename template.
func WithOutputTemplate(expression string) Option {
	return func(settings *clientSettings) error {
		compiled, err := template.Parse(expression)
		if err != nil {
			return err
		}
		settings.outputTemplate = expression
		settings.compiledOutput = compiled
		return nil
	}
}

// WithTemplateOptions customizes output path sanitization and normalization.
func WithTemplateOptions(options template.Options) Option {
	return func(settings *clientSettings) error {
		settings.templateOptions = options
		return nil
	}
}

// WithEventObserver registers a callback for structured lifecycle and progress events.
func WithEventObserver(observer func(media.Event)) Option {
	return func(settings *clientSettings) error {
		settings.observer = observer
		return nil
	}
}

// WithEvents is an alias for WithEventObserver.
func WithEvents(observer func(media.Event)) Option {
	return WithEventObserver(observer)
}

// WithUserAgent sets the default User-Agent header for requests made by the client.
func WithUserAgent(userAgent string) Option {
	return func(settings *clientSettings) error {
		settings.userAgent = userAgent
		return nil
	}
}

// WithCookieJar supplies an isolated cookie jar for the default transport.
func WithCookieJar(jar transport.CookieJar) Option {
	return func(settings *clientSettings) error {
		if jar == nil {
			return media.New(media.ErrInvalidInput, "ytdlu", "", "cookie jar must not be nil")
		}
		settings.cookieJar = jar
		return nil
	}
}

// WithProxyProvider supplies a proxy provider for the default transport.
func WithProxyProvider(provider transport.ProxyProvider) Option {
	return func(settings *clientSettings) error {
		if provider == nil {
			return media.New(media.ErrInvalidInput, "ytdlu", "", "proxy provider must not be nil")
		}
		settings.proxyProvider = provider
		return nil
	}
}

// WithConcurrency sets the default concurrent byte-range worker count.
func WithConcurrency(count int) Option {
	return func(settings *clientSettings) error {
		if count <= 0 {
			return media.New(media.ErrInvalidInput, "ytdlu", "", "concurrency must be positive")
		}
		settings.concurrency = count
		return nil
	}
}

// WithBufferBytes sets the bounded reorder buffer size for streaming transfers.
func WithBufferBytes(bytes int64) Option {
	return func(settings *clientSettings) error {
		if bytes <= 0 {
			return media.New(media.ErrInvalidInput, "ytdlu", "", "buffer size must be positive")
		}
		settings.bufferBytes = bytes
		return nil
	}
}

// WithMaxMemoryBytes is an alias for WithBufferBytes.
func WithMaxMemoryBytes(bytes int64) Option {
	return WithBufferBytes(bytes)
}

// WithChunkBytes sets the byte-range chunk size for progressive HTTP transfers.
func WithChunkBytes(bytes int64) Option {
	return func(settings *clientSettings) error {
		if bytes <= 0 {
			return media.New(media.ErrInvalidInput, "ytdlu", "", "chunk size must be positive")
		}
		settings.chunkBytes = bytes
		return nil
	}
}

// WithTimeout sets the default per-read stall timeout for transfers.
func WithTimeout(timeout time.Duration) Option {
	return func(settings *clientSettings) error {
		if timeout <= 0 {
			return media.New(media.ErrInvalidInput, "ytdlu", "", "timeout must be positive")
		}
		settings.stallTimeout = timeout
		return nil
	}
}

// WithRequestTimeout sets the request timeout on the default transport.
func WithRequestTimeout(timeout time.Duration) Option {
	return func(settings *clientSettings) error {
		if timeout <= 0 {
			return media.New(media.ErrInvalidInput, "ytdlu", "", "request timeout must be positive")
		}
		settings.requestTimeout = timeout
		return nil
	}
}

// WithMaxEmbedDepth limits recursive iframe/embed delegation depth.
func WithMaxEmbedDepth(depth int) Option {
	return func(settings *clientSettings) error {
		if depth < 0 {
			return media.New(media.ErrInvalidInput, "ytdlu", "", "max embed depth must not be negative")
		}
		settings.maxEmbedDepth = depth
		return nil
	}
}

// WithArchive enables persistent download deduplication using store.
func WithArchive(store archive.Store) Option {
	return func(settings *clientSettings) error {
		if store == nil {
			return media.New(media.ErrInvalidInput, "ytdlu", "", "archive store must not be nil")
		}
		settings.archiveStore = store
		return nil
	}
}

// WithMuxer supplies the ffmpeg adapter used for multi-track pipe and file muxing.
func WithMuxer(muxer *ffmpeg.Adapter) Option {
	return func(settings *clientSettings) error {
		if muxer == nil {
			return media.New(media.ErrInvalidInput, "ytdlu", "", "ffmpeg muxer must not be nil")
		}
		settings.muxer = muxer
		return nil
	}
}

// WithContainer sets the default target container for muxed streams and downloads.
func WithContainer(container media.Container) Option {
	return func(settings *clientSettings) error {
		settings.targetContainer = media.NormalizeContainer(string(container))
		return nil
	}
}

// WithSubtitles downloads matching subtitle tracks and optionally converts to targetFormat ("vtt" or "srt").
func WithSubtitles(languages []string, targetFormat string) Option {
	return func(settings *clientSettings) error {
		normalizedFormat := strings.ToLower(strings.TrimSpace(targetFormat))
		if normalizedFormat != "" && normalizedFormat != "vtt" && normalizedFormat != "srt" {
			return media.New(media.ErrInvalidInput, "ytdlu", "", "subtitle format must be vtt or srt")
		}
		copied := make([]string, 0, len(languages))
		for _, language := range languages {
			trimmed := strings.TrimSpace(language)
			if trimmed != "" {
				copied = append(copied, trimmed)
			}
		}
		settings.subtitleLanguages = copied
		settings.subtitleFormat = normalizedFormat
		return nil
	}
}

// WithMetadataSidecar writes an atomic .info.json sidecar alongside downloaded files.
func WithMetadataSidecar(enabled bool) Option {
	return func(settings *clientSettings) error {
		settings.writeMetadataSidecar = enabled
		return nil
	}
}

// WithChaptersSidecar writes an atomic .chapters.json sidecar alongside downloaded files.
func WithChaptersSidecar(enabled bool) Option {
	return func(settings *clientSettings) error {
		settings.writeChaptersSidecar = enabled
		return nil
	}
}

// WithChallengeSolver configures a ChallengeSolver for extractors that require dynamic transforms.
func WithChallengeSolver(solver challenge.ChallengeSolver) Option {
	return func(settings *clientSettings) error {
		if solver == nil {
			return media.New(media.ErrInvalidInput, "ytdlu", "", "challenge solver must not be nil")
		}
		settings.challengeSolver = solver
		return nil
	}
}

// WithTokenProvider configures a TokenProvider for extractors that require proof tokens.
func WithTokenProvider(provider challenge.TokenProvider) Option {
	return func(settings *clientSettings) error {
		if provider == nil {
			return media.New(media.ErrInvalidInput, "ytdlu", "", "token provider must not be nil")
		}
		settings.tokenProvider = provider
		return nil
	}
}

// WithHeaders appends custom HTTP headers to requests issued by the client.
func WithHeaders(headers []media.Header) Option {
	return func(settings *clientSettings) error {
		for _, header := range headers {
			if strings.TrimSpace(header.Name) == "" {
				return media.New(media.ErrInvalidInput, "ytdlu", "", "header name must not be empty")
			}
		}
		settings.headers = append(settings.headers, media.CloneHeaders(headers)...)
		return nil
	}
}

// WithRetries sets the maximum retry count for transient transport and transfer failures.
func WithRetries(maxRetries int) Option {
	return func(settings *clientSettings) error {
		if maxRetries < 0 {
			return media.New(media.ErrInvalidInput, "ytdlu", "", "retries must not be negative")
		}
		settings.maxRetries = maxRetries
		settings.hasMaxRetries = true
		return nil
	}
}

// WithResume controls whether file downloads resume from existing .part files.
func WithResume(enabled bool) Option {
	return func(settings *clientSettings) error {
		settings.resume = enabled
		return nil
	}
}

// WithRateLimit caps transfer throughput in bytes per second (0 disables pacing).
func WithRateLimit(bytesPerSecond int64) Option {
	return func(settings *clientSettings) error {
		if bytesPerSecond < 0 {
			return media.New(media.ErrInvalidInput, "ytdlu", "", "rate limit must not be negative")
		}
		settings.rateLimitBytesPerSec = bytesPerSecond
		return nil
	}
}

var allowedAudioFormats = map[string]struct{}{
	"mp3":  {},
	"m4a":  {},
	"opus": {},
	"flac": {},
	"wav":  {},
	"ogg":  {},
}

// WithAudioFormat transcodes downloaded output to targetFormat using ffmpeg
// ("mp3", "m4a", "opus", "flac", "wav", or "ogg") and replaces the intermediate file.
func WithAudioFormat(targetFormat string) Option {
	return func(settings *clientSettings) error {
		normalized := strings.ToLower(strings.TrimSpace(targetFormat))
		if normalized == "" {
			settings.audioFormat = ""
			return nil
		}
		if _, ok := allowedAudioFormats[normalized]; !ok {
			return &media.Error{
				Kind:    media.ErrInvalidInput,
				Message: "unsupported audio format: " + targetFormat,
				Hint:    "choose one of mp3, m4a, opus, flac, wav, or ogg",
			}
		}
		settings.audioFormat = normalized
		return nil
	}
}

// WithEmbedMetadata embeds media metadata tags into the final output via ffmpeg.
func WithEmbedMetadata(enabled bool) Option {
	return func(settings *clientSettings) error {
		settings.embedMetadata = enabled
		return nil
	}
}

// WithEmbedChapters embeds chapter markers into the final output via ffmpeg.
func WithEmbedChapters(enabled bool) Option {
	return func(settings *clientSettings) error {
		settings.embedChapters = enabled
		return nil
	}
}

// WithVerbose emits redacted transport diagnostics through the event observer.
func WithVerbose(enabled bool) Option {
	return func(settings *clientSettings) error {
		settings.verbose = enabled
		return nil
	}
}

// StreamOption configures a single Open call.
type StreamOption func(*streamSettings) error

type streamSettings struct {
	selector        string
	targetContainer media.Container
	observer        func(media.Event)
	concurrency     int
	bufferBytes     int64
	chunkBytes      int64
	stallTimeout    time.Duration
}

// WithStreamFormatSelector overrides the format selector for one Open call.
func WithStreamFormatSelector(expression string) StreamOption {
	return func(settings *streamSettings) error {
		if expression == "" {
			return media.New(media.ErrInvalidInput, "ytdlu", "", "format selector must not be empty")
		}
		settings.selector = expression
		return nil
	}
}

// WithStreamContainer requests a specific target container for a stream plan.
func WithStreamContainer(container media.Container) StreamOption {
	return func(settings *streamSettings) error {
		settings.targetContainer = media.NormalizeContainer(string(container))
		return nil
	}
}

// WithStreamEvents overrides the event observer for one Open call.
func WithStreamEvents(observer func(media.Event)) StreamOption {
	return func(settings *streamSettings) error {
		settings.observer = observer
		return nil
	}
}

// WithStreamConcurrency overrides worker concurrency for one Open call.
func WithStreamConcurrency(count int) StreamOption {
	return func(settings *streamSettings) error {
		if count <= 0 {
			return media.New(media.ErrInvalidInput, "ytdlu", "", "concurrency must be positive")
		}
		settings.concurrency = count
		return nil
	}
}

// DownloadOption configures a single Download call.
type DownloadOption func(*downloadSettings) error

type downloadSettings struct {
	selector        string
	targetContainer media.Container
	outputTemplate  string
	overwrite       bool
	observer        func(media.Event)
	concurrency     int
	bufferBytes     int64
	chunkBytes      int64
	stallTimeout    time.Duration
}

// WithDownloadFormatSelector overrides the format selector for one Download call.
func WithDownloadFormatSelector(expression string) DownloadOption {
	return func(settings *downloadSettings) error {
		if expression == "" {
			return media.New(media.ErrInvalidInput, "ytdlu", "", "format selector must not be empty")
		}
		settings.selector = expression
		return nil
	}
}

// WithDownloadContainer requests a specific output container for one Download call.
func WithDownloadContainer(container media.Container) DownloadOption {
	return func(settings *downloadSettings) error {
		settings.targetContainer = media.NormalizeContainer(string(container))
		return nil
	}
}

// WithDownloadTemplate overrides the output filename template for one Download call.
func WithDownloadTemplate(expression string) DownloadOption {
	return func(settings *downloadSettings) error {
		if _, err := template.Parse(expression); err != nil {
			return err
		}
		settings.outputTemplate = expression
		return nil
	}
}

// WithOverwrite permits replacing an existing file at the destination path.
func WithOverwrite(overwrite bool) DownloadOption {
	return func(settings *downloadSettings) error {
		settings.overwrite = overwrite
		return nil
	}
}

// WithDownloadEvents overrides the event observer for one Download call.
func WithDownloadEvents(observer func(media.Event)) DownloadOption {
	return func(settings *downloadSettings) error {
		settings.observer = observer
		return nil
	}
}
