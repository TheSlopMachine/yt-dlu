package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/TheSlopMachine/lifecycle"
	"github.com/TheSlopMachine/lifecycle/directories"
	"github.com/TheSlopMachine/lifecycle/text"
	ytdlu "github.com/TheSlopMachine/yt-dlu"
	"github.com/TheSlopMachine/yt-dlu/cache"
	"github.com/TheSlopMachine/yt-dlu/media"
	"github.com/TheSlopMachine/yt-dlu/pipeline/archive"
	"github.com/TheSlopMachine/yt-dlu/pipeline/ffmpeg"
	"github.com/TheSlopMachine/yt-dlu/transport"
)

type sharedFlags struct {
	format          string
	audioOnly       bool
	extractAudio    bool
	audioFormat     string
	embedMetadata   bool
	embedChapters   bool
	output          string
	directory       string
	container       string
	archivePath     string
	writeInfoJSON   bool
	writeChapters   bool
	subtitles       string
	subtitleFormat  string
	overwrite       bool
	resume          bool
	noResume        bool
	printPath       bool
	items           string
	limit           int
	reverse         bool
	flat            bool
	yesPlaylist     bool
	noPlaylist      bool
	proxy           string
	proxyPool       string
	proxyPoolSticky time.Duration
	cookies         string
	headers         []string
	rateLimit       string
	timeout         time.Duration
	retries         int
	concurrency     int
	userAgent       string
	jsonOutput      bool
	jsonlOutput     bool
	quiet           bool
	verbose         bool
	noProgress      bool
	color           string
	dryRun          bool
	failFast        bool
}

func (flags *sharedFlags) bindSelectionFlags(command *cobra.Command) {
	set := command.Flags()
	set.StringVarP(&flags.format, "format", "f", "", text.T("ytdlu.flag.format"))
	set.BoolVarP(&flags.audioOnly, "audio-only", "a", false, text.T("ytdlu.flag.audio_only"))
	set.BoolVar(&flags.extractAudio, "extract-audio", false, text.T("ytdlu.flag.extract_audio"))
	set.StringVar(&flags.audioFormat, "audio-format", "", text.T("ytdlu.flag.audio_format"))
	set.StringVar(&flags.container, "container", "", text.T("ytdlu.flag.container"))
	set.StringVar(&flags.subtitles, "subtitles", "", text.T("ytdlu.flag.subtitles"))
	set.StringVar(&flags.subtitleFormat, "subtitle-format", "vtt", text.T("ytdlu.flag.subtitle_format"))
}

func (flags *sharedFlags) bindOutputFlags(command *cobra.Command) {
	set := command.Flags()
	set.StringVarP(&flags.output, "output", "o", "", text.T("ytdlu.flag.output"))
	set.StringVarP(&flags.directory, "directory", "d", "", text.T("ytdlu.flag.directory"))
	set.StringVar(&flags.archivePath, "archive", "", text.T("ytdlu.flag.archive"))
	set.BoolVar(&flags.writeInfoJSON, "write-info-json", false, text.T("ytdlu.flag.write_info_json"))
	set.BoolVar(&flags.writeChapters, "write-chapters", false, text.T("ytdlu.flag.write_chapters"))
	set.BoolVar(&flags.embedMetadata, "metadata", false, text.T("ytdlu.flag.metadata"))
	set.BoolVar(&flags.embedChapters, "chapters", false, text.T("ytdlu.flag.chapters"))
	set.BoolVar(&flags.overwrite, "overwrite", false, text.T("ytdlu.flag.overwrite"))
	set.BoolVar(&flags.resume, "continue", true, text.T("ytdlu.flag.continue"))
	set.BoolVar(&flags.noResume, "no-continue", false, text.T("ytdlu.flag.no_continue"))
	set.BoolVar(&flags.printPath, "print-path", false, text.T("ytdlu.flag.print_path"))
	set.BoolVar(&flags.dryRun, "dry-run", false, text.T("ytdlu.flag.dry_run"))
	set.BoolVar(&flags.failFast, "fail-fast", false, text.T("ytdlu.flag.fail_fast"))
}

func (flags *sharedFlags) bindCollectionFlags(command *cobra.Command) {
	set := command.Flags()
	set.StringVar(&flags.items, "items", "", text.T("ytdlu.flag.items"))
	set.IntVar(&flags.limit, "limit", 0, text.T("ytdlu.flag.limit"))
	set.BoolVar(&flags.reverse, "reverse", false, text.T("ytdlu.flag.reverse"))
	set.BoolVar(&flags.flat, "flat", false, text.T("ytdlu.flag.flat"))
	set.BoolVar(&flags.yesPlaylist, "yes-playlist", false, text.T("ytdlu.flag.yes_playlist"))
	set.BoolVar(&flags.noPlaylist, "no-playlist", false, text.T("ytdlu.flag.no_playlist"))
}

