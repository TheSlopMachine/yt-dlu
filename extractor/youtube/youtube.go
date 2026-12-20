// Package youtube extracts videos, Shorts, live streams, playlists, captions,
// chapters, and adaptive formats from YouTube using decoupled challenge and token interfaces.
package youtube

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"iter"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/TheSlopMachine/yt-dlu/challenge"
	"github.com/TheSlopMachine/yt-dlu/extract/jsonpath"
	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/media"
)

const extractorName = "youtube"

var (
	videoIDPattern     = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)
	playerIDPattern    = regexp.MustCompile(`/s/player/([A-Za-z0-9_-]+)/`)
	playerPathPattern  = regexp.MustCompile(`/s/player/[A-Za-z0-9_-]+/[^"'\\\s<>]+\.js`)
	shortPathPattern   = regexp.MustCompile(`^/(?:shorts|embed|live|v)/([A-Za-z0-9_-]{11})`)
	handlePattern      = regexp.MustCompile(`^/(@[A-Za-z0-9_.-]+|channel/[A-Za-z0-9_-]+|c/[A-Za-z0-9_.-]+)`)
	visitorDataPattern = regexp.MustCompile(`"VISITOR_DATA"\s*:\s*"([^"]+)"`)
	stsPattern         = regexp.MustCompile(`(?:signatureTimestamp|sts)\s*[:=]\s*(\d{4,6})`)
)

// Options configures optional challenge solving, PO tokens, and client selection.
type Options struct {
	Solver        challenge.ChallengeSolver
	Tokens        challenge.TokenProvider
	PlanCache     *challenge.PlanCache
	DefaultClient string
}

// YouTube implements extractor.Extractor and extractor.CollectionExtractor.
type YouTube struct {
	solver        challenge.ChallengeSolver
	tokens        challenge.TokenProvider
	planCache     *challenge.PlanCache
	defaultClient string
}

// New returns a stateless YouTube extractor using default options.
func New() extractor.Extractor {
	return NewWithOptions(Options{})
}

// NewWithOptions returns a YouTube extractor configured with explicit collaborators.
func NewWithOptions(options Options) *YouTube {
	clientName := options.DefaultClient
	if clientName == "" {
		clientName = "web"
	}
	return &YouTube{
		solver:        options.Solver,
		tokens:        options.Tokens,
		planCache:     options.PlanCache,
		defaultClient: clientName,
	}
}

// Info returns static metadata for registry registration.
func Info() extractor.SiteInfo {
	return extractor.SiteInfo{
		Name: extractorName,
		Domains: []string{
			"youtube.com",
			"*.youtube.com",
			"youtu.be",
			"youtube-nocookie.com",
			"www.youtube-nocookie.com",
		},
		Description: "YouTube videos, Shorts, live streams, playlists, and channels",
		Capabilities: media.Capabilities{
			SupportsPipe:      true,
			SupportsResume:    true,
			SupportsLive:      true,
			SupportsPlaylist:  true,
			SupportsAuth:      true,
			NeedsExternalTool: true,
			Idempotent:        true,
		},
	}
}

// Register adds the default YouTube extractor to registry.
func Register(registry *extractor.Registry) error {
	return registry.Register(New, Info())
}

// Name returns the canonical extractor name.
func (*YouTube) Name() string { return extractorName }

// Capabilities returns YouTube runtime capability flags.
func (*YouTube) Capabilities() media.Capabilities { return Info().Capabilities }

// InvalidatePlayer clears cached signature permutations, n-transforms, and player
// scripts for playerID. Call on HTTP 403 or sustained CDN throttle detection.
func (site *YouTube) InvalidatePlayer(playerID string) {
	if site.planCache != nil && playerID != "" {
		site.planCache.Invalidate(playerID)
	}
}

