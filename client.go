package ytdlu

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/TheSlopMachine/yt-dlu/cache"
	"github.com/TheSlopMachine/yt-dlu/challenge"
	"github.com/TheSlopMachine/yt-dlu/downloader"
	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/extractor/builtin"
	"github.com/TheSlopMachine/yt-dlu/format"
	"github.com/TheSlopMachine/yt-dlu/media"
	"github.com/TheSlopMachine/yt-dlu/pipeline"
	"github.com/TheSlopMachine/yt-dlu/pipeline/archive"
	"github.com/TheSlopMachine/yt-dlu/pipeline/ffmpeg"
	"github.com/TheSlopMachine/yt-dlu/template"
	"github.com/TheSlopMachine/yt-dlu/transport"
)

// Client is the concurrency-safe facade for resolving, planning, streaming,
// and downloading media. Create one with New and release resources with Close.
type Client struct {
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
	formatSelector       *format.Selector
	outputTemplate       *template.Template
	templateOptions      template.Options
	observer             func(media.Event)
	concurrency          int
	bufferBytes          int64
	chunkBytes           int64
	stallTimeout         time.Duration
	maxEmbedDepth        int
}

// New constructs an isolated Client with zero global state.
func New(options ...Option) (*Client, error) {
	settings := defaultClientSettings()
	for _, option := range options {
		if option == nil {
			continue
		}
		if err := option(&settings); err != nil {
			return nil, err
		}
	}

	if settings.cacheStore == nil {
		settings.cacheStore = cache.NewMemoryStore(cache.Options{})
	}
	if settings.transport == nil {
		transportOptions := transport.Options{
			Cache:     settings.cacheStore,
			CookieJar: settings.cookieJar,
			Proxy:     settings.proxyProvider,
		}
		var profileHeaders []media.Header
		if settings.userAgent != "" {
			profileHeaders = append(profileHeaders, media.Header{Name: "User-Agent", Value: settings.userAgent})
		}
		if len(settings.headers) > 0 {
			profileHeaders = append(profileHeaders, media.CloneHeaders(settings.headers)...)
		}
		if len(profileHeaders) > 0 {
			transportOptions.Profile = transport.ClientProfile{Headers: profileHeaders}
		}
		if settings.hasMaxRetries {
			policy := transport.DefaultRetryPolicy()
			policy.MaxAttempts = settings.maxRetries + 1
			transportOptions.Retry = &policy
		}
		if settings.verbose && settings.observer != nil {
			observer := settings.observer
			transportOptions.Logger = func(entry transport.LogEntry) {
				emitEvent(observer, media.Event{
					SchemaVersion: media.SchemaVersion,
					Kind:          media.EventResolveStart,
					Timestamp:     time.Now().UTC(),
					URL:           entry.URL,
					Message:       fmt.Sprintf("%s %s -> %d (%s)", entry.Method, entry.Host, entry.StatusCode, entry.Duration),
				})
			}
		}
		if settings.requestTimeout > 0 {
			base := transport.DefaultHTTPTransport(false)
			base.ResponseHeaderTimeout = settings.requestTimeout
			transportOptions.Base = base
		}
		createdTransport, err := transport.New(transportOptions)
		if err != nil {
			return nil, err
		}
		settings.transport = createdTransport
	}
	if settings.registry == nil {
		registry := extractor.NewRegistry()
		if err := builtin.RegisterAll(registry); err != nil {
			return nil, err
		}
		settings.registry = registry
	}
	if settings.downloaders == nil {
		settings.downloaders = downloader.DefaultRegistry(settings.transport)
	}
	if settings.muxer == nil {
		settings.muxer = ffmpeg.New(ffmpeg.Options{})
	}
	if settings.challengeSolver == nil {
		settings.challengeSolver = challenge.NewDefaultChain(challenge.ChainOptions{
			Cache: challenge.NewPlanCache(challenge.CacheOptions{}),
		})
	}
	if settings.compiledFormat == nil {
		compiled, err := format.Parse(settings.formatSelector)
		if err != nil {
			return nil, err
		}
		settings.compiledFormat = compiled
	}
	if settings.compiledOutput == nil {
		compiled, err := template.Parse(settings.outputTemplate)
		if err != nil {
			return nil, err
		}
		settings.compiledOutput = compiled
	}

	return &Client{
		transport:            settings.transport,
		registry:             settings.registry,
		downloaders:          settings.downloaders,
		cacheStore:           settings.cacheStore,
		archiveStore:         settings.archiveStore,
		muxer:                settings.muxer,
		challengeSolver:      settings.challengeSolver,
		tokenProvider:        settings.tokenProvider,
		targetContainer:      settings.targetContainer,
		subtitleLanguages:    settings.subtitleLanguages,
		subtitleFormat:       settings.subtitleFormat,
		audioFormat:          settings.audioFormat,
		embedMetadata:        settings.embedMetadata,
		embedChapters:        settings.embedChapters,
		writeMetadataSidecar: settings.writeMetadataSidecar,
		writeChaptersSidecar: settings.writeChaptersSidecar,
		headers:              media.CloneHeaders(settings.headers),
		maxRetries:           settings.maxRetries,
		hasMaxRetries:        settings.hasMaxRetries,
		resume:               settings.resume,
		rateLimitBytesPerSec: settings.rateLimitBytesPerSec,
		verbose:              settings.verbose,
		formatSelector:       settings.compiledFormat,
		outputTemplate:       settings.compiledOutput,
		templateOptions:      settings.templateOptions,
		observer:             settings.observer,
		concurrency:          settings.concurrency,
		bufferBytes:          settings.bufferBytes,
		chunkBytes:           settings.chunkBytes,
		stallTimeout:         settings.stallTimeout,
		maxEmbedDepth:        settings.maxEmbedDepth,
	}, nil
}