func (flags *sharedFlags) bindNetworkFlags(command *cobra.Command) {
	set := command.Flags()
	set.StringVar(&flags.proxy, "proxy", "", text.T("ytdlu.flag.proxy"))
	set.StringVar(&flags.proxyPool, "proxy-pool", "", text.T("ytdlu.flag.proxy_pool"))
	set.DurationVar(&flags.proxyPoolSticky, "proxy-pool-sticky", 0, text.T("ytdlu.flag.proxy_pool_sticky"))
	set.StringVar(&flags.cookies, "cookies", "", text.T("ytdlu.flag.cookies"))
	set.StringArrayVar(&flags.headers, "header", nil, text.T("ytdlu.flag.header"))
	set.StringVar(&flags.rateLimit, "rate-limit", "", text.T("ytdlu.flag.rate_limit"))
	set.DurationVar(&flags.timeout, "timeout", 0, text.T("ytdlu.flag.timeout"))
	set.IntVar(&flags.retries, "retries", -1, text.T("ytdlu.flag.retries"))
	set.IntVarP(&flags.concurrency, "concurrency", "j", 0, text.T("ytdlu.flag.concurrency"))
	set.StringVar(&flags.userAgent, "user-agent", "", text.T("ytdlu.flag.user_agent"))
}

func (flags *sharedFlags) bindFormatFlags(command *cobra.Command) {
	set := command.Flags()
	set.BoolVar(&flags.jsonOutput, "json", false, text.T("ytdlu.flag.json"))
	set.BoolVar(&flags.jsonlOutput, "jsonl", false, text.T("ytdlu.flag.jsonl"))
	set.BoolVarP(&flags.quiet, "quiet", "q", false, text.T("ytdlu.flag.quiet"))
	set.BoolVarP(&flags.verbose, "verbose", "v", false, text.T("ytdlu.flag.verbose"))
	set.BoolVar(&flags.noProgress, "no-progress", false, text.T("ytdlu.flag.no_progress"))
	set.StringVar(&flags.color, "color", "", text.T("ytdlu.flag.color"))
}

func (flags *sharedFlags) effectiveSelector(defaultSelector string) string {
	if flags.audioOnly || flags.extractAudio || flags.audioFormat != "" {
		if flags.format != "" {
			return flags.format
		}
		return "bestaudio"
	}
	if flags.format != "" {
		return flags.format
	}
	if defaultSelector != "" {
		return defaultSelector
	}
	return "bestvideo+bestaudio/best"
}

func (runtime *commandRuntime) configureRoot(command *cobra.Command) {
	var flags sharedFlags
	command.Use = "yt-dlu [url...]"
	command.Args = cobra.ArbitraryArgs
	flags.bindSelectionFlags(command)
	flags.bindOutputFlags(command)
	flags.bindCollectionFlags(command)
	flags.bindNetworkFlags(command)
	flags.bindFormatFlags(command)

	command.RunE = lifecycle.Action(func(ctx context.Context, current *lifecycle.Context, arguments []string) error {
		if len(arguments) == 0 {
			return command.Help()
		}
		if !looksLikeURLOrStdin(arguments[0]) {
			err := media.New(media.ErrInvalidInput, "cli", "", fmt.Sprintf("unknown command or invalid url %q", arguments[0]))
			err.Hint = "Run `yt-dlu help` to see commands, or pass an http/https URL"
			writeStructuredError(current.Errors, err, flags.jsonOutput || flags.jsonlOutput)
			return silentExitError(ExitUsage)
		}
		return runtime.runGet(ctx, current, arguments, &flags)
	})
}

func (runtime *commandRuntime) newGetCommand() *cobra.Command {
	var flags sharedFlags
	command := &cobra.Command{
		Use:   "get <url>...",
		Short: text.T("ytdlu.get.short"),
		Args:  cobra.MinimumNArgs(1),
		RunE: lifecycle.Action(func(ctx context.Context, current *lifecycle.Context, arguments []string) error {
			return runtime.runGet(ctx, current, arguments, &flags)
		}),
	}
	flags.bindSelectionFlags(command)
	flags.bindOutputFlags(command)
	flags.bindCollectionFlags(command)
	flags.bindNetworkFlags(command)
	flags.bindFormatFlags(command)
	return command
}

func (runtime *commandRuntime) newStreamCommand() *cobra.Command {
	var flags sharedFlags
	command := &cobra.Command{
		Use:   "stream <url>",
		Short: text.T("ytdlu.stream.short"),
		Args:  cobra.ExactArgs(1),
		RunE: lifecycle.Action(func(ctx context.Context, current *lifecycle.Context, arguments []string) error {
			return runtime.runStream(ctx, current, arguments[0], &flags)
		}),
	}
	flags.bindSelectionFlags(command)
	flags.bindNetworkFlags(command)
	flags.bindFormatFlags(command)
	return command
}

func (runtime *commandRuntime) newInfoCommand() *cobra.Command {
	var flags sharedFlags
	command := &cobra.Command{
		Use:   "info <url>...",
		Short: text.T("ytdlu.info.short"),
		Args:  cobra.MinimumNArgs(1),
		RunE: lifecycle.Action(func(ctx context.Context, current *lifecycle.Context, arguments []string) error {
			return runtime.runInfo(ctx, current, arguments, &flags)
		}),
	}
	flags.bindSelectionFlags(command)
	flags.bindCollectionFlags(command)
	flags.bindNetworkFlags(command)
	flags.bindFormatFlags(command)
	return command
}

func (runtime *commandRuntime) newFormatsCommand() *cobra.Command {
	var flags sharedFlags
	command := &cobra.Command{
		Use:   "formats <url>",
		Short: text.T("ytdlu.formats.short"),
		Args:  cobra.ExactArgs(1),
		RunE: lifecycle.Action(func(ctx context.Context, current *lifecycle.Context, arguments []string) error {
			return runtime.runFormats(ctx, current, arguments[0], &flags)
		}),
	}
	flags.bindNetworkFlags(command)
	flags.bindFormatFlags(command)
	return command
}