// Match accepts watch, youtu.be, Shorts, embed, live, playlist, and channel URLs.
func (*YouTube) Match(rawURL string) (extractor.Match, bool) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return extractor.Match{}, false
	}
	host := strings.ToLower(parsed.Hostname())
	switch {
	case host == "youtu.be":
		id := strings.Trim(parsed.Path, "/")
		if videoIDPattern.MatchString(id) {
			return extractor.Match{
				Extractor: extractorName,
				ID:        id,
				URL:       "https://www.youtube.com/watch?v=" + id,
				RawURL:    rawURL,
				Groups:    map[string]string{"kind": "video"},
			}, true
		}
		return extractor.Match{}, false
	case host == "youtube.com" || strings.HasSuffix(host, ".youtube.com") ||
		host == "youtube-nocookie.com" || host == "www.youtube-nocookie.com":
		if parsed.Path == "/watch" {
			id := parsed.Query().Get("v")
			if videoIDPattern.MatchString(id) {
				return extractor.Match{
					Extractor: extractorName,
					ID:        id,
					URL:       "https://www.youtube.com/watch?v=" + id,
					RawURL:    rawURL,
					Groups:    map[string]string{"kind": "video"},
				}, true
			}
		}
		if matches := shortPathPattern.FindStringSubmatch(parsed.Path); len(matches) >= 2 {
			kind := "video"
			if strings.HasPrefix(parsed.Path, "/shorts/") {
				kind = "short"
			}
			return extractor.Match{
				Extractor: extractorName,
				ID:        matches[1],
				URL:       "https://www.youtube.com/watch?v=" + matches[1],
				RawURL:    rawURL,
				Groups:    map[string]string{"kind": kind},
			}, true
		}
		if parsed.Path == "/playlist" {
			listID := parsed.Query().Get("list")
			if listID != "" {
				return extractor.Match{
					Extractor: extractorName,
					ID:        listID,
					URL:       "https://www.youtube.com/playlist?list=" + url.QueryEscape(listID),
					RawURL:    rawURL,
					Groups:    map[string]string{"kind": "playlist"},
				}, true
			}
		}
		if matches := handlePattern.FindStringSubmatch(parsed.Path); len(matches) >= 2 {
			return extractor.Match{
				Extractor: extractorName,
				ID:        matches[1],
				URL:       "https://www.youtube.com/" + matches[1],
				RawURL:    rawURL,
				Groups:    map[string]string{"kind": "channel"},
			}, true
		}
	}
	return extractor.Match{}, false
}