// ChallengeSolver returns the configured ChallengeSolver.
func (client *Client) ChallengeSolver() challenge.ChallengeSolver {
	if client == nil {
		return nil
	}
	return client.challengeSolver
}

// TokenProvider returns the configured TokenProvider, or nil if unset.
func (client *Client) TokenProvider() challenge.TokenProvider {
	if client == nil {
		return nil
	}
	return client.tokenProvider
}

// Close releases idle network connections held by the client.
func (client *Client) Close() error {
	if client == nil || client.transport == nil {
		return nil
	}
	client.transport.CloseIdleConnections()
	return nil
}

// Sites returns metadata for every extractor registered on this client.
func (client *Client) Sites() []SiteInfo {
	if client == nil || client.registry == nil {
		return nil
	}
	return client.registry.Sites()
}

// Resolve extracts immutable media metadata for rawURL without downloading bytes.
func (client *Client) Resolve(ctx context.Context, rawURL string) (*media.Media, error) {
	return client.resolveWithDepth(ctx, rawURL, 0, client.observer)
}

func (client *Client) resolveWithDepth(ctx context.Context, rawURL string, depth int, observer func(media.Event)) (*media.Media, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := validateURL(rawURL); err != nil {
		return nil, err
	}
	if depth > client.maxEmbedDepth {
		return nil, media.New(media.ErrExhausted, "ytdlu", rawURL, fmt.Sprintf("embed depth limit (%d) exceeded", client.maxEmbedDepth))
	}

	matchedExtractor, match, ok := client.registry.Match(rawURL)
	if !ok {
		return nil, &media.Error{
			Kind:    media.ErrUnsupported,
			URL:     media.RedactURL(rawURL),
			Message: "no extractor matched url",
			Hint:    "run yt-dlu sites to inspect supported domains",
		}
	}

	emitEvent(observer, media.Event{
		SchemaVersion: media.SchemaVersion,
		Kind:          media.EventResolveStart,
		Timestamp:     time.Now().UTC(),
		URL:           media.RedactURL(rawURL),
		Message:       matchedExtractor.Name(),
	})

	dependencies := client.dependencies(depth, observer)
	item, err := matchedExtractor.Extract(ctx, dependencies, match)
	if err != nil {
		emitError(observer, rawURL, "", err)
		return nil, normalizeCanceled(err, matchedExtractor.Name(), rawURL)
	}
	if item == nil {
		return nil, media.New(media.ErrNotFound, matchedExtractor.Name(), rawURL, "extractor returned no media")
	}

	emitEvent(observer, media.Event{
		SchemaVersion: media.SchemaVersion,
		Kind:          media.EventResolved,
		Timestamp:     time.Now().UTC(),
		MediaID:       item.ID,
		URL:           media.RedactURL(item.WebURL),
		Message:       item.Title,
	})
	return item, nil
}