func (runtime *commandRuntime) newSitesCommand() *cobra.Command {
	var search string
	var jsonOutput bool
	command := &cobra.Command{
		Use:   "sites",
		Short: text.T("ytdlu.sites.short"),
		Args:  cobra.NoArgs,
		RunE: lifecycle.Action(func(_ context.Context, current *lifecycle.Context, _ []string) error {
			client, err := runtime.clientFactory()
			if err != nil {
				writeStructuredError(current.Errors, err, jsonOutput)
				return silentExitError(ExitCodeFor(err))
			}
			defer client.Close()

			sites := filterSites(client.Sites(), search)
			if jsonOutput {
				return writeJSON(current.Output, sites)
			}
			writer := tabwriter.NewWriter(current.Output, 0, 2, 2, ' ', 0)
			fmt.Fprintln(writer, "NAME\tDOMAINS\tCAPABILITIES\tDESCRIPTION")
			for _, site := range sites {
				domains := strings.Join(site.Domains, ", ")
				if domains == "" {
					domains = "*"
				}
				fmt.Fprintf(writer, "%s\t%s\t%s\t%s\n",
					site.Name,
					domains,
					formatCapabilities(site.Capabilities),
					site.Description,
				)
			}
			return writer.Flush()
		}),
	}
	command.Flags().StringVar(&search, "search", "", text.T("ytdlu.flag.search"))
	command.Flags().BoolVar(&jsonOutput, "json", false, text.T("ytdlu.flag.json"))
	return command
}

