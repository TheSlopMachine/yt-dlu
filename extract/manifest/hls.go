// Package manifest provides pure-Go parsers for HLS (m3u8), DASH (mpd),
// and Smooth Streaming (ISM) manifests. It imports only the standard library and media.
package manifest

import (
	"bufio"
	"bytes"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/TheSlopMachine/yt-dlu/media"
)

// HLSPlaylistType classifies an HLS media playlist.
type HLSPlaylistType string

const (
	HLSTypeUnknown HLSPlaylistType = ""
	HLSTypeVOD     HLSPlaylistType = "VOD"
	HLSTypeEvent   HLSPlaylistType = "EVENT"
	HLSTypeLive    HLSPlaylistType = "LIVE"
)

// HLSKeyMethod identifies the encryption method declared in EXT-X-KEY.
type HLSKeyMethod string

const (
	HLSKeyNone      HLSKeyMethod = "NONE"
	HLSKeyAES128    HLSKeyMethod = "AES-128"
	HLSKeySampleAES HLSKeyMethod = "SAMPLE-AES"
	HLSKeyOther     HLSKeyMethod = "OTHER"
)

// HLSByteRange represents an EXT-X-BYTERANGE slice.
type HLSByteRange struct {
	Length    int64
	Offset    int64
	HasOffset bool
}

// HLSKey describes an active EXT-X-KEY encryption entry.
type HLSKey struct {
	Method    HLSKeyMethod
	RawMethod string
	URI       string
	IV        string
	KeyFormat string
	IsDRM     bool
}

// HLSMap describes an EXT-X-MAP initialization segment.
type HLSMap struct {
	URI       string
	ByteRange *HLSByteRange
}

// HLSSegment describes a single media segment in an HLS playlist.
type HLSSegment struct {
	URI             string
	Duration        float64
	Title           string
	Sequence        int64
	ByteRange       *HLSByteRange
	Discontinuity   bool
	Key             *HLSKey
	Map             *HLSMap
	ProgramDateTime *time.Time
}

// HLSVariant describes a stream variant from a master playlist (EXT-X-STREAM-INF).
type HLSVariant struct {
	URI              string
	Bandwidth        int64
	AverageBandwidth int64
	Width            int
	Height           int
	FrameRate        float64
	Codecs           string
	AudioGroup       string
	SubtitlesGroup   string
	VideoGroup       string
	Name             string
}

// HLSMediaRendition describes an EXT-X-MEDIA entry from a master playlist.
type HLSMediaRendition struct {
	Type       string
	GroupID    string
	Language   string
	Name       string
	Default    bool
	AutoSelect bool
	Forced     bool
	URI        string
}

// HLSPlaylist holds the parsed result of an HLS master or media playlist.
type HLSPlaylist struct {
	BaseURL          string
	IsMaster         bool
	Version          int
	PlaylistType     HLSPlaylistType
	TargetDuration   float64
	MediaSequence    int64
	DiscontinuitySeq int64
	EndList          bool
	IndependentSegs  bool
	HasDRM           bool
	Variants         []HLSVariant
	Renditions       []HLSMediaRendition
	Segments         []HLSSegment
}