// List extracts a lazy Collection (playlist, channel, or feed) for rawURL.
func (client *Client) List(ctx context.Context, rawURL string) (*media.Collection, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := validateURL(rawURL); err != nil {
		return nil, err
	}

	matchedExtractor, match, ok := client.registry.Match(rawURL)
	if !ok {
		return nil, &media.Error{
			Kind:    media.ErrUnsupported,
			URL:     media.RedactURL(rawURL),
			Message: "no extractor matched url",
			Hint:    "run yt-dlu sites to inspect supported domains",
		}
	}
	collectionExtractor, supported := matchedExtractor.(extractor.CollectionExtractor)
	if !supported {
		return nil, &media.Error{
			Kind:      media.ErrUnsupported,
			Extractor: matchedExtractor.Name(),
			URL:       media.RedactURL(rawURL),
			Message:   "extractor does not support collection listing",
		}
	}
	collection, err := collectionExtractor.ExtractCollection(ctx, client.dependencies(0, client.observer), match)
	if err != nil {
		return nil, normalizeCanceled(err, matchedExtractor.Name(), rawURL)
	}
	return collection, nil
}

// Plan compiles selector (or the client default when empty) and builds a StreamPlan.
func (client *Client) Plan(item *media.Media, selector string) (media.StreamPlan, error) {
	if strings.TrimSpace(selector) == "" {
		return format.Evaluate(item, client.formatSelector, format.Options{})
	}
	return format.Select(item, selector)
}

// Open resolves rawURL, selects a streamable plan, and returns a live Stream reader.
func (client *Client) Open(ctx context.Context, rawURL string, options ...StreamOption) (*Stream, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	settings := streamSettings{
		observer:     client.observer,
		concurrency:  client.concurrency,
		bufferBytes:  client.bufferBytes,
		chunkBytes:   client.chunkBytes,
		stallTimeout: client.stallTimeout,
	}
	for _, option := range options {
		if option == nil {
			continue
		}
		if err := option(&settings); err != nil {
			return nil, err
		}
	}

	item, err := client.resolveWithDepth(ctx, rawURL, 0, settings.observer)
	if err != nil {
		return nil, err
	}

	targetContainer := settings.targetContainer
	if targetContainer == media.ContainerUnknown {
		targetContainer = client.targetContainer
	}
	plan, err := client.planItem(item, settings.selector, format.Options{
		TargetContainer: targetContainer,
		Streamable:      true,
	})
	if err != nil {
		emitError(settings.observer, rawURL, item.ID, err)
		return nil, err
	}
	if len(plan.Tracks) == 0 || len(plan.Tracks) > 2 {
		return nil, &media.Error{
			Kind:      media.ErrUnsupported,
			Extractor: item.Extractor,
			URL:       media.RedactURL(rawURL),
			Message:   fmt.Sprintf("unsupported track count (%d) for streaming", len(plan.Tracks)),
			Hint:      "select a single stream or a video+audio pair",
		}
	}

	if len(plan.Tracks) == 2 {
		muxContainer := plan.TargetContainer
		if muxContainer == media.ContainerUnknown {
			muxContainer = media.ContainerMKV
			plan.TargetContainer = muxContainer
		}
		// Fail fast on non-streamable containers or missing ffmpeg before opening network streams.
		if _, err := ffmpeg.PipeMuxFlags(muxContainer); err != nil {
			emitError(settings.observer, rawURL, item.ID, err)
			return nil, err
		}
		if _, err := client.muxer.ResolveFFmpeg(); err != nil {
			emitError(settings.observer, rawURL, item.ID, err)
			return nil, err
		}
	}

	emitEvent(settings.observer, media.Event{
		SchemaVersion: media.SchemaVersion,
		Kind:          media.EventPlanned,
		Timestamp:     time.Now().UTC(),
		MediaID:       item.ID,
		URL:           media.RedactURL(item.WebURL),
		Message:       string(plan.TargetContainer),
	})

	refresh := client.refreshFunc(rawURL, settings.observer)
	readers := make([]downloader.StreamReader, 0, len(plan.Tracks))
	for _, track := range plan.Tracks {
		transfer, err := client.downloaders.Lookup(track.Format.Protocol)
		if err != nil {
			closeReaders(readers)
			emitError(settings.observer, rawURL, item.ID, err)
			return nil, err
		}
		trackFormat := client.applyClientHeaders(track.Format)
		request := downloader.Request{
			Format:       trackFormat,
			Plan:         plan,
			Mode:         downloader.ModeStream,
			Concurrency:  settings.concurrency,
			ChunkBytes:   settings.chunkBytes,
			BufferBytes:  settings.bufferBytes,
			StallTimeout: settings.stallTimeout,
			MaxRetries:   client.downloaderMaxRetries(),
			Refresh:      refresh,
			OnEvent:      settings.observer,
		}
		reader, err := transfer.Open(ctx, request)
		if err != nil {
			closeReaders(readers)
			emitError(settings.observer, rawURL, item.ID, err)
			return nil, normalizeCanceled(err, item.Extractor, rawURL)
		}
		readers = append(readers, reader)
	}

	if len(readers) == 1 {
		body := io.ReadCloser(readers[0])
		if client.rateLimitBytesPerSec > 0 {
			body = newRateLimitedReader(ctx, body, client.rateLimitBytesPerSec)
		}
		return &Stream{
			body:    body,
			readers: readers,
			media:   item,
			plan:    plan,
		}, nil
	}

	emitEvent(settings.observer, media.Event{
		SchemaVersion: media.SchemaVersion,
		Kind:          media.EventMuxStart,
		Timestamp:     time.Now().UTC(),
		MediaID:       item.ID,
		URL:           media.RedactURL(item.WebURL),
		Message:       string(plan.TargetContainer),
	})

	muxed, err := client.muxer.MuxStreams(ctx, readers[0], readers[1], plan.TargetContainer)
	if err != nil {
		closeReaders(readers)
		emitError(settings.observer, rawURL, item.ID, err)
		return nil, normalizeCanceled(err, item.Extractor, rawURL)
	}
	if client.rateLimitBytesPerSec > 0 {
		muxed = newRateLimitedReader(ctx, muxed, client.rateLimitBytesPerSec)
	}
	return &Stream{
		body:    muxed,
		readers: readers,
		media:   item,
		plan:    plan,
	}, nil
}