func (runtime *commandRuntime) buildClient(current *lifecycle.Context, flags *sharedFlags, observer func(media.Event)) (*ytdlu.Client, func(), error) {
	values := current.Values()
	settings := runtime.settings
	var options []ytdlu.Option
	var closers []func()
	succeeded := false
	defer func() {
		if !succeeded {
			for _, closeFunc := range closers {
				closeFunc()
			}
		}
	}()

	// Apply configured language override before formatting any messages.
	if language := strings.TrimSpace(settings.Language.From(values)); language != "" {
		text.Use(text.Language(language))
	}

	selector := flags.effectiveSelector(settings.DefaultFormat.From(values))
	options = append(options, ytdlu.WithFormatSelector(selector))

	outputTemplate := settings.OutputTemplate.From(values)
	if outputTemplate != "" {
		options = append(options, ytdlu.WithOutputTemplate(outputTemplate))
	}

	concurrency := settings.Concurrency.From(values)
	if flags.concurrency > 0 {
		concurrency = flags.concurrency
	}
	if concurrency > 0 {
		options = append(options, ytdlu.WithConcurrency(concurrency))
	}

	timeout := settings.Timeout.From(values)
	if flags.timeout > 0 {
		timeout = flags.timeout
	}
	if timeout > 0 {
		options = append(options, ytdlu.WithRequestTimeout(timeout), ytdlu.WithTimeout(timeout))
	}

	retries := settings.Retries.From(values)
	if flags.retries < -1 {
		return nil, nil, media.New(media.ErrInvalidInput, "cli", "", "--retries must not be negative")
	}
	if flags.retries >= 0 {
		retries = flags.retries
	}
	options = append(options, ytdlu.WithRetries(retries))

	resume := flags.resume && !flags.noResume
	options = append(options, ytdlu.WithResume(resume))

	rateLimitText := settings.RateLimit.From(values)
	if flags.rateLimit != "" {
		rateLimitText = flags.rateLimit
	}
	if rateLimitText != "" {
		bytesPerSecond, err := parseRateLimit(rateLimitText)
		if err != nil {
			return nil, nil, err
		}
		options = append(options, ytdlu.WithRateLimit(bytesPerSecond))
	}

	if len(flags.headers) > 0 {
		headers, err := parseHeaders(flags.headers)
		if err != nil {
			return nil, nil, err
		}
		options = append(options, ytdlu.WithHeaders(headers))
	}

	if cacheTTL := settings.CacheTTL.From(values); cacheTTL > 0 {
		options = append(options, ytdlu.WithCache(cache.NewMemoryStore(cache.Options{
			DefaultTTL: cacheTTL,
		})))
	}

	verbose := flags.verbose || strings.EqualFold(settings.LogLevel.From(values), "debug")
	if verbose && !flags.quiet {
		options = append(options, ytdlu.WithVerbose(true))
		if cacheDir := settings.CacheDir.From(values); cacheDir != "" {
			fmt.Fprintf(current.Errors, "yt-dlu: cache_dir=%s cache_ttl=%s\n", cacheDir, settings.CacheTTL.From(values))
		}
	}

	userAgent := settings.UserAgent.From(values)
	if flags.userAgent != "" {
		userAgent = flags.userAgent
	}
	if userAgent != "" {
		options = append(options, ytdlu.WithUserAgent(userAgent))
	}

	proxyURL := settings.ProxyURL.From(values)
	if flags.proxy != "" {
		proxyURL = flags.proxy
	}
	proxyPoolFile := settings.ProxyPoolFile.From(values)
	if flags.proxyPool != "" {
		proxyPoolFile = flags.proxyPool
	}
	if flags.proxy != "" && flags.proxyPool != "" {
		err := media.New(media.ErrInvalidInput, "cli", "", "cannot combine --proxy and --proxy-pool")
		err.Hint = "Pass either --proxy <url> or --proxy-pool <file>, not both"
		return nil, nil, err
	}
	if proxyURL != "" && proxyPoolFile != "" && flags.proxy == "" && flags.proxyPool == "" {
		err := media.New(media.ErrInvalidInput, "cli", "", "cannot configure both YT_DLU_PROXY_URL and YT_DLU_PROXY_POOL_FILE")
		err.Hint = "Unset one of the proxy settings"
		return nil, nil, err
	}
	if settings.ProxyPoolEnabled.From(values) && proxyPoolFile == "" && proxyURL == "" {
		err := media.New(media.ErrInvalidInput, "cli", "", "YT_DLU_PROXY_POOL_ENABLED is true but no proxy pool file is configured")
		err.Hint = "Set YT_DLU_PROXY_POOL_FILE or pass --proxy-pool <file>"
		return nil, nil, err
	}
	if flags.proxyPool != "" {
		proxyURL = ""
	} else if flags.proxy != "" {
		proxyPoolFile = ""
	}
	if proxyPoolFile != "" {
		if expanded, expandErr := directories.ExpandPath(proxyPoolFile); expandErr == nil {
			proxyPoolFile = expanded
		}
		adapter, err := buildProxyPoolAdapter(proxyPoolFile, flags.proxyPoolSticky)
		if err != nil {
			return nil, nil, err
		}
		closers = append(closers, func() { _ = adapter.Close() })
		options = append(options, ytdlu.WithProxyProvider(adapter))
	} else if proxyURL != "" {
		provider, err := transport.NewStaticProxyProvider(proxyURL, runtime.lookupEnv("NO_PROXY"), timeout, false)
		if err != nil {
			return nil, nil, err
		}
		closers = append(closers, func() { _ = provider.Close() })
		options = append(options, ytdlu.WithProxyProvider(provider))
	}

	cookiesPath := settings.CookiesFile.From(values)
	if flags.cookies != "" {
		cookiesPath = flags.cookies
	}
	if cookiesPath != "" {
		jar, err := loadCookieFile(cookiesPath)
		if err != nil {
			return nil, nil, err
		}
		options = append(options, ytdlu.WithCookieJar(jar))
	}

	if flags.container != "" {
		container, err := parseAllowedContainer(flags.container)
		if err != nil {
			return nil, nil, err
		}
		options = append(options, ytdlu.WithContainer(container))
	}

	if flags.audioFormat != "" {
		audioFormat, err := parseAllowedAudioFormat(flags.audioFormat)
		if err != nil {
			return nil, nil, err
		}
		options = append(options, ytdlu.WithAudioFormat(audioFormat))
	}

	if flags.embedMetadata {
		options = append(options, ytdlu.WithEmbedMetadata(true))
	}
	if flags.embedChapters {
		options = append(options, ytdlu.WithEmbedChapters(true))
	}

	archivePath := settings.ArchiveFile.From(values)
	if flags.archivePath != "" {
		archivePath = flags.archivePath
	}
	if archivePath != "" {
		if expanded, expandErr := directories.ExpandPath(archivePath); expandErr == nil {
			archivePath = expanded
		}
		store, err := archive.Open(archivePath)
		if err != nil {
			return nil, nil, err
		}
		closers = append(closers, func() { _ = store.Close() })
		options = append(options, ytdlu.WithArchive(store))
	}

	ffmpegPath := settings.FFmpegPath.From(values)
	ffprobePath := settings.FFprobePath.From(values)
	if ffmpegPath != "" || ffprobePath != "" {
		options = append(options, ytdlu.WithMuxer(ffmpeg.New(ffmpeg.Options{
			FFmpegPath:  ffmpegPath,
			FFprobePath: ffprobePath,
		})))
	}

	if flags.writeInfoJSON {
		options = append(options, ytdlu.WithMetadataSidecar(true))
	}
	if flags.writeChapters {
		options = append(options, ytdlu.WithChaptersSidecar(true))
	}
	if flags.subtitles != "" {
		languages, subtitleFormat, err := parseSubtitleOptions(flags.subtitles, flags.subtitleFormat)
		if err != nil {
			return nil, nil, err
		}
		options = append(options, ytdlu.WithSubtitles(languages, subtitleFormat))
	}

	if observer != nil {
		options = append(options, ytdlu.WithEventObserver(observer))
	}

	client, err := runtime.clientFactory(options...)
	if err != nil {
		return nil, nil, err
	}
	succeeded = true
	cleanup := func() {
		_ = client.Close()
		for _, closeFunc := range closers {
			closeFunc()
		}
	}
	return client, cleanup, nil
}