// ParseHLS parses an M3U8 master or media playlist and resolves relative URIs against baseURL.
func ParseHLS(body []byte, baseURL string) (*HLSPlaylist, error) {
	trimmed := bytes.TrimPrefix(body, []byte{0xEF, 0xBB, 0xBF})
	scanner := bufio.NewScanner(bytes.NewReader(trimmed))
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	playlist := &HLSPlaylist{BaseURL: baseURL}
	seenHeader := false

	var pendingVariant *HLSVariant
	var pendingDuration float64
	var pendingTitle string
	hasPendingInf := false
	var pendingByteRange *HLSByteRange
	pendingDiscontinuity := false
	var pendingDateTime *time.Time
	var currentKey *HLSKey
	var currentMap *HLSMap
	var nextSequence int64
	var lastByteEnd int64
	var lastMapByteEnd int64

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		if !seenHeader {
			if !strings.HasPrefix(line, "#EXTM3U") {
				return nil, media.New(media.ErrProtocol, "manifest", baseURL, "invalid HLS playlist: missing #EXTM3U header")
			}
			seenHeader = true
			continue
		}

		if strings.HasPrefix(line, "#EXT-X-FAXS-CM:") {
			playlist.HasDRM = true
			continue
		}
		if strings.HasPrefix(line, "#") {
			tag, value := splitHLSTag(line)
			switch tag {
			case "#EXT-X-VERSION":
				if parsed, err := strconv.Atoi(value); err == nil {
					playlist.Version = parsed
				}
			case "#EXT-X-TARGETDURATION":
				if parsed, err := strconv.ParseFloat(value, 64); err == nil {
					playlist.TargetDuration = parsed
				}
			case "#EXT-X-MEDIA-SEQUENCE":
				if parsed, err := strconv.ParseInt(value, 10, 64); err == nil {
					playlist.MediaSequence = parsed
					nextSequence = parsed
				}
			case "#EXT-X-DISCONTINUITY-SEQUENCE":
				if parsed, err := strconv.ParseInt(value, 10, 64); err == nil {
					playlist.DiscontinuitySeq = parsed
				}
			case "#EXT-X-PLAYLIST-TYPE":
				switch strings.ToUpper(value) {
				case "VOD":
					playlist.PlaylistType = HLSTypeVOD
				case "EVENT":
					playlist.PlaylistType = HLSTypeEvent
				}
			case "#EXT-X-ENDLIST":
				playlist.EndList = true
			case "#EXT-X-INDEPENDENT-SEGMENTS":
				playlist.IndependentSegs = true
			case "#EXT-X-DISCONTINUITY":
				pendingDiscontinuity = true
			case "#EXT-X-PROGRAM-DATE-TIME":
				if parsedTime, err := time.Parse(time.RFC3339Nano, value); err == nil {
					utc := parsedTime.UTC()
					pendingDateTime = &utc
				}
			case "#EXT-X-KEY", "#EXT-X-SESSION-KEY":
				attributes := parseHLSAttributes(value)
				key := parseHLSKey(attributes, baseURL)
				if key.IsDRM {
					playlist.HasDRM = true
				}
				if tag == "#EXT-X-KEY" {
					if key.Method == HLSKeyNone {
						currentKey = nil
					} else {
						currentKey = key
					}
				}
			case "#EXT-X-MAP":
				attributes := parseHLSAttributes(value)
				mapEntry := &HLSMap{
					URI: resolveManifestURL(baseURL, attributes["URI"]),
				}
				if rawRange, ok := attributes["BYTERANGE"]; ok {
					parsedRange, err := parseHLSByteRange(rawRange, lastMapByteEnd)
					if err != nil {
						return nil, media.Wrap(media.ErrProtocol, "manifest", baseURL, "invalid EXT-X-MAP BYTERANGE", err)
					}
					mapEntry.ByteRange = parsedRange
					lastMapByteEnd = parsedRange.Offset + parsedRange.Length
				}
				currentMap = mapEntry
			case "#EXT-X-BYTERANGE":
				parsedRange, err := parseHLSByteRange(value, lastByteEnd)
				if err != nil {
					return nil, media.Wrap(media.ErrProtocol, "manifest", baseURL, "invalid EXT-X-BYTERANGE", err)
				}
				pendingByteRange = parsedRange
				lastByteEnd = parsedRange.Offset + parsedRange.Length
			case "#EXTINF":
				durationPart, titlePart, _ := strings.Cut(value, ",")
				duration, err := strconv.ParseFloat(strings.TrimSpace(durationPart), 64)
				if err != nil {
					return nil, media.Wrap(media.ErrProtocol, "manifest", baseURL, "invalid EXTINF duration", err)
				}
				pendingDuration = duration
				pendingTitle = strings.TrimSpace(titlePart)
				hasPendingInf = true
			case "#EXT-X-MEDIA":
				playlist.IsMaster = true
				attributes := parseHLSAttributes(value)
				playlist.Renditions = append(playlist.Renditions, HLSMediaRendition{
					Type:       attributes["TYPE"],
					GroupID:    attributes["GROUP-ID"],
					Language:   attributes["LANGUAGE"],
					Name:       attributes["NAME"],
					Default:    strings.EqualFold(attributes["DEFAULT"], "YES"),
					AutoSelect: strings.EqualFold(attributes["AUTOSELECT"], "YES"),
					Forced:     strings.EqualFold(attributes["FORCED"], "YES"),
					URI:        resolveManifestURL(baseURL, attributes["URI"]),
				})
			case "#EXT-X-STREAM-INF":
				playlist.IsMaster = true
				attributes := parseHLSAttributes(value)
				variant := &HLSVariant{
					Codecs:         attributes["CODECS"],
					AudioGroup:     attributes["AUDIO"],
					SubtitlesGroup: attributes["SUBTITLES"],
					VideoGroup:     attributes["VIDEO"],
					Name:           attributes["NAME"],
				}
				if parsed, err := strconv.ParseInt(attributes["BANDWIDTH"], 10, 64); err == nil {
					variant.Bandwidth = parsed
				}
				if parsed, err := strconv.ParseInt(attributes["AVERAGE-BANDWIDTH"], 10, 64); err == nil {
					variant.AverageBandwidth = parsed
				}
				if resolution := attributes["RESOLUTION"]; resolution != "" {
					widthText, heightText, found := strings.Cut(strings.ToLower(resolution), "x")
					if found {
						variant.Width, _ = strconv.Atoi(widthText)
						variant.Height, _ = strconv.Atoi(heightText)
					}
				}
				if fps := attributes["FRAME-RATE"]; fps != "" {
					variant.FrameRate, _ = strconv.ParseFloat(fps, 64)
				}
				pendingVariant = variant
			}
			continue
		}

		resolved := resolveManifestURL(baseURL, line)
		if pendingVariant != nil {
			pendingVariant.URI = resolved
			playlist.Variants = append(playlist.Variants, *pendingVariant)
			pendingVariant = nil
			continue
		}
		if hasPendingInf {
			segment := HLSSegment{
				URI:             resolved,
				Duration:        pendingDuration,
				Title:           pendingTitle,
				Sequence:        nextSequence,
				ByteRange:       pendingByteRange,
				Discontinuity:   pendingDiscontinuity,
				Key:             currentKey,
				Map:             currentMap,
				ProgramDateTime: pendingDateTime,
			}
			playlist.Segments = append(playlist.Segments, segment)
			nextSequence++
			hasPendingInf = false
			pendingDuration = 0
			pendingTitle = ""
			pendingByteRange = nil
			pendingDiscontinuity = false
			pendingDateTime = nil
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, media.Wrap(media.ErrProtocol, "manifest", baseURL, "failed reading HLS playlist", err)
	}
	if !seenHeader {
		return nil, media.New(media.ErrProtocol, "manifest", baseURL, "invalid HLS playlist: empty input")
	}

	if !playlist.IsMaster && playlist.PlaylistType == HLSTypeUnknown {
		if playlist.EndList {
			playlist.PlaylistType = HLSTypeVOD
		} else {
			playlist.PlaylistType = HLSTypeLive
		}
	}
	return playlist, nil
}