// Download resolves rawURL and writes the selected stream to destination
// (a directory combined with the output template, or an explicit file path).
func (client *Client) Download(ctx context.Context, rawURL string, destination string, options ...DownloadOption) (*Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(destination) == "" {
		return nil, media.New(media.ErrInvalidInput, "ytdlu", rawURL, "destination path must not be empty")
	}

	settings := downloadSettings{
		observer:     client.observer,
		concurrency:  client.concurrency,
		bufferBytes:  client.bufferBytes,
		chunkBytes:   client.chunkBytes,
		stallTimeout: client.stallTimeout,
	}
	for _, option := range options {
		if option == nil {
			continue
		}
		if err := option(&settings); err != nil {
			return nil, err
		}
	}

	item, err := client.resolveWithDepth(ctx, rawURL, 0, settings.observer)
	if err != nil {
		return nil, err
	}

	targetContainer := settings.targetContainer
	if targetContainer == media.ContainerUnknown {
		targetContainer = client.targetContainer
	}
	plan, err := client.planItem(item, settings.selector, format.Options{
		TargetContainer: targetContainer,
		Streamable:      false,
	})
	if err != nil {
		emitError(settings.observer, rawURL, item.ID, err)
		return nil, err
	}
	if len(plan.Tracks) == 0 || len(plan.Tracks) > 2 {
		return nil, &media.Error{
			Kind:      media.ErrUnsupported,
			Extractor: item.Extractor,
			URL:       media.RedactURL(rawURL),
			Message:   fmt.Sprintf("unsupported track count (%d) for download", len(plan.Tracks)),
			Hint:      "select a single stream or a video+audio pair",
		}
	}

	if client.archiveStore != nil && !settings.overwrite {
		entryKey := archive.Entry{Extractor: item.Extractor, MediaID: item.ID}.Key()
		recorded, archiveErr := client.archiveStore.Contains(ctx, entryKey)
		if archiveErr != nil {
			return nil, archiveErr
		}
		if recorded {
			return &Result{
				Media:   item,
				Plan:    plan,
				Skipped: true,
			}, nil
		}
	}

	emitEvent(settings.observer, media.Event{
		SchemaVersion: media.SchemaVersion,
		Kind:          media.EventPlanned,
		Timestamp:     time.Now().UTC(),
		MediaID:       item.ID,
		URL:           media.RedactURL(item.WebURL),
		Message:       string(plan.TargetContainer),
	})

	outputPath, err := client.resolveDestination(destination, settings.outputTemplate, item, plan)
	if err != nil {
		return nil, err
	}
	if !settings.overwrite {
		if _, statErr := os.Stat(outputPath); statErr == nil {
			return nil, &media.Error{
				Kind:    media.ErrConflict,
				URL:     media.RedactURL(rawURL),
				Message: fmt.Sprintf("destination file %q already exists", outputPath),
				Hint:    "pass --overwrite or choose a different output path",
			}
		}
	}

	if client.audioFormat != "" || client.embedMetadata || client.embedChapters {
		if _, err := client.muxer.ResolveFFmpeg(); err != nil {
			emitError(settings.observer, rawURL, item.ID, err)
			return nil, err
		}
	}

	startedAt := time.Now()
	refresh := client.refreshFunc(rawURL, settings.observer)

	var (
		bytesWritten int64
		resumed      bool
		restarted    bool
		duration     time.Duration
	)

	if len(plan.Tracks) == 1 {
		selectedFormat := client.applyClientHeaders(plan.Tracks[0].Format)
		transfer, err := client.downloaders.Lookup(selectedFormat.Protocol)
		if err != nil {
			emitError(settings.observer, rawURL, item.ID, err)
			return nil, err
		}
		if !client.resume {
			_ = os.Remove(outputPath + ".part")
			_ = os.Remove(outputPath + ".part.state")
		}
		if client.rateLimitBytesPerSec > 0 {
			transfer = rateLimitedDownloader{inner: transfer, bytesPerSecond: client.rateLimitBytesPerSec}
		}
		request := downloader.Request{
			Format:       selectedFormat,
			Plan:         plan,
			Mode:         downloader.ModeFile,
			Concurrency:  settings.concurrency,
			ChunkBytes:   settings.chunkBytes,
			BufferBytes:  settings.bufferBytes,
			StallTimeout: settings.stallTimeout,
			MaxRetries:   client.downloaderMaxRetries(),
			Refresh:      refresh,
			OnEvent:      settings.observer,
		}
		fileResult, err := downloader.DownloadToFile(ctx, transfer, request, outputPath)
		if err != nil {
			emitError(settings.observer, rawURL, item.ID, err)
			return nil, normalizeCanceled(err, item.Extractor, rawURL)
		}
		bytesWritten = fileResult.Bytes
		resumed = fileResult.Resumed
		restarted = fileResult.Restarted
		duration = fileResult.Duration
	} else {
		if _, err := client.muxer.ResolveFFmpeg(); err != nil {
			emitError(settings.observer, rawURL, item.ID, err)
			return nil, err
		}
		muxContainer := plan.TargetContainer
		if muxContainer == media.ContainerUnknown {
			muxContainer = media.ContainerMKV
			plan.TargetContainer = muxContainer
		}
		tempArtifacts := make([]pipeline.Artifact, 0, len(plan.Tracks))
		tempPaths := make([]string, 0, len(plan.Tracks))
		defer func() {
			for _, tempPath := range tempPaths {
				_ = os.Remove(tempPath)
				_ = os.Remove(tempPath + ".part")
				_ = os.Remove(tempPath + ".part.state")
			}
		}()

		for index, track := range plan.Tracks {
			transfer, err := client.downloaders.Lookup(track.Format.Protocol)
			if err != nil {
				emitError(settings.observer, rawURL, item.ID, err)
				return nil, err
			}
			trackExtension := string(track.Format.Container)
			if trackExtension == "" {
				trackExtension = "bin"
			}
			tempPath := fmt.Sprintf("%s.track-%d.%s", outputPath, index, trackExtension)
			tempPaths = append(tempPaths, tempPath)
			if !client.resume {
				_ = os.Remove(tempPath + ".part")
				_ = os.Remove(tempPath + ".part.state")
			}
			if client.rateLimitBytesPerSec > 0 {
				transfer = rateLimitedDownloader{inner: transfer, bytesPerSecond: client.rateLimitBytesPerSec}
			}
			request := downloader.Request{
				Format:       client.applyClientHeaders(track.Format),
				Plan:         plan,
				Mode:         downloader.ModeFile,
				Concurrency:  settings.concurrency,
				ChunkBytes:   settings.chunkBytes,
				BufferBytes:  settings.bufferBytes,
				StallTimeout: settings.stallTimeout,
				MaxRetries:   client.downloaderMaxRetries(),
				Refresh:      refresh,
				OnEvent:      settings.observer,
			}
			fileResult, err := downloader.DownloadToFile(ctx, transfer, request, tempPath)
			if err != nil {
				emitError(settings.observer, rawURL, item.ID, err)
				return nil, normalizeCanceled(err, item.Extractor, rawURL)
			}
			if fileResult.Resumed {
				resumed = true
			}
			if fileResult.Restarted {
				restarted = true
			}
			role := pipeline.RoleVideo
			if track.Role == media.TrackAudio {
				role = pipeline.RoleAudio
			}
			tempArtifacts = append(tempArtifacts, pipeline.Artifact{
				Path:      fileResult.Path,
				Role:      role,
				Container: track.Format.Container,
				Language:  track.Language,
			})
		}

		emitEvent(settings.observer, media.Event{
			SchemaVersion: media.SchemaVersion,
			Kind:          media.EventMuxStart,
			Timestamp:     time.Now().UTC(),
			MediaID:       item.ID,
			URL:           media.RedactURL(item.WebURL),
			Message:       string(muxContainer),
		})

		stage := ffmpeg.FileMuxStage{
			Adapter:    client.muxer,
			Container:  muxContainer,
			FastStart:  muxContainer == media.ContainerMP4,
			OutputPath: outputPath,
		}
		if _, err := stage.RunFile(ctx, tempArtifacts, pipeline.StageContext{
			Media:           item,
			Plan:            plan,
			TargetContainer: muxContainer,
			OutputBase:      outputPath,
			OnEvent:         settings.observer,
		}); err != nil {
			emitError(settings.observer, rawURL, item.ID, err)
			return nil, normalizeCanceled(err, item.Extractor, rawURL)
		}
		if info, statErr := os.Stat(outputPath); statErr == nil {
			bytesWritten = info.Size()
		}
		duration = time.Since(startedAt)
	}

	if client.audioFormat != "" {
		audioOutputPath := strings.TrimSuffix(outputPath, filepath.Ext(outputPath)) + "." + client.audioFormat
		if err := client.muxer.ExtractAudio(ctx, outputPath, audioOutputPath, client.audioFormat); err != nil {
			emitError(settings.observer, rawURL, item.ID, err)
			return nil, normalizeCanceled(err, item.Extractor, rawURL)
		}
		if audioOutputPath != outputPath {
			_ = os.Remove(outputPath)
			outputPath = audioOutputPath
		}
		if info, statErr := os.Stat(outputPath); statErr == nil {
			bytesWritten = info.Size()
		}
		duration = time.Since(startedAt)
	}

	if client.embedMetadata || client.embedChapters {
		metadataSource := &media.Media{}
		if client.embedMetadata {
			metadataSource.Title = item.Title
			metadataSource.Uploader = item.Uploader
			metadataSource.WebURL = item.WebURL
			metadataSource.Description = item.Description
			metadataSource.PublishedAt = item.PublishedAt
		}
		if client.embedChapters {
			metadataSource.Chapters = item.Chapters
		}
		metadataFF := pipeline.FormatFFMetadata(metadataSource)
		if err := client.muxer.EmbedMetadata(ctx, outputPath, outputPath, metadataFF); err != nil {
			emitError(settings.observer, rawURL, item.ID, err)
			return nil, normalizeCanceled(err, item.Extractor, rawURL)
		}
		if info, statErr := os.Stat(outputPath); statErr == nil {
			bytesWritten = info.Size()
		}
		duration = time.Since(startedAt)
	}

	var extraArtifacts []string
	if client.writeMetadataSidecar || client.writeChaptersSidecar {
		sidecarStage := pipeline.MetadataSidecarStage{
			WriteInfoJSON:     client.writeMetadataSidecar,
			WriteChaptersJSON: client.writeChaptersSidecar,
		}
		produced, err := sidecarStage.RunFile(ctx, nil, pipeline.StageContext{
			Media:      item,
			Plan:       plan,
			OutputBase: outputPath,
			OnEvent:    settings.observer,
		})
		if err != nil {
			return nil, err
		}
		for _, artifact := range produced {
			extraArtifacts = append(extraArtifacts, artifact.Path)
		}
	}

	if len(client.subtitleLanguages) > 0 {
		subtitlePaths, err := client.downloadSubtitles(ctx, item, outputPath)
		if err != nil {
			return nil, err
		}
		extraArtifacts = append(extraArtifacts, subtitlePaths...)
	}

	if client.archiveStore != nil {
		if err := client.archiveStore.Record(ctx, archive.Entry{
			Extractor:  item.Extractor,
			MediaID:    item.ID,
			RecordedAt: time.Now().UTC(),
		}); err != nil {
			return nil, err
		}
	}

	emitEvent(settings.observer, media.Event{
		SchemaVersion: media.SchemaVersion,
		Kind:          media.EventComplete,
		Timestamp:     time.Now().UTC(),
		MediaID:       item.ID,
		URL:           media.RedactURL(item.WebURL),
		Message:       outputPath,
	})

	return &Result{
		Media:        item,
		Plan:         plan,
		PrimaryPath:  outputPath,
		Artifacts:    extraArtifacts,
		BytesWritten: bytesWritten,
		Resumed:      resumed,
		Restarted:    restarted,
		Duration:     duration,
	}, nil
}