func (runtime *commandRuntime) runGet(ctx context.Context, current *lifecycle.Context, rawInputs []string, flags *sharedFlags) error {
	if flags.output == "-" {
		if len(rawInputs) != 1 {
			err := media.New(media.ErrInvalidInput, "cli", "", "output '-' supports exactly one URL")
			writeStructuredError(current.Errors, err, flags.jsonOutput || flags.jsonlOutput)
			return silentExitError(ExitUsage)
		}
		return runtime.runStream(ctx, current, rawInputs[0], flags)
	}

	urls, err := collectURLs(rawInputs, current.Input)
	if err != nil {
		writeStructuredError(current.Errors, err, flags.jsonOutput || flags.jsonlOutput)
		return silentExitError(ExitCodeFor(err))
	}

	runCtx, cancel := withShutdownSignal(ctx)
	defer cancel()

	style := detectTerminalStyle(current.Errors, runtime.colorMode(current, flags), runtime.lookupEnv)
	renderer := newProgressRenderer(current.Errors, style, flags.quiet, flags.noProgress)
	client, cleanup, err := runtime.buildClient(current, flags, renderer.Observe)
	if err != nil {
		writeStructuredError(current.Errors, err, flags.jsonOutput || flags.jsonlOutput)
		return silentExitError(ExitCodeFor(err))
	}
	defer cleanup()

	destination := flags.directory
	if destination == "" {
		destination = runtime.settings.OutputDir.From(current.Values())
		if destination != "" {
			if expanded, expandErr := directories.ExpandPath(destination); expandErr == nil {
				destination = expanded
			}
		}
	}
	if destination == "" {
		destination = "."
	}

	downloadOptions := []ytdlu.DownloadOption{
		ytdlu.WithOverwrite(flags.overwrite),
	}
	selector := flags.effectiveSelector(runtime.settings.DefaultFormat.From(current.Values()))
	downloadOptions = append(downloadOptions, ytdlu.WithDownloadFormatSelector(selector))
	if flags.container != "" {
		downloadOptions = append(downloadOptions, ytdlu.WithDownloadContainer(media.NormalizeContainer(flags.container)))
	}
	if flags.output != "" {
		downloadOptions = append(downloadOptions, ytdlu.WithDownloadTemplate(flags.output))
	}

	selection, err := parseItemSelection(flags.items)
	if err != nil {
		writeStructuredError(current.Errors, err, flags.jsonOutput || flags.jsonlOutput)
		return silentExitError(ExitCodeFor(err))
	}
	if flags.limit < 0 {
		err = media.New(media.ErrInvalidInput, "cli", "", "--limit must not be negative")
		writeStructuredError(current.Errors, err, flags.jsonOutput || flags.jsonlOutput)
		return silentExitError(ExitUsage)
	}
	if flags.yesPlaylist && flags.noPlaylist {
		err = media.New(media.ErrInvalidInput, "cli", "", "cannot combine --yes-playlist and --no-playlist")
		writeStructuredError(current.Errors, err, flags.jsonOutput || flags.jsonlOutput)
		return silentExitError(ExitUsage)
	}

	expandedURLs, expandErr := expandGetTargets(runCtx, client, urls, flags, selection)
	if expandErr != nil {
		writeStructuredError(current.Errors, expandErr, flags.jsonOutput || flags.jsonlOutput)
		return silentExitError(ExitCodeFor(expandErr))
	}

	exitCode := ExitSuccess
	for _, rawURL := range expandedURLs {
		if flags.dryRun {
			item, resolveErr := client.Resolve(runCtx, rawURL)
			if resolveErr != nil {
				writeStructuredError(current.Errors, resolveErr, flags.jsonOutput || flags.jsonlOutput)
				exitCode = MergeBatchExitCode(exitCode, ExitCodeFor(resolveErr))
				if flags.failFast {
					break
				}
				continue
			}
			plan, planErr := client.Plan(item, selector)
			if planErr != nil {
				writeStructuredError(current.Errors, planErr, flags.jsonOutput || flags.jsonlOutput)
				exitCode = MergeBatchExitCode(exitCode, ExitCodeFor(planErr))
				if flags.failFast {
					break
				}
				continue
			}
			if flags.jsonOutput || flags.jsonlOutput {
				_ = writeJSONLine(current.Output, map[string]any{"media": item, "plan": plan})
			} else {
				fmt.Fprintf(current.Output, "%s\n", filepath.Join(destination, item.Title))
				if !flags.quiet {
					fmt.Fprintf(current.Errors, "  %s\n", text.T("ytdlu.dry_run", item.Title))
				}
			}
			continue
		}

		renderer.SetLabel(filepath.Base(rawURL))
		result, downloadErr := client.Download(runCtx, rawURL, destination, downloadOptions...)
		renderer.Clear()
		if downloadErr != nil {
			if IsBrokenPipeError(downloadErr) {
				return nil
			}
			writeStructuredError(current.Errors, downloadErr, flags.jsonOutput || flags.jsonlOutput)
			exitCode = MergeBatchExitCode(exitCode, ExitCodeFor(downloadErr))
			if flags.failFast {
				break
			}
			continue
		}
		if flags.printPath {
			if _, writeErr := fmt.Fprintln(current.Output, result.PrimaryPath); IsBrokenPipeError(writeErr) {
				return nil
			}
		} else if flags.jsonOutput || flags.jsonlOutput {
			_ = writeJSONLine(current.Output, map[string]any{
				"id":            result.Media.ID,
				"title":         result.Media.Title,
				"primary_path":  result.PrimaryPath,
				"bytes_written": result.BytesWritten,
				"resumed":       result.Resumed,
			})
		}
		if !flags.quiet {
			fmt.Fprintf(current.Errors, "  %s\n", text.T(
				"ytdlu.saved",
				result.PrimaryPath,
				formatBytesIEC(result.BytesWritten),
				formatDurationShort(result.Duration),
			))
		}
	}
	if exitCode != ExitSuccess {
		return silentExitError(exitCode)
	}
	return nil
}

