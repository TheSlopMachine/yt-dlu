package manifest

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/TheSlopMachine/yt-dlu/media"
)

// DASHManifest represents a parsed MPEG-DASH MPD document.
type DASHManifest struct {
	BaseURL                    string
	Type                       string // "static" or "dynamic"
	IsLive                     bool
	MediaPresentationDuration  time.Duration
	MinimumUpdatePeriod        time.Duration
	TimeShiftBufferDepth       time.Duration
	SuggestedPresentationDelay time.Duration
	AvailabilityStartTime      *time.Time
	HasDRM                     bool
	Periods                    []DASHPeriod
}

// DASHPeriod represents one Period inside a DASH manifest.
type DASHPeriod struct {
	ID             string
	Start          time.Duration
	Duration       time.Duration
	BaseURL        string
	AdaptationSets []DASHAdaptationSet
}

// DASHAdaptationSet groups related media representations (video, audio, subtitles).
type DASHAdaptationSet struct {
	ID                string
	ContentType       string
	MimeType          string
	Language          string
	Codecs            string
	BaseURL           string
	HasDRM            bool
	ContentProtection []DASHContentProtection
	Representations   []DASHRepresentation
}

// DASHContentProtection describes a ContentProtection element.
type DASHContentProtection struct {
	SchemeIDURI string
	Value       string
	IsDRM       bool
}

// DASHRepresentation describes one encoded DASH media track.
type DASHRepresentation struct {
	ID                  string
	Bandwidth           int64
	Width               int
	Height              int
	FrameRate           string
	Codecs              string
	MimeType            string
	SampleRate          int
	AudioChannels       string
	BaseURL             string
	InitializationURL   string
	InitializationRange string
	IndexRange          string
	HasDRM              bool
	Segments            []DASHSegment
}

// DASHSegment represents one resolved segment URL or byte range.
type DASHSegment struct {
	URL       string
	ByteRange string
	Number    int64
	Time      int64
	Duration  int64
	IsInit    bool
}

type xmlMPD struct {
	Type                       string      `xml:"type,attr"`
	MediaPresentationDuration  string      `xml:"mediaPresentationDuration,attr"`
	MinimumUpdatePeriod        string      `xml:"minimumUpdatePeriod,attr"`
	TimeShiftBufferDepth       string      `xml:"timeShiftBufferDepth,attr"`
	SuggestedPresentationDelay string      `xml:"suggestedPresentationDelay,attr"`
	AvailabilityStartTime      string      `xml:"availabilityStartTime,attr"`
	BaseURLs                   []string    `xml:"BaseURL"`
	Periods                    []xmlPeriod `xml:"Period"`
}

type xmlPeriod struct {
	ID             string             `xml:"id,attr"`
	Start          string             `xml:"start,attr"`
	Duration       string             `xml:"duration,attr"`
	BaseURLs       []string           `xml:"BaseURL"`
	AdaptationSets []xmlAdaptationSet `xml:"AdaptationSet"`
}

type xmlAdaptationSet struct {
	ID                string                 `xml:"id,attr"`
	ContentType       string                 `xml:"contentType,attr"`
	MimeType          string                 `xml:"mimeType,attr"`
	Language          string                 `xml:"lang,attr"`
	Codecs            string                 `xml:"codecs,attr"`
	FrameRate         string                 `xml:"frameRate,attr"`
	BaseURLs          []string               `xml:"BaseURL"`
	ContentProtection []xmlContentProtection `xml:"ContentProtection"`
	SegmentTemplate   *xmlSegmentTemplate    `xml:"SegmentTemplate"`
	SegmentList       *xmlSegmentList        `xml:"SegmentList"`
	SegmentBase       *xmlSegmentBase        `xml:"SegmentBase"`
	Representations   []xmlRepresentation    `xml:"Representation"`
}

type xmlContentProtection struct {
	SchemeIDURI string `xml:"schemeIdUri,attr"`
	Value       string `xml:"value,attr"`
}