func (client *Client) dependencies(depth int, observer func(media.Event)) extractor.Dependencies {
	return extractor.Dependencies{
		Transport:       client.transport,
		Cache:           client.cacheStore,
		ChallengeSolver: client.challengeSolver,
		TokenProvider:   client.tokenProvider,
		Events:          observer,
		MaxEmbedDepth:   client.maxEmbedDepth,
		Resolve: func(ctx context.Context, nestedURL string) (*media.Media, error) {
			return client.resolveWithDepth(ctx, nestedURL, depth+1, observer)
		},
	}
}

func (client *Client) planItem(item *media.Media, selector string, options format.Options) (media.StreamPlan, error) {
	if strings.TrimSpace(selector) == "" {
		return format.Evaluate(item, client.formatSelector, options)
	}
	return format.SelectWithOptions(item, selector, options)
}

func (client *Client) refreshFunc(rawURL string, observer func(media.Event)) downloader.RefreshFunc {
	return func(ctx context.Context, formatID string) (media.Format, error) {
		item, err := client.resolveWithDepth(ctx, rawURL, 0, observer)
		if err != nil {
			return media.Format{}, err
		}
		for _, candidate := range item.Formats {
			if candidate.ID == formatID {
				return candidate.Clone(), nil
			}
		}
		return media.Format{}, media.New(media.ErrNotFound, item.Extractor, rawURL, fmt.Sprintf("format %q missing after refresh", formatID))
	}
}