func (runtime *commandRuntime) runStream(ctx context.Context, current *lifecycle.Context, rawURL string, flags *sharedFlags) error {
	runCtx, cancel := withShutdownSignal(ctx)
	defer cancel()

	style := detectTerminalStyle(current.Errors, runtime.colorMode(current, flags), runtime.lookupEnv)
	renderer := newProgressRenderer(current.Errors, style, flags.quiet, flags.noProgress)
	client, cleanup, err := runtime.buildClient(current, flags, renderer.Observe)
	if err != nil {
		writeStructuredError(current.Errors, err, flags.jsonOutput || flags.jsonlOutput)
		return silentExitError(ExitCodeFor(err))
	}
	defer cleanup()

	selector := flags.effectiveSelector(runtime.settings.DefaultFormat.From(current.Values()))
	streamOptions := []ytdlu.StreamOption{
		ytdlu.WithStreamFormatSelector(selector),
	}
	if flags.container != "" {
		streamOptions = append(streamOptions, ytdlu.WithStreamContainer(media.NormalizeContainer(flags.container)))
	}

	streamCtx, cancelStream := context.WithCancel(runCtx)
	defer cancelStream()

	stream, err := client.Open(streamCtx, rawURL, streamOptions...)
	if err != nil {
		renderer.Stop()
		writeStructuredError(current.Errors, err, flags.jsonOutput || flags.jsonlOutput)
		return silentExitError(ExitCodeFor(err))
	}
	defer func() {
		renderer.Stop()
		_ = stream.Close()
	}()

	if stream.Media() != nil {
		renderer.SetLabel(stream.Media().Title)
	}
	_, copyErr := io.Copy(current.Output, stream)
	if copyErr != nil {
		renderer.Stop()
		cancelStream()
		cancel()
		_ = stream.Close()
		renderer.Clear()
		if IsBrokenPipeError(copyErr) {
			return nil
		}
		writeStructuredError(current.Errors, copyErr, flags.jsonOutput || flags.jsonlOutput)
		return silentExitError(ExitCodeFor(copyErr))
	}
	renderer.Stop()
	renderer.Clear()
	return nil
}

func (runtime *commandRuntime) runInfo(ctx context.Context, current *lifecycle.Context, rawInputs []string, flags *sharedFlags) error {
	urls, err := collectURLs(rawInputs, current.Input)
	if err != nil {
		writeStructuredError(current.Errors, err, flags.jsonOutput || flags.jsonlOutput)
		return silentExitError(ExitCodeFor(err))
	}

	runCtx, cancel := withShutdownSignal(ctx)
	defer cancel()

	client, cleanup, err := runtime.buildClient(current, flags, nil)
	if err != nil {
		writeStructuredError(current.Errors, err, flags.jsonOutput || flags.jsonlOutput)
		return silentExitError(ExitCodeFor(err))
	}
	defer cleanup()

	selection, err := parseItemSelection(flags.items)
	if err != nil {
		writeStructuredError(current.Errors, err, flags.jsonOutput || flags.jsonlOutput)
		return silentExitError(ExitCodeFor(err))
	}
	if flags.limit < 0 {
		err = media.New(media.ErrInvalidInput, "cli", "", "--limit must not be negative")
		writeStructuredError(current.Errors, err, flags.jsonOutput || flags.jsonlOutput)
		return silentExitError(ExitUsage)
	}
	if flags.yesPlaylist && flags.noPlaylist {
		err = media.New(media.ErrInvalidInput, "cli", "", "cannot combine --yes-playlist and --no-playlist")
		writeStructuredError(current.Errors, err, flags.jsonOutput || flags.jsonlOutput)
		return silentExitError(ExitUsage)
	}

	var collected []*media.Media
	singleInput := len(urls) == 1
	exitCode := ExitSuccess
	for _, rawURL := range urls {
		items, isCollection, listErr := maybeListCollection(runCtx, client, rawURL, flags, selection)
		if listErr != nil {
			writeStructuredError(current.Errors, listErr, flags.jsonOutput || flags.jsonlOutput)
			exitCode = MergeBatchExitCode(exitCode, ExitCodeFor(listErr))
			if flags.failFast {
				break
			}
			continue
		}
		if isCollection {
			singleInput = false
			for _, entry := range items {
				item := entry
				if !flags.flat {
					targetURL := entry.WebURL
					if targetURL == "" {
						targetURL = entry.OriginalURL
					}
					resolved, resolveErr := client.Resolve(runCtx, targetURL)
					if resolveErr != nil {
						writeStructuredError(current.Errors, resolveErr, flags.jsonOutput || flags.jsonlOutput)
						exitCode = MergeBatchExitCode(exitCode, ExitCodeFor(resolveErr))
						if flags.failFast {
							break
						}
						continue
					}
					item = resolved
				}
				if flags.jsonlOutput {
					if writeErr := writeJSONLine(current.Output, item); IsBrokenPipeError(writeErr) {
						return nil
					}
				} else if flags.jsonOutput {
					collected = append(collected, item)
				} else {
					writeMediaSummary(current.Output, item)
				}
			}
			if flags.failFast && exitCode != ExitSuccess {
				break
			}
			continue
		}

		item, resolveErr := client.Resolve(runCtx, rawURL)
		if resolveErr != nil {
			writeStructuredError(current.Errors, resolveErr, flags.jsonOutput || flags.jsonlOutput)
			exitCode = MergeBatchExitCode(exitCode, ExitCodeFor(resolveErr))
			if flags.failFast {
				break
			}
			continue
		}
		if flags.jsonlOutput {
			if writeErr := writeJSONLine(current.Output, item); IsBrokenPipeError(writeErr) {
				return nil
			}
		} else if flags.jsonOutput {
			collected = append(collected, item)
		} else {
			writeMediaSummary(current.Output, item)
		}
	}
	if flags.jsonOutput && len(collected) > 0 {
		var payload any = collected
		if singleInput && len(collected) == 1 {
			payload = collected[0]
		}
		if writeErr := writeJSON(current.Output, payload); IsBrokenPipeError(writeErr) {
			return nil
		}
	}
	if exitCode != ExitSuccess {
		return silentExitError(exitCode)
	}
	return nil
}