// Extract resolves one YouTube video or Short from its watch page.
func (site *YouTube) Extract(
	ctx context.Context,
	dependencies extractor.Dependencies,
	target extractor.Match,
) (*media.Media, error) {
	profiles := DefaultClients()
	profile := profiles[site.defaultClient]
	var headers []media.Header
	if profile.UserAgent != "" {
		headers = append(headers, media.Header{Name: "User-Agent", Value: profile.UserAgent})
	}

	pageBytes, _, err := extractor.FetchBytes(ctx, dependencies, extractorName, target.URL, headers)
	if err != nil {
		return nil, err
	}

	playerResponse, err := jsonpath.FindAssignedJSON(pageBytes, "ytInitialPlayerResponse")
	if err != nil {
		return nil, media.Wrap(media.ErrProtocol, extractorName, target.URL, "missing ytInitialPlayerResponse", err)
	}

	if playErr := checkPlayability(playerResponse, target.URL); playErr != nil {
		return nil, playErr
	}

	playerURL := extractPlayerURL(pageBytes)
	playerID := extractPlayerID(playerURL)

	poToken := ""
	activeTokens := site.tokens
	if dependencies.TokenProvider != nil {
		activeTokens = dependencies.TokenProvider
	}
	if activeTokens != nil && activeTokens.Available() {
		tokenResult, tokenErr := activeTokens.FetchToken(ctx, challenge.TokenRequest{
			Context:    challenge.TokenContextStream,
			ClientName: profile.ClientName,
			MediaID:    target.ID,
			PlayerURL:  playerURL,
		})
		if tokenErr == nil {
			poToken = tokenResult.Token
		} else {
			challenge.EmitWarning(dependencies.Events, extractorName, target.URL, "PO token fetch failed: "+tokenErr.Error())
		}
	}

	activeProfile := profile
	formats, drmOnly, err := site.extractFormats(ctx, dependencies, playerResponse, target, playerURL, playerID, poToken, activeProfile.UserAgent)
	if err != nil {
		return nil, err
	}
	if len(formats) == 0 && !drmOnly {
		// Modern watch-page web responses often omit direct stream URLs.
		// Follow yt-dlp's client order: tv_samsung (with /tv config + JS solver) -> visionos -> android -> ios.
		visitorData := extractVisitorData(pageBytes)
		var fallbackNames []string
		if site.solver != nil || dependencies.ChallengeSolver != nil {
			fallbackNames = append(fallbackNames, "tv_samsung")
		}
		fallbackNames = append(fallbackNames, "visionos", "android", "ios")

		for _, fallbackName := range fallbackNames {
			fallbackProfile, exists := profiles[fallbackName]
			if !exists {
				continue
			}
			activeVisitorData := visitorData
			activePlayerURL := playerURL
			activePlayerID := playerID
			signatureTimestamp := 0

			if fallbackProfile.ConfigURL != "" {
				if cfgBytes, _, cfgErr := extractor.FetchBytes(ctx, dependencies, extractorName, fallbackProfile.ConfigURL, []media.Header{{Name: "User-Agent", Value: fallbackProfile.UserAgent}}); cfgErr == nil {
					if v := extractVisitorData(cfgBytes); v != "" {
						activeVisitorData = v
					}
					if pURL := extractPlayerURL(cfgBytes); pURL != "" {
						activePlayerURL = pURL
						activePlayerID = extractPlayerID(pURL)
					}
				}
			}
			if fallbackProfile.RequiresJS && activePlayerURL != "" {
				signatureTimestamp = fetchSignatureTimestamp(ctx, dependencies, activePlayerURL, activePlayerID, site.planCache)
			}

			fallbackResponse, fallbackErr := fetchInnerTubePlayer(ctx, dependencies, target.ID, fallbackProfile, activeVisitorData, signatureTimestamp)
			if fallbackErr != nil {
				continue
			}
			if checkPlayability(fallbackResponse, target.URL) != nil {
				continue
			}
			fallbackFormats, fallbackDRMOnly, extractErr := site.extractFormats(ctx, dependencies, fallbackResponse, target, activePlayerURL, activePlayerID, poToken, fallbackProfile.UserAgent)
			if extractErr != nil {
				continue
			}
			if len(fallbackFormats) > 0 {
				formats = fallbackFormats
				activeProfile = fallbackProfile
				if existingTitle, _ := jsonpath.String(playerResponse, "videoDetails", "title"); existingTitle == "" {
					playerResponse = fallbackResponse
				}
				break
			}
			if fallbackDRMOnly {
				drmOnly = true
			}
		}
	}
	_ = activeProfile
	if len(formats) == 0 {
		if drmOnly {
			return nil, &media.Error{
				Kind:      media.ErrDRMProtected,
				Extractor: extractorName,
				URL:       media.RedactURL(target.URL),
				Message:   "all available formats are DRM protected",
				Hint:      "This video requires DRM decryption and cannot be downloaded.",
			}
		}
		return nil, media.New(media.ErrNotFound, extractorName, target.URL, "no playable formats found")
	}

	title, _ := jsonpath.String(playerResponse, "videoDetails", "title")
	description, _ := jsonpath.String(playerResponse, "videoDetails", "shortDescription")
	uploader, _ := jsonpath.String(playerResponse, "videoDetails", "author")
	uploaderID, _ := jsonpath.String(playerResponse, "videoDetails", "channelId")
	lengthSeconds, _ := jsonpath.Int64(playerResponse, "videoDetails", "lengthSeconds")
	isLive, _ := jsonpath.Bool(playerResponse, "videoDetails", "isLive")
	isUpcoming, _ := jsonpath.Bool(playerResponse, "videoDetails", "isUpcoming")
	isLiveContent, _ := jsonpath.Bool(playerResponse, "videoDetails", "isLiveContent")

	liveStatus := media.LiveNotLive
	switch {
	case isLive:
		liveStatus = media.LiveActive
	case isUpcoming:
		liveStatus = media.LiveUpcoming
	case isLiveContent:
		liveStatus = media.LiveWasLive
	}

	var channelURL string
	if uploaderID != "" {
		channelURL = "https://www.youtube.com/channel/" + uploaderID
	}

	item := &media.Media{
		SchemaVersion: media.SchemaVersion,
		ID:            target.ID,
		Extractor:     extractorName,
		WebURL:        target.URL,
		OriginalURL:   target.RawURL,
		Title:         title,
		Description:   description,
		Uploader:      uploader,
		UploaderID:    uploaderID,
		ChannelURL:    channelURL,
		Duration:      time.Duration(lengthSeconds) * time.Second,
		LiveStatus:    liveStatus,
		Availability:  media.AvailabilityPublic,
		Formats:       formats,
		Subtitles:     extractSubtitles(playerResponse),
		Thumbnails:    extractThumbnails(playerResponse),
		FetchedAt:     time.Now().UTC(),
	}

	if initialData, err := jsonpath.FindAssignedJSON(pageBytes, "ytInitialData"); err == nil {
		item.Chapters = extractChapters(initialData, item.Duration)
	}

	return item, nil
}