type xmlRepresentation struct {
	ID                string                 `xml:"id,attr"`
	Bandwidth         int64                  `xml:"bandwidth,attr"`
	Width             int                    `xml:"width,attr"`
	Height            int                    `xml:"height,attr"`
	FrameRate         string                 `xml:"frameRate,attr"`
	Codecs            string                 `xml:"codecs,attr"`
	MimeType          string                 `xml:"mimeType,attr"`
	AudioSamplingRate int                    `xml:"audioSamplingRate,attr"`
	BaseURLs          []string               `xml:"BaseURL"`
	ContentProtection []xmlContentProtection `xml:"ContentProtection"`
	SegmentTemplate   *xmlSegmentTemplate    `xml:"SegmentTemplate"`
	SegmentList       *xmlSegmentList        `xml:"SegmentList"`
	SegmentBase       *xmlSegmentBase        `xml:"SegmentBase"`
}

type xmlSegmentTemplate struct {
	Timescale       int64               `xml:"timescale,attr"`
	Duration        int64               `xml:"duration,attr"`
	StartNumber     int64               `xml:"startNumber,attr"`
	Initialization  string              `xml:"initialization,attr"`
	Media           string              `xml:"media,attr"`
	SegmentTimeline *xmlSegmentTimeline `xml:"SegmentTimeline"`
}

type xmlSegmentTimeline struct {
	Entries []xmlTimelineS `xml:"S"`
}

type xmlTimelineS struct {
	Time     *int64 `xml:"t,attr"`
	Duration int64  `xml:"d,attr"`
	Repeat   int64  `xml:"r,attr"`
}

type xmlSegmentList struct {
	Timescale      int64             `xml:"timescale,attr"`
	Duration       int64             `xml:"duration,attr"`
	StartNumber    int64             `xml:"startNumber,attr"`
	Initialization *xmlInitSegment   `xml:"Initialization"`
	SegmentURLs    []xmlSegmentEntry `xml:"SegmentURL"`
}

type xmlSegmentBase struct {
	IndexRange     string          `xml:"indexRange,attr"`
	Initialization *xmlInitSegment `xml:"Initialization"`
}

type xmlInitSegment struct {
	SourceURL string `xml:"sourceURL,attr"`
	Range     string `xml:"range,attr"`
}

type xmlSegmentEntry struct {
	Media      string `xml:"media,attr"`
	MediaRange string `xml:"mediaRange,attr"`
}