func (runtime *commandRuntime) runFormats(ctx context.Context, current *lifecycle.Context, rawURL string, flags *sharedFlags) error {
	runCtx, cancel := withShutdownSignal(ctx)
	defer cancel()

	client, cleanup, err := runtime.buildClient(current, flags, nil)
	if err != nil {
		writeStructuredError(current.Errors, err, flags.jsonOutput || flags.jsonlOutput)
		return silentExitError(ExitCodeFor(err))
	}
	defer cleanup()

	item, err := client.Resolve(runCtx, rawURL)
	if err != nil {
		writeStructuredError(current.Errors, err, flags.jsonOutput || flags.jsonlOutput)
		return silentExitError(ExitCodeFor(err))
	}
	if flags.jsonOutput {
		return writeJSON(current.Output, item.Formats)
	}
	writer := tabwriter.NewWriter(current.Output, 0, 2, 2, ' ', 0)
	fmt.Fprintln(writer, "ID\tCONTAINER\tRESOLUTION\tFPS\tVIDEO\tAUDIO\tSIZE\tNOTES")
	for _, entry := range item.Formats {
		resolution := "audio only"
		if entry.HasVideo() {
			if entry.Width > 0 && entry.Height > 0 {
				resolution = fmt.Sprintf("%dx%d", entry.Width, entry.Height)
			} else if entry.Height > 0 {
				resolution = fmt.Sprintf("%dp", entry.Height)
			} else {
				resolution = "video"
			}
		}
		fps := "-"
		if entry.FrameRate > 0 {
			fps = strconv.FormatFloat(entry.FrameRate, 'f', -1, 64)
		}
		videoCodec := string(entry.VideoCodec.Family)
		if videoCodec == "" {
			videoCodec = "-"
		}
		audioCodec := string(entry.AudioCodec.Family)
		if audioCodec == "" {
			audioCodec = "-"
		}
		size := "-"
		if entry.SizeBytes > 0 {
			size = formatBytesIEC(entry.SizeBytes)
			if entry.SizeIsApprox {
				size = "~" + size
			}
		}
		notes := formatNotes(entry)
		fmt.Fprintf(writer, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			entry.ID,
			string(entry.Container),
			resolution,
			fps,
			videoCodec,
			audioCodec,
			size,
			notes,
		)
	}
	return writer.Flush()
}

func (runtime *commandRuntime) colorMode(current *lifecycle.Context, flags *sharedFlags) string {
	if flags.color != "" {
		return flags.color
	}
	return runtime.settings.Color.From(current.Values())
}

func collectURLs(inputs []string, stdin io.Reader) ([]string, error) {
	var urls []string
	for _, input := range inputs {
		if input != "-" {
			urls = append(urls, input)
			continue
		}
		scanner := bufio.NewScanner(stdin)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			urls = append(urls, line)
		}
		if err := scanner.Err(); err != nil {
			return nil, media.Wrap(media.ErrInvalidInput, "cli", "", "failed to read URLs from stdin", err)
		}
	}
	if len(urls) == 0 {
		return nil, media.New(media.ErrInvalidInput, "cli", "", "no URLs provided")
	}
	return urls, nil
}

func loadCookieFile(path string) (transport.CookieJar, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, media.Wrap(media.ErrInvalidInput, "cli", "", fmt.Sprintf("open cookies file %s", path), err)
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, 4<<20))
	if err != nil {
		return nil, media.Wrap(media.ErrInvalidInput, "cli", "", fmt.Sprintf("read cookies file %s", path), err)
	}
	jar := transport.NewMemoryCookieJar()
	trimmed := strings.TrimSpace(string(data))
	var entries []transport.CookieEntry
	if strings.HasPrefix(trimmed, "{") {
		entries, err = transport.ImportJSON(strings.NewReader(trimmed))
	} else {
		entries, err = transport.ImportNetscape(strings.NewReader(string(data)))
	}
	if err != nil {
		return nil, err
	}
	jar.SetEntries(entries)
	return jar, nil
}

func filterSites(sites []ytdlu.SiteInfo, query string) []ytdlu.SiteInfo {
	normalized := strings.ToLower(strings.TrimSpace(query))
	var filtered []ytdlu.SiteInfo
	for _, site := range sites {
		if normalized == "" {
			filtered = append(filtered, site)
			continue
		}
		matched := strings.Contains(strings.ToLower(site.Name), normalized) ||
			strings.Contains(strings.ToLower(site.Description), normalized)
		for _, domain := range site.Domains {
			if strings.Contains(strings.ToLower(domain), normalized) {
				matched = true
				break
			}
		}
		if matched {
			filtered = append(filtered, site)
		}
	}
	sort.Slice(filtered, func(first, second int) bool {
		return filtered[first].Name < filtered[second].Name
	})
	return filtered
}