// ExtractCollection lazily iterates playlist or channel video entries.
func (site *YouTube) ExtractCollection(
	ctx context.Context,
	dependencies extractor.Dependencies,
	target extractor.Match,
) (*media.Collection, error) {
	pageBytes, _, err := extractor.FetchBytes(ctx, dependencies, extractorName, target.URL, nil)
	if err != nil {
		return nil, err
	}
	initialData, err := jsonpath.FindAssignedJSON(pageBytes, "ytInitialData")
	if err != nil {
		return nil, media.Wrap(media.ErrProtocol, extractorName, target.URL, "missing ytInitialData", err)
	}

	title, _ := jsonpath.String(initialData, "metadata", "playlistMetadataRenderer", "title")
	if title == "" {
		title = target.ID
	}

	items := extractPlaylistItems(initialData)
	iteratorFactory := func(iterCtx context.Context) iter.Seq2[*media.Media, error] {
		return func(yield func(*media.Media, error) bool) {
			for _, entry := range items {
				if iterCtx.Err() != nil {
					yield(nil, media.Wrap(media.ErrCanceled, extractorName, target.URL, "playlist iteration canceled", iterCtx.Err()))
					return
				}
				if !yield(entry, nil) {
					return
				}
			}
		}
	}

	return media.NewCollection(
		target.ID,
		extractorName,
		target.URL,
		iteratorFactory,
		media.WithCollectionMetadata(title, "", "", len(items)),
	), nil
}

func checkPlayability(playerResponse any, rawURL string) error {
	status, _ := jsonpath.String(playerResponse, "playabilityStatus", "status")
	reason, _ := jsonpath.String(playerResponse, "playabilityStatus", "reason")
	switch strings.ToUpper(status) {
	case "", "OK":
		return nil
	case "LOGIN_REQUIRED":
		return &media.Error{
			Kind:      media.ErrAuthRequired,
			Extractor: extractorName,
			URL:       media.RedactURL(rawURL),
			Message:   firstNonEmpty(reason, "login required"),
			Hint:      "Sign in and pass cookies via --cookies to access this video.",
		}
	case "UNPLAYABLE":
		lower := strings.ToLower(reason)
		if strings.Contains(lower, "country") || strings.Contains(lower, "region") {
			return &media.Error{
				Kind:      media.ErrGeoBlocked,
				Extractor: extractorName,
				URL:       media.RedactURL(rawURL),
				Message:   reason,
				Hint:      "This video is restricted in your current region.",
			}
		}
		return media.New(media.ErrNotFound, extractorName, rawURL, firstNonEmpty(reason, "video unplayable"))
	default:
		return media.New(media.ErrNotFound, extractorName, rawURL, firstNonEmpty(reason, "video unavailable"))
	}
}

type pendingFormat struct {
	format   media.Format
	cipherS  string
	cipherSP string
	nParam   string
}