// ParseDASH parses an MPEG-DASH MPD XML document and expands segment templates/lists/bases.
func ParseDASH(body []byte, baseURL string) (*DASHManifest, error) {
	trimmed := bytes.TrimPrefix(body, []byte{0xEF, 0xBB, 0xBF})
	var raw xmlMPD
	if err := xml.Unmarshal(trimmed, &raw); err != nil {
		return nil, media.Wrap(media.ErrProtocol, "manifest", baseURL, "failed to parse DASH MPD XML", err)
	}

	mpdBase := baseURL
	if len(raw.BaseURLs) > 0 {
		mpdBase = resolveManifestURL(baseURL, strings.TrimSpace(raw.BaseURLs[0]))
	}
	manifestType := strings.ToLower(strings.TrimSpace(raw.Type))
	if manifestType == "" {
		manifestType = "static"
	}

	manifest := &DASHManifest{
		BaseURL:                    mpdBase,
		Type:                       manifestType,
		IsLive:                     manifestType == "dynamic",
		MediaPresentationDuration:  parseISO8601Duration(raw.MediaPresentationDuration),
		MinimumUpdatePeriod:        parseISO8601Duration(raw.MinimumUpdatePeriod),
		TimeShiftBufferDepth:       parseISO8601Duration(raw.TimeShiftBufferDepth),
		SuggestedPresentationDelay: parseISO8601Duration(raw.SuggestedPresentationDelay),
	}
	if raw.AvailabilityStartTime != "" {
		if parsedTime, err := time.Parse(time.RFC3339, strings.TrimSpace(raw.AvailabilityStartTime)); err == nil {
			utc := parsedTime.UTC()
			manifest.AvailabilityStartTime = &utc
		}
	}

	for _, rawPeriod := range raw.Periods {
		periodBase := mpdBase
		if len(rawPeriod.BaseURLs) > 0 {
			periodBase = resolveManifestURL(mpdBase, strings.TrimSpace(rawPeriod.BaseURLs[0]))
		}
		periodDuration := parseISO8601Duration(rawPeriod.Duration)
		if periodDuration == 0 && len(raw.Periods) == 1 {
			periodDuration = manifest.MediaPresentationDuration
		}
		period := DASHPeriod{
			ID:       rawPeriod.ID,
			Start:    parseISO8601Duration(rawPeriod.Start),
			Duration: periodDuration,
			BaseURL:  periodBase,
		}

		for _, rawSet := range rawPeriod.AdaptationSets {
			setBase := periodBase
			if len(rawSet.BaseURLs) > 0 {
				setBase = resolveManifestURL(periodBase, strings.TrimSpace(rawSet.BaseURLs[0]))
			}
			setProtections, setHasDRM := parseDASHProtections(rawSet.ContentProtection)
			if setHasDRM {
				manifest.HasDRM = true
			}

			adaptationSet := DASHAdaptationSet{
				ID:                rawSet.ID,
				ContentType:       rawSet.ContentType,
				MimeType:          rawSet.MimeType,
				Language:          rawSet.Language,
				Codecs:            rawSet.Codecs,
				BaseURL:           setBase,
				HasDRM:            setHasDRM,
				ContentProtection: setProtections,
			}

			for _, rawRep := range rawSet.Representations {
				repBase := setBase
				if len(rawRep.BaseURLs) > 0 {
					repBase = resolveManifestURL(setBase, strings.TrimSpace(rawRep.BaseURLs[0]))
				}
				_, repHasDRM := parseDASHProtections(rawRep.ContentProtection)
				hasDRM := setHasDRM || repHasDRM
				if hasDRM {
					manifest.HasDRM = true
				}

				codecs := rawRep.Codecs
				if codecs == "" {
					codecs = rawSet.Codecs
				}
				mimeType := rawRep.MimeType
				if mimeType == "" {
					mimeType = rawSet.MimeType
				}
				frameRate := rawRep.FrameRate
				if frameRate == "" {
					frameRate = rawSet.FrameRate
				}

				representation := DASHRepresentation{
					ID:         rawRep.ID,
					Bandwidth:  rawRep.Bandwidth,
					Width:      rawRep.Width,
					Height:     rawRep.Height,
					FrameRate:  frameRate,
					Codecs:     codecs,
					MimeType:   mimeType,
					SampleRate: rawRep.AudioSamplingRate,
					BaseURL:    repBase,
					HasDRM:     hasDRM,
				}

				template := mergeSegmentTemplate(rawSet.SegmentTemplate, rawRep.SegmentTemplate)
				segmentList := rawRep.SegmentList
				if segmentList == nil {
					segmentList = rawSet.SegmentList
				}
				segmentBase := rawRep.SegmentBase
				if segmentBase == nil {
					segmentBase = rawSet.SegmentBase
				}

				switch {
				case template != nil:
					expandSegmentTemplate(&representation, template, repBase, periodDuration)
				case segmentList != nil:
					expandSegmentList(&representation, segmentList, repBase)
				case segmentBase != nil:
					representation.IndexRange = segmentBase.IndexRange
					if segmentBase.Initialization != nil {
						representation.InitializationRange = segmentBase.Initialization.Range
						if segmentBase.Initialization.SourceURL != "" {
							representation.InitializationURL = resolveManifestURL(repBase, segmentBase.Initialization.SourceURL)
						} else {
							representation.InitializationURL = repBase
						}
					}
					if repBase != "" {
						representation.Segments = append(representation.Segments, DASHSegment{
							URL: repBase,
						})
					}
				case repBase != "":
					representation.Segments = append(representation.Segments, DASHSegment{
						URL: repBase,
					})
				}

				adaptationSet.Representations = append(adaptationSet.Representations, representation)
			}
			period.AdaptationSets = append(period.AdaptationSets, adaptationSet)
		}
		manifest.Periods = append(manifest.Periods, period)
	}

	return manifest, nil
}