func (client *Client) resolveDestination(destination, overrideTemplate string, item *media.Media, plan media.StreamPlan) (string, error) {
	if overrideTemplate == "" {
		if info, err := os.Stat(destination); err == nil && !info.IsDir() {
			return destination, nil
		}
		if filepath.Ext(destination) != "" {
			if info, err := os.Stat(destination); os.IsNotExist(err) || (err == nil && !info.IsDir()) {
				return destination, nil
			}
		}
	}

	compiled := client.outputTemplate
	if overrideTemplate != "" {
		var err error
		compiled, err = template.Parse(overrideTemplate)
		if err != nil {
			return "", media.Wrap(media.ErrInvalidInput, "ytdlu", item.WebURL, "invalid output template", err)
		}
	}

	extension := string(plan.TargetContainer)
	if extension == "" {
		extension = "bin"
	}
	uploadYear := ""
	if item.PublishedAt != nil {
		uploadYear = strconv.Itoa(item.PublishedAt.UTC().Year())
	}
	fields := map[string]string{
		"id":          item.ID,
		"title":       item.Title,
		"uploader":    item.Uploader,
		"extractor":   item.Extractor,
		"extension":   extension,
		"upload_year": uploadYear,
	}
	relative, err := compiled.Render(fields, client.templateOptions)
	if err != nil {
		return "", media.Wrap(media.ErrInvalidInput, "ytdlu", item.WebURL, "failed to render output template", err)
	}
	return filepath.Join(destination, filepath.FromSlash(relative)), nil
}