func (site *YouTube) extractFormats(
	ctx context.Context,
	dependencies extractor.Dependencies,
	playerResponse any,
	target extractor.Match,
	playerURL string,
	playerID string,
	poToken string,
	userAgent string,
) ([]media.Format, bool, error) {
	var formatHeaders []media.Header
	if userAgent != "" {
		formatHeaders = []media.Header{{Name: "User-Agent", Value: userAgent}}
	}
	var pending []pendingFormat
	drmOnly := false

	collect := func(rawFormats []any) {
		for _, entry := range rawFormats {
			formatMap, ok := entry.(map[string]any)
			if !ok {
				continue
			}
			drmFamilies, _ := jsonpath.Slice(formatMap, "drmFamilies")
			hasDRM := len(drmFamilies) > 0
			if hasDRM {
				drmOnly = true
			}

			rawURL, _ := jsonpath.String(formatMap, "url")
			cipherS := ""
			cipherSP := "sig"
			if rawURL == "" {
				cipherRaw, _ := jsonpath.String(formatMap, "signatureCipher")
				if cipherRaw == "" {
					cipherRaw, _ = jsonpath.String(formatMap, "cipher")
				}
				if cipherRaw != "" {
					params, err := url.ParseQuery(cipherRaw)
					if err == nil {
						rawURL = params.Get("url")
						cipherS = params.Get("s")
						if paramName := params.Get("sp"); paramName != "" {
							cipherSP = paramName
						}
					}
				}
			}
			if rawURL == "" {
				continue
			}

			parsedStream, err := url.Parse(rawURL)
			nParam := ""
			if err == nil {
				nParam = parsedStream.Query().Get("n")
			}

			itag, _ := jsonpath.Int64(formatMap, "itag")
			mimeType, _ := jsonpath.String(formatMap, "mimeType")
			container, videoCodec, audioCodec := parseMIMEType(mimeType)
			width, _ := jsonpath.Int64(formatMap, "width")
			height, _ := jsonpath.Int64(formatMap, "height")
			bitrate, _ := jsonpath.Int64(formatMap, "bitrate")
			contentLength, _ := jsonpath.Int64(formatMap, "contentLength")
			fps, _ := jsonpath.Float64(formatMap, "fps")

			pending = append(pending, pendingFormat{
				format: media.Format{
					ID:           strconv.FormatInt(itag, 10),
					URL:          rawURL,
					Protocol:     media.ProtocolHTTPS,
					Container:    container,
					VideoCodec:   videoCodec,
					AudioCodec:   audioCodec,
					Width:        int(width),
					Height:       int(height),
					FrameRate:    fps,
					Bitrate:      bitrate,
					SizeBytes:    contentLength,
					DRMProtected: hasDRM,
					Headers:      formatHeaders,
				},
				cipherS:  cipherS,
				cipherSP: cipherSP,
				nParam:   nParam,
			})
		}
	}

	if direct, ok := jsonpath.Slice(playerResponse, "streamingData", "formats"); ok {
		collect(direct)
	}
	if adaptive, ok := jsonpath.Slice(playerResponse, "streamingData", "adaptiveFormats"); ok {
		collect(adaptive)
	}

	sigInputs := uniqueNonEmpty(pending, func(item pendingFormat) string { return item.cipherS })
	nInputs := uniqueNonEmpty(pending, func(item pendingFormat) string { return item.nParam })

	solvedSig := make(map[string]string)
	solvedN := make(map[string]string)
	activeSolver := site.solver
	if dependencies.ChallengeSolver != nil {
		activeSolver = dependencies.ChallengeSolver
	}
	if activeSolver != nil && (len(sigInputs) > 0 || len(nInputs) > 0) {
		var requests []challenge.ChallengeRequest
		if len(sigInputs) > 0 {
			requests = append(requests, challenge.ChallengeRequest{
				Kind:      challenge.KindSignature,
				PlayerURL: playerURL,
				PlayerID:  playerID,
				MediaID:   target.ID,
				Inputs:    sigInputs,
			})
		}
		if len(nInputs) > 0 {
			requests = append(requests, challenge.ChallengeRequest{
				Kind:      challenge.KindThrottleN,
				PlayerURL: playerURL,
				PlayerID:  playerID,
				MediaID:   target.ID,
				Inputs:    nInputs,
			})
		}
		results, err := activeSolver.Solve(ctx, requests)
		if err != nil {
			challenge.EmitWarning(dependencies.Events, extractorName, target.URL, "challenge solver failed: "+err.Error())
		} else {
			for _, result := range results {
				if result.Kind == challenge.KindSignature {
					for key, value := range result.Outputs {
						solvedSig[key] = value
					}
				} else if result.Kind == challenge.KindThrottleN {
					for key, value := range result.Outputs {
						solvedN[key] = value
					}
				}
			}
		}
	}

	var formats []media.Format
	for _, entry := range pending {
		if entry.format.DRMProtected {
			continue
		}
		streamURL := entry.format.URL
		if entry.cipherS != "" {
			signature, ok := solvedSig[entry.cipherS]
			if !ok {
				// Exclude formats whose required signature decipher failed.
				continue
			}
			parsed, err := url.Parse(streamURL)
			if err != nil {
				continue
			}
			query := parsed.Query()
			query.Set(entry.cipherSP, signature)
			parsed.RawQuery = query.Encode()
			streamURL = parsed.String()
		}
		if entry.nParam != "" {
			if transformed, ok := solvedN[entry.nParam]; ok {
				if parsed, err := url.Parse(streamURL); err == nil {
					query := parsed.Query()
					query.Set("n", transformed)
					parsed.RawQuery = query.Encode()
					streamURL = parsed.String()
				}
			}
		}
		if poToken != "" {
			if parsed, err := url.Parse(streamURL); err == nil {
				query := parsed.Query()
				query.Set("pot", poToken)
				parsed.RawQuery = query.Encode()
				streamURL = parsed.String()
			}
		}
		entry.format.URL = streamURL
		formats = append(formats, entry.format)
	}

	if hlsURL, ok := jsonpath.String(playerResponse, "streamingData", "hlsManifestUrl"); ok && hlsURL != "" {
		formats = append(formats, media.Format{
			ID:        "hls",
			URL:       hlsURL,
			Protocol:  media.ProtocolHLS,
			Container: media.ContainerMP4,
			Headers:   formatHeaders,
		})
	}
	if dashURL, ok := jsonpath.String(playerResponse, "streamingData", "dashManifestUrl"); ok && dashURL != "" {
		formats = append(formats, media.Format{
			ID:        "dash",
			URL:       dashURL,
			Protocol:  media.ProtocolDASH,
			Container: media.ContainerMP4,
			Headers:   formatHeaders,
		})
	}

	return formats, drmOnly, nil
}