func parseDASHProtections(items []xmlContentProtection) ([]DASHContentProtection, bool) {
	if len(items) == 0 {
		return nil, false
	}
	result := make([]DASHContentProtection, 0, len(items))
	hasDRM := false
	for _, item := range items {
		lower := strings.ToLower(item.SchemeIDURI)
		// Any ContentProtection scheme other than empty/clearkey indicates DRM protection.
		isDRM := lower != "" &&
			strings.Contains(lower, "mp4protection") ||
			strings.Contains(lower, "edef8ba9-79d6-4ace-a3c8-27dcd51d21ed") || // Widevine
			strings.Contains(lower, "9a04f079-9840-4286-ab92-e65be0885f95") || // PlayReady
			strings.Contains(lower, "94ce86fb-07ff-4f43-adb8-93d2fa968ca2") || // FairPlay
			strings.Contains(lower, "5e629af5-38da-4063-8977-97ffbd9902d4") || // Marlin
			strings.Contains(lower, "f239e769-efa3-4850-9c16-a903c6932efb") || // Adobe Primetime
			strings.Contains(lower, "drm")
		if isDRM {
			hasDRM = true
		}
		result = append(result, DASHContentProtection{
			SchemeIDURI: item.SchemeIDURI,
			Value:       item.Value,
			IsDRM:       isDRM,
		})
	}
	return result, hasDRM
}

func mergeSegmentTemplate(parent, child *xmlSegmentTemplate) *xmlSegmentTemplate {
	if parent == nil {
		return child
	}
	if child == nil {
		return parent
	}
	merged := *parent
	if child.Timescale > 0 {
		merged.Timescale = child.Timescale
	}
	if child.Duration > 0 {
		merged.Duration = child.Duration
	}
	if child.StartNumber > 0 {
		merged.StartNumber = child.StartNumber
	}
	if child.Initialization != "" {
		merged.Initialization = child.Initialization
	}
	if child.Media != "" {
		merged.Media = child.Media
	}
	if child.SegmentTimeline != nil {
		merged.SegmentTimeline = child.SegmentTimeline
	}
	return &merged
}

func expandSegmentTemplate(rep *DASHRepresentation, template *xmlSegmentTemplate, baseURL string, periodDuration time.Duration) {
	timescale := template.Timescale
	if timescale <= 0 {
		timescale = 1
	}
	startNumber := template.StartNumber
	if startNumber <= 0 {
		startNumber = 1
	}
	if template.Initialization != "" {
		initPath := substituteDASHTemplate(template.Initialization, rep.ID, rep.Bandwidth, 0, 0)
		rep.InitializationURL = resolveManifestURL(baseURL, initPath)
	}
	if template.Media == "" {
		return
	}

	if template.SegmentTimeline != nil && len(template.SegmentTimeline.Entries) > 0 {
		var currentTime int64
		currentNumber := startNumber
		for _, entry := range template.SegmentTimeline.Entries {
			if entry.Time != nil {
				currentTime = *entry.Time
			}
			repeat := entry.Repeat
			if repeat < 0 {
				if entry.Duration > 0 && periodDuration > 0 {
					endTicks := int64(math.Round(periodDuration.Seconds() * float64(timescale)))
					remaining := endTicks - currentTime
					if remaining > 0 {
						repeat = (remaining+entry.Duration-1)/entry.Duration - 1
					} else {
						repeat = 0
					}
				} else {
					repeat = 0
				}
			}
			for step := int64(0); step <= repeat; step++ {
				mediaPath := substituteDASHTemplate(template.Media, rep.ID, rep.Bandwidth, currentNumber, currentTime)
				rep.Segments = append(rep.Segments, DASHSegment{
					URL:      resolveManifestURL(baseURL, mediaPath),
					Number:   currentNumber,
					Time:     currentTime,
					Duration: entry.Duration,
				})
				currentTime += entry.Duration
				currentNumber++
			}
		}
		return
	}

	if template.Duration > 0 && periodDuration > 0 {
		totalTicks := periodDuration.Seconds() * float64(timescale)
		count := int64(math.Ceil(totalTicks / float64(template.Duration)))
		// Cap runaway expansion on malformed manifests.
		if count > 100000 {
			count = 100000
		}
		for index := int64(0); index < count; index++ {
			number := startNumber + index
			timestamp := index * template.Duration
			mediaPath := substituteDASHTemplate(template.Media, rep.ID, rep.Bandwidth, number, timestamp)
			rep.Segments = append(rep.Segments, DASHSegment{
				URL:      resolveManifestURL(baseURL, mediaPath),
				Number:   number,
				Time:     timestamp,
				Duration: template.Duration,
			})
		}
	}
}