func validateURL(rawURL string) error {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return media.New(media.ErrInvalidInput, "ytdlu", "", "url must not be empty")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return media.New(media.ErrInvalidInput, "ytdlu", trimmed, "url must include scheme and host")
	}
	return nil
}

func normalizeCanceled(err error, extractorName, rawURL string) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, media.ErrCanceled) {
		return err
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return media.Wrap(media.ErrCanceled, extractorName, rawURL, "operation canceled", err)
	}
	return err
}

func (client *Client) downloadSubtitles(ctx context.Context, item *media.Media, outputPath string) ([]string, error) {
	wanted := make(map[string]struct{}, len(client.subtitleLanguages))
	for _, language := range client.subtitleLanguages {
		wanted[strings.ToLower(language)] = struct{}{}
	}
	extension := filepath.Ext(outputPath)
	basePath := strings.TrimSuffix(outputPath, extension)
	var written []string

	for _, subtitle := range item.Subtitles {
		if _, match := wanted[strings.ToLower(subtitle.Language)]; !match {
			continue
		}
		if subtitle.URL == "" {
			continue
		}
		response, err := client.transport.DoSpec(ctx, media.RequestSpec{
			Method:  http.MethodGet,
			URL:     subtitle.URL,
			Headers: subtitle.Headers,
		})
		if err != nil {
			return written, err
		}
		data, readErr := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if readErr != nil {
			return written, media.Wrap(media.ErrProtocol, item.Extractor, subtitle.URL, "failed reading subtitle track", readErr)
		}
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			return written, &media.Error{
				Kind:       media.ErrProtocol,
				Extractor:  item.Extractor,
				URL:        media.RedactURL(subtitle.URL),
				HTTPStatus: response.StatusCode,
				Message:    "unexpected HTTP status fetching subtitle track",
			}
		}

		sourceFormat := strings.ToLower(strings.TrimSpace(subtitle.Format))
		targetFormat := client.subtitleFormat
		if targetFormat == "" {
			targetFormat = sourceFormat
		}
		if targetFormat == "" {
			targetFormat = "vtt"
		}
		if targetFormat != sourceFormat && (sourceFormat == "vtt" || sourceFormat == "srt") && (targetFormat == "vtt" || targetFormat == "srt") {
			converter := pipeline.SubtitleConvertStage{
				TargetFormat: targetFormat,
				StripHTML:    true,
				Deduplicate:  sourceFormat == "vtt",
			}
			convertedStream, convertErr := converter.RunStream(ctx, []io.ReadCloser{io.NopCloser(bytes.NewReader(data))}, pipeline.StageContext{Media: item})
			if convertErr != nil {
				return written, convertErr
			}
			converted, readConvertedErr := io.ReadAll(convertedStream)
			_ = convertedStream.Close()
			if readConvertedErr != nil {
				return written, readConvertedErr
			}
			data = converted
		}

		subtitlePath := fmt.Sprintf("%s.%s.%s", basePath, subtitle.Language, targetFormat)
		if err := template.WriteFileAtomic(subtitlePath, data, 0o644); err != nil {
			return written, media.Wrap(media.ErrProtocol, "ytdlu", subtitle.URL, "failed writing subtitle file", err)
		}
		written = append(written, subtitlePath)
	}
	return written, nil
}