func extractSubtitles(playerResponse any) []media.Subtitle {
	rawTracks, ok := jsonpath.Slice(playerResponse, "captions", "playerCaptionsTracklistRenderer", "captionTracks")
	if !ok {
		return nil
	}
	subtitles := make([]media.Subtitle, 0, len(rawTracks))
	for _, entry := range rawTracks {
		language, _ := jsonpath.String(entry, "languageCode")
		baseURL, _ := jsonpath.String(entry, "baseUrl")
		if baseURL == "" {
			continue
		}
		name, _ := jsonpath.String(entry, "name", "simpleText")
		kind, _ := jsonpath.String(entry, "kind")
		subtitles = append(subtitles, media.Subtitle{
			Language:  language,
			Name:      name,
			Format:    "srv3",
			URL:       baseURL,
			Automatic: kind == "asr",
		})
	}
	return subtitles
}

func extractThumbnails(playerResponse any) []media.Thumbnail {
	rawThumbs, ok := jsonpath.Slice(playerResponse, "videoDetails", "thumbnail", "thumbnails")
	if !ok {
		return nil
	}
	thumbnails := make([]media.Thumbnail, 0, len(rawThumbs))
	for _, entry := range rawThumbs {
		thumbURL, _ := jsonpath.String(entry, "url")
		if thumbURL == "" {
			continue
		}
		width, _ := jsonpath.Int64(entry, "width")
		height, _ := jsonpath.Int64(entry, "height")
		thumbnails = append(thumbnails, media.Thumbnail{
			URL:    thumbURL,
			Width:  int(width),
			Height: int(height),
		})
	}
	return thumbnails
}