func expandSegmentList(rep *DASHRepresentation, list *xmlSegmentList, baseURL string) {
	if list.Initialization != nil {
		rep.InitializationRange = list.Initialization.Range
		if list.Initialization.SourceURL != "" {
			rep.InitializationURL = resolveManifestURL(baseURL, list.Initialization.SourceURL)
		} else {
			rep.InitializationURL = baseURL
		}
	}
	startNumber := list.StartNumber
	if startNumber <= 0 {
		startNumber = 1
	}
	for index, entry := range list.SegmentURLs {
		segmentURL := baseURL
		if entry.Media != "" {
			segmentURL = resolveManifestURL(baseURL, entry.Media)
		}
		rep.Segments = append(rep.Segments, DASHSegment{
			URL:       segmentURL,
			ByteRange: entry.MediaRange,
			Number:    startNumber + int64(index),
			Duration:  list.Duration,
		})
	}
}

func substituteDASHTemplate(pattern, representationID string, bandwidth, number, timestamp int64) string {
	var builder strings.Builder
	builder.Grow(len(pattern) + 16)
	for index := 0; index < len(pattern); index++ {
		if pattern[index] != '$' {
			builder.WriteByte(pattern[index])
			continue
		}
		closeIndex := strings.IndexByte(pattern[index+1:], '$')
		if closeIndex < 0 {
			builder.WriteString(pattern[index:])
			break
		}
		token := pattern[index+1 : index+1+closeIndex]
		index += closeIndex + 1

		switch {
		case token == "":
			builder.WriteByte('$')
		case token == "RepresentationID":
			builder.WriteString(representationID)
		case strings.HasPrefix(token, "Bandwidth"):
			builder.WriteString(formatDASHNumeric(bandwidth, strings.TrimPrefix(token, "Bandwidth")))
		case strings.HasPrefix(token, "Number"):
			builder.WriteString(formatDASHNumeric(number, strings.TrimPrefix(token, "Number")))
		case strings.HasPrefix(token, "Time"):
			builder.WriteString(formatDASHNumeric(timestamp, strings.TrimPrefix(token, "Time")))
		default:
			builder.WriteByte('$')
			builder.WriteString(token)
			builder.WriteByte('$')
		}
	}
	return builder.String()
}

func formatDASHNumeric(value int64, specifier string) string {
	if specifier == "" {
		return strconv.FormatInt(value, 10)
	}
	if strings.HasPrefix(specifier, "%") && strings.HasSuffix(specifier, "d") {
		widthText := strings.TrimSuffix(strings.TrimPrefix(specifier, "%"), "d")
		widthText = strings.TrimPrefix(widthText, "0")
		if width, err := strconv.Atoi(widthText); err == nil && width > 0 && width <= 32 {
			return fmt.Sprintf("%0*d", width, value)
		}
	}
	return strconv.FormatInt(value, 10)
}

func parseISO8601Duration(raw string) time.Duration {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "P") {
		return 0
	}
	trimmed = trimmed[1:]
	var totalSeconds float64
	inTime := false
	start := 0
	for index := 0; index < len(trimmed); index++ {
		char := trimmed[index]
		if char == 'T' {
			inTime = true
			start = index + 1
			continue
		}
		if (char >= '0' && char <= '9') || char == '.' {
			continue
		}
		numberText := trimmed[start:index]
		start = index + 1
		if numberText == "" {
			continue
		}
		value, err := strconv.ParseFloat(numberText, 64)
		if err != nil {
			continue
		}
		switch char {
		case 'D':
			if !inTime {
				totalSeconds += value * 86400
			}
		case 'H':
			if inTime {
				totalSeconds += value * 3600
			}
		case 'M':
			if inTime {
				totalSeconds += value * 60
			}
		case 'S':
			if inTime {
				totalSeconds += value
			}
		}
	}
	if totalSeconds <= 0 {
		return 0
	}
	return time.Duration(totalSeconds * float64(time.Second))
}