func formatCapabilities(capabilities media.Capabilities) string {
	var labels []string
	if capabilities.SupportsPipe {
		labels = append(labels, "pipe")
	}
	if capabilities.SupportsResume {
		labels = append(labels, "resume")
	}
	if capabilities.SupportsLive {
		labels = append(labels, "live")
	}
	if capabilities.SupportsPlaylist {
		labels = append(labels, "playlist")
	}
	if capabilities.SupportsAuth {
		labels = append(labels, "auth")
	}
	if len(labels) == 0 {
		return "-"
	}
	return strings.Join(labels, ",")
}

func formatNotes(entry media.Format) string {
	var notes []string
	if entry.IsCombined() {
		notes = append(notes, "progressive")
	} else if entry.IsAudioOnly() {
		notes = append(notes, "audio only")
	} else if entry.IsVideoOnly() {
		notes = append(notes, "video only")
	}
	if entry.Bitrate > 0 {
		notes = append(notes, fmt.Sprintf("%d kbps", entry.Bitrate/1000))
	}
	if entry.DRMProtected {
		notes = append(notes, "DRM")
	}
	if len(notes) == 0 {
		return "-"
	}
	return strings.Join(notes, ", ")
}

func writeMediaSummary(writer io.Writer, item *media.Media) {
	fmt.Fprintf(writer, "Title:     %s\n", item.Title)
	fmt.Fprintf(writer, "ID:        %s\n", item.ID)
	fmt.Fprintf(writer, "Extractor: %s\n", item.Extractor)
	if item.Uploader != "" {
		fmt.Fprintf(writer, "Uploader:  %s\n", item.Uploader)
	}
	if item.Duration > 0 {
		fmt.Fprintf(writer, "Duration:  %s\n", formatDurationShort(item.Duration))
	}
	if item.WebURL != "" {
		fmt.Fprintf(writer, "URL:       %s\n", media.RedactURL(item.WebURL))
	}
	fmt.Fprintf(writer, "Formats:   %d\n", len(item.Formats))
}

func writeJSON(writer io.Writer, value any) error {
	encoder := json.NewEncoder(writer)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}

func writeJSONLine(writer io.Writer, value any) error {
	return json.NewEncoder(writer).Encode(value)
}

func parseAllowedContainer(raw string) (media.Container, error) {
	normalized := media.NormalizeContainer(raw)
	switch normalized {
	case media.ContainerMKV, media.ContainerMPEGTS, media.ContainerWebM, media.ContainerMP4, media.Container("fmp4"):
		return normalized, nil
	default:
		err := media.New(media.ErrInvalidInput, "cli", "", fmt.Sprintf("unsupported container %q", raw))
		err.Hint = "Use one of: mkv, mpegts (ts), fmp4, webm, mp4"
		return "", err
	}
}

func parseSubtitleOptions(rawLanguages, rawFormat string) ([]string, string, error) {
	var languages []string
	for _, entry := range strings.Split(rawLanguages, ",") {
		trimmed := strings.TrimSpace(entry)
		if trimmed != "" {
			languages = append(languages, trimmed)
		}
	}
	if len(languages) == 0 {
		return nil, "", media.New(media.ErrInvalidInput, "cli", "", "subtitle language list must not be empty")
	}
	formatName := strings.ToLower(strings.TrimSpace(rawFormat))
	if formatName == "" {
		formatName = "vtt"
	}
	if formatName != "vtt" && formatName != "srt" {
		err := media.New(media.ErrInvalidInput, "cli", "", fmt.Sprintf("unsupported subtitle format %q", rawFormat))
		err.Hint = "Use 'vtt' or 'srt'"
		return nil, "", err
	}
	return languages, formatName, nil
}

func expandGetTargets(ctx context.Context, client *ytdlu.Client, urls []string, flags *sharedFlags, selection itemSelection) ([]string, error) {
	var targets []string
	for _, rawURL := range urls {
		items, isCollection, err := maybeListCollection(ctx, client, rawURL, flags, selection)
		if err != nil {
			return nil, err
		}
		if !isCollection {
			targets = append(targets, rawURL)
			continue
		}
		for _, item := range items {
			entryURL := item.WebURL
			if entryURL == "" {
				entryURL = item.OriginalURL
			}
			if entryURL != "" {
				targets = append(targets, entryURL)
			}
		}
	}
	return targets, nil
}

func maybeListCollection(ctx context.Context, client *ytdlu.Client, rawURL string, flags *sharedFlags, selection itemSelection) ([]*media.Media, bool, error) {
	shouldList := flags.yesPlaylist || (!flags.noPlaylist && looksLikeCollectionURL(rawURL))
	if !shouldList {
		return nil, false, nil
	}
	collection, err := client.List(ctx, rawURL)
	if err != nil {
		if errors.Is(err, media.ErrUnsupported) && !flags.yesPlaylist {
			return nil, false, nil
		}
		return nil, false, err
	}
	var allItems []*media.Media
	for item, itemErr := range collection.Items(ctx) {
		if itemErr != nil {
			return nil, false, itemErr
		}
		allItems = append(allItems, item)
	}
	return selectCollectionItems(allItems, selection, flags.limit, flags.reverse), true, nil
}