func (client *Client) applyClientHeaders(formatValue media.Format) media.Format {
	if len(client.headers) == 0 {
		return formatValue
	}
	copied := formatValue.Clone()
	existing := make(map[string]struct{}, len(copied.Headers))
	for _, header := range copied.Headers {
		existing[strings.ToLower(header.Name)] = struct{}{}
	}
	for _, header := range client.headers {
		if _, present := existing[strings.ToLower(header.Name)]; !present {
			copied.Headers = append(copied.Headers, header)
		}
	}
	return copied
}

func (client *Client) downloaderMaxRetries() int {
	if !client.hasMaxRetries {
		return 0
	}
	if client.maxRetries == 0 {
		return 1
	}
	return client.maxRetries
}

type rateLimitedDownloader struct {
	inner          downloader.Downloader
	bytesPerSecond int64
}

func (wrapped rateLimitedDownloader) Name() string                { return wrapped.inner.Name() }
func (wrapped rateLimitedDownloader) Protocols() []media.Protocol { return wrapped.inner.Protocols() }
func (wrapped rateLimitedDownloader) Capabilities() media.Capabilities {
	return wrapped.inner.Capabilities()
}
func (wrapped rateLimitedDownloader) Open(ctx context.Context, request downloader.Request) (downloader.StreamReader, error) {
	stream, err := wrapped.inner.Open(ctx, request)
	if err != nil {
		return nil, err
	}
	return &rateLimitedStreamReader{
		StreamReader: stream,
		limited:      newRateLimitedReader(ctx, stream, wrapped.bytesPerSecond),
	}, nil
}

type rateLimitedStreamReader struct {
	downloader.StreamReader
	limited io.ReadCloser
}

func (reader *rateLimitedStreamReader) Read(buffer []byte) (int, error) {
	return reader.limited.Read(buffer)
}

func (reader *rateLimitedStreamReader) Close() error {
	return reader.limited.Close()
}

func closeReaders(readers []downloader.StreamReader) {
	for _, reader := range readers {
		if reader != nil {
			_ = reader.Close()
		}
	}
}

func emitEvent(observer func(media.Event), event media.Event) {
	if observer == nil {
		return
	}
	observer(event)
}

func emitError(observer func(media.Event), rawURL, mediaID string, err error) {
	if observer == nil || err == nil {
		return
	}
	var failure *media.Error
	if !errors.As(err, &failure) {
		failure = media.Wrap(media.ErrProtocol, "ytdlu", rawURL, err.Error(), err)
	}
	emitEvent(observer, media.Event{
		SchemaVersion: media.SchemaVersion,
		Kind:          media.EventError,
		Timestamp:     time.Now().UTC(),
		MediaID:       mediaID,
		URL:           media.RedactURL(rawURL),
		Error:         failure,
		Message:       failure.Message,
	})
}