func extractChapters(initialData any, totalDuration time.Duration) []media.Chapter {
	// Simplified walk matching playerOverlays chapter renderers when present.
	rawChapters, ok := jsonpath.Slice(initialData, "playerOverlays", "playerOverlayRenderer", "decoratedPlayerBarRenderer", "decoratedPlayerBarRenderer", "playerBar", "multiMarkersPlayerBarRenderer", "markersMap", 0, "value", "chapters")
	if !ok {
		return nil
	}
	chapters := make([]media.Chapter, 0, len(rawChapters))
	for index, entry := range rawChapters {
		title, _ := jsonpath.String(entry, "chapterRenderer", "title", "simpleText")
		startMS, _ := jsonpath.Int64(entry, "chapterRenderer", "timeRangeStartMillis")
		end := totalDuration
		if index+1 < len(rawChapters) {
			if nextMS, ok := jsonpath.Int64(rawChapters[index+1], "chapterRenderer", "timeRangeStartMillis"); ok {
				end = time.Duration(nextMS) * time.Millisecond
			}
		}
		chapters = append(chapters, media.Chapter{
			Title: title,
			Start: time.Duration(startMS) * time.Millisecond,
			End:   end,
		})
	}
	return chapters
}

func extractPlaylistItems(initialData any) []*media.Media {
	rawContents, ok := jsonpath.Slice(initialData, "contents", "twoColumnBrowseResultsRenderer", "tabs", 0, "tabRenderer", "content", "sectionListRenderer", "contents", 0, "itemSectionRenderer", "contents", 0, "playlistVideoListRenderer", "contents")
	if !ok {
		return nil
	}
	var items []*media.Media
	for _, entry := range rawContents {
		videoID, ok := jsonpath.String(entry, "playlistVideoRenderer", "videoId")
		if !ok || videoID == "" {
			continue
		}
		title, _ := jsonpath.String(entry, "playlistVideoRenderer", "title", "runs", 0, "text")
		lengthSeconds, _ := jsonpath.Int64(entry, "playlistVideoRenderer", "lengthSeconds")
		items = append(items, &media.Media{
			SchemaVersion: media.SchemaVersion,
			ID:            videoID,
			Extractor:     extractorName,
			WebURL:        "https://www.youtube.com/watch?v=" + videoID,
			Title:         title,
			Duration:      time.Duration(lengthSeconds) * time.Second,
			LiveStatus:    media.LiveNotLive,
			Availability:  media.AvailabilityPublic,
			FetchedAt:     time.Now().UTC(),
		})
	}
	return items
}

func parseMIMEType(raw string) (media.Container, media.Codec, media.Codec) {
	parts := strings.Split(raw, ";")
	mediaType := strings.ToLower(strings.TrimSpace(parts[0]))
	container := media.ContainerUnknown
	switch mediaType {
	case "video/mp4":
		container = media.ContainerMP4
	case "video/webm", "audio/webm":
		container = media.ContainerWebM
	case "audio/mp4":
		container = media.ContainerM4A
	}

	var videoCodec, audioCodec media.Codec
	for _, part := range parts[1:] {
		trimmed := strings.TrimSpace(part)
		if !strings.HasPrefix(strings.ToLower(trimmed), "codecs=") {
			continue
		}
		codecList := strings.Trim(trimmed[len("codecs="):], `"`)
		for _, token := range strings.Split(codecList, ",") {
			profile := strings.TrimSpace(token)
			lower := strings.ToLower(profile)
			switch {
			case strings.HasPrefix(lower, "avc1"):
				videoCodec = media.Codec{Family: media.CodecH264, Profile: profile}
			case strings.HasPrefix(lower, "hev1"), strings.HasPrefix(lower, "hvc1"):
				videoCodec = media.Codec{Family: media.CodecH265, Profile: profile}
			case strings.HasPrefix(lower, "vp9"), strings.HasPrefix(lower, "vp09"):
				videoCodec = media.Codec{Family: media.CodecVP9, Profile: profile}
			case strings.HasPrefix(lower, "av01"):
				videoCodec = media.Codec{Family: media.CodecAV1, Profile: profile}
			case strings.HasPrefix(lower, "mp4a"):
				audioCodec = media.Codec{Family: media.CodecAAC, Profile: profile}
			case strings.HasPrefix(lower, "opus"):
				audioCodec = media.Codec{Family: media.CodecOpus, Profile: profile}
			}
		}
	}
	return container, videoCodec, audioCodec
}