func splitHLSTag(line string) (string, string) {
	colon := strings.IndexByte(line, ':')
	if colon < 0 {
		return line, ""
	}
	return line[:colon], strings.TrimSpace(line[colon+1:])
}

func parseHLSAttributes(raw string) map[string]string {
	attributes := make(map[string]string)
	index := 0
	for index < len(raw) {
		for index < len(raw) && (raw[index] == ',' || raw[index] == ' ' || raw[index] == '\t') {
			index++
		}
		if index >= len(raw) {
			break
		}
		equal := strings.IndexByte(raw[index:], '=')
		if equal < 0 {
			break
		}
		key := strings.TrimSpace(raw[index : index+equal])
		index += equal + 1
		if index >= len(raw) {
			attributes[key] = ""
			break
		}
		var value string
		if raw[index] == '"' {
			index++
			start := index
			for index < len(raw) && raw[index] != '"' {
				index++
			}
			value = raw[start:index]
			if index < len(raw) {
				index++
			}
		} else {
			start := index
			for index < len(raw) && raw[index] != ',' {
				index++
			}
			value = strings.TrimSpace(raw[start:index])
		}
		attributes[key] = value
	}
	return attributes
}

func parseHLSKey(attributes map[string]string, baseURL string) *HLSKey {
	rawMethod := strings.ToUpper(attributes["METHOD"])
	key := &HLSKey{
		RawMethod: rawMethod,
		URI:       resolveManifestURL(baseURL, attributes["URI"]),
		IV:        attributes["IV"],
		KeyFormat: attributes["KEYFORMAT"],
	}
	switch rawMethod {
	case "", "NONE":
		key.Method = HLSKeyNone
	case "AES-128":
		key.Method = HLSKeyAES128
	case "SAMPLE-AES", "SAMPLE-AES-CTR", "SAMPLE-AES-CENC":
		key.Method = HLSKeySampleAES
		key.IsDRM = true
	default:
		key.Method = HLSKeyOther
		key.IsDRM = true
	}

	lowerURI := strings.ToLower(attributes["URI"])
	lowerFormat := strings.ToLower(attributes["KEYFORMAT"])
	if strings.HasPrefix(lowerURI, "skd://") ||
		strings.Contains(lowerFormat, "streamingkeydelivery") ||
		strings.Contains(lowerFormat, "playready") ||
		strings.Contains(lowerFormat, "widevine") ||
		strings.Contains(lowerFormat, "edef8ba9-79d6-4ace-a3c8-27dcd51d21ed") ||
		strings.Contains(lowerFormat, "9a04f079-9840-4286-ab92-e65be0885f95") {
		key.IsDRM = true
	}
	return key
}

func parseHLSByteRange(raw string, defaultOffset int64) (*HLSByteRange, error) {
	lengthText, offsetText, hasOffset := strings.Cut(strings.TrimSpace(raw), "@")
	length, err := strconv.ParseInt(lengthText, 10, 64)
	if err != nil || length < 0 {
		return nil, media.New(media.ErrProtocol, "manifest", "", "invalid byte-range length")
	}
	offset := defaultOffset
	if hasOffset {
		offset, err = strconv.ParseInt(offsetText, 10, 64)
		if err != nil || offset < 0 {
			return nil, media.New(media.ErrProtocol, "manifest", "", "invalid byte-range offset")
		}
	}
	return &HLSByteRange{
		Length:    length,
		Offset:    offset,
		HasOffset: hasOffset,
	}, nil
}

func resolveManifestURL(baseURL, reference string) string {
	if reference == "" || baseURL == "" {
		return reference
	}
	if strings.HasPrefix(strings.ToLower(reference), "skd://") {
		return reference
	}
	base, err := url.Parse(baseURL)
	if err != nil {
		return reference
	}
	ref, err := url.Parse(reference)
	if err != nil {
		return reference
	}
	return base.ResolveReference(ref).String()
}