func extractPlayerURL(pageBytes []byte) string {
	if fullPath := playerPathPattern.Find(pageBytes); len(fullPath) > 0 {
		return "https://www.youtube.com" + string(fullPath)
	}
	if match := playerIDPattern.Find(pageBytes); len(match) > 0 {
		return "https://www.youtube.com" + string(match) + "base.js"
	}
	return ""
}

func extractPlayerID(playerURL string) string {
	matches := playerIDPattern.FindStringSubmatch(playerURL)
	if len(matches) >= 2 {
		return matches[1]
	}
	return ""
}

func uniqueNonEmpty(items []pendingFormat, selectValue func(pendingFormat) string) []string {
	seen := make(map[string]struct{})
	var unique []string
	for _, item := range items {
		value := selectValue(item)
		if value == "" {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		unique = append(unique, value)
	}
	return unique
}

func fetchInnerTubePlayer(
	ctx context.Context,
	dependencies extractor.Dependencies,
	videoID string,
	profile ClientProfile,
	visitorData string,
	signatureTimestamp int,
) (any, error) {
	if dependencies.Transport == nil {
		return nil, media.New(media.ErrInvalidInput, extractorName, "", "transport is nil")
	}
	clientPayload := map[string]any{
		"clientName":    profile.ClientName,
		"clientVersion": profile.ClientVersion,
		"hl":            "en",
		"gl":            "US",
	}
	if visitorData != "" {
		clientPayload["visitorData"] = visitorData
	}
	if profile.AndroidSDK > 0 {
		clientPayload["androidSdkVersion"] = profile.AndroidSDK
	}
	if profile.DeviceMake != "" {
		clientPayload["deviceMake"] = profile.DeviceMake
	}
	if profile.DeviceModel != "" {
		clientPayload["deviceModel"] = profile.DeviceModel
	}
	if profile.OSName != "" {
		clientPayload["osName"] = profile.OSName
	}
	if profile.OSVersion != "" {
		clientPayload["osVersion"] = profile.OSVersion
	}
	payload := map[string]any{
		"context":        map[string]any{"client": clientPayload},
		"videoId":        videoID,
		"contentCheckOk": true,
		"racyCheckOk":    true,
	}
	if signatureTimestamp > 0 {
		payload["playbackContext"] = map[string]any{
			"contentPlaybackContext": map[string]any{
				"html5Preference":    "HTML5_PREF_WANTS",
				"signatureTimestamp": signatureTimestamp,
			},
		}
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	const endpoint = "https://www.youtube.com/youtubei/v1/player?prettyPrint=false"
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	if profile.UserAgent != "" {
		request.Header.Set("User-Agent", profile.UserAgent)
	}
	if visitorData != "" {
		request.Header.Set("X-Goog-Visitor-Id", visitorData)
	}
	response, err := dependencies.Transport.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, media.New(media.ErrProtocol, extractorName, endpoint, http.StatusText(response.StatusCode))
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, extractor.DefaultMaxBodyBytes))
	if err != nil {
		return nil, err
	}
	return jsonpath.Decode(raw)
}

func extractVisitorData(pageBytes []byte) string {
	if matches := visitorDataPattern.FindSubmatch(pageBytes); len(matches) >= 2 {
		return string(matches[1])
	}
	return ""
}

func fetchSignatureTimestamp(
	ctx context.Context,
	dependencies extractor.Dependencies,
	playerURL string,
	playerID string,
	planCache *challenge.PlanCache,
) int {
	var script []byte
	if planCache != nil && playerID != "" {
		if cached, _, ok := planCache.GetScript(playerID, "base"); ok {
			script = cached
		}
	}
	if len(script) == 0 {
		fetched, _, err := extractor.FetchBytes(ctx, dependencies, extractorName, playerURL, nil)
		if err != nil {
			return 0
		}
		script = fetched
		if planCache != nil && playerID != "" {
			planCache.SetScript(playerID, "base", script, "")
		}
	}
	if matches := stsPattern.FindSubmatch(script); len(matches) >= 2 {
		if value, err := strconv.Atoi(string(matches[1])); err == nil {
			return value
		}
	}
	return 0
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

// Keep json import explicitly exercised for future InnerTube POST payloads.
var _ = json.Marshal
