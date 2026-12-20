package cli

import (
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/TheSlopMachine/yt-dlu/media"
)

// parseHeaders parses repeatable "Name: Value" CLI flags into media.Header slices.
// Fails closed on missing colon, empty header name, or control characters.
func parseHeaders(rawHeaders []string) ([]media.Header, error) {
	if len(rawHeaders) == 0 {
		return nil, nil
	}
	parsed := make([]media.Header, 0, len(rawHeaders))
	for _, entry := range rawHeaders {
		if strings.ContainsAny(entry, "\r\n\x00") {
			return nil, media.New(media.ErrInvalidInput, "cli", "", "header must not contain line breaks or null bytes")
		}
		name, value, found := strings.Cut(entry, ":")
		name = strings.TrimSpace(name)
		value = strings.TrimSpace(value)
		if !found || name == "" {
			err := media.New(media.ErrInvalidInput, "cli", "", fmt.Sprintf("invalid header %q", entry))
			err.Hint = "Use 'Name: Value' syntax"
			return nil, err
		}
		parsed = append(parsed, media.Header{Name: name, Value: value})
	}
	return parsed, nil
}

// parseRateLimit parses human byte rates (for example 5M, 500K, 2MiB, 1048576).
// Returns bytes per second and rejects zero, negative, or malformed inputs.
func parseRateLimit(raw string) (int64, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, nil
	}
	upper := strings.ToUpper(trimmed)
	multiplier := int64(1)
	suffixes := []struct {
		suffix string
		scale  int64
	}{
		{"GIB", 1 << 30},
		{"MIB", 1 << 20},
		{"KIB", 1 << 10},
		{"GB", 1_000_000_000},
		{"MB", 1_000_000},
		{"KB", 1_000},
		{"G", 1 << 30},
		{"M", 1 << 20},
		{"K", 1 << 10},
		{"B", 1},
	}
	numberPart := upper
	for _, candidate := range suffixes {
		if strings.HasSuffix(upper, candidate.suffix) {
			numberPart = strings.TrimSpace(strings.TrimSuffix(upper, candidate.suffix))
			multiplier = candidate.scale
			break
		}
	}
	if numberPart == "" {
		return 0, invalidRateLimitError(raw)
	}
	value, err := strconv.ParseFloat(numberPart, 64)
	if err != nil || value <= 0 {
		return 0, invalidRateLimitError(raw)
	}
	bytesPerSecond := int64(value * float64(multiplier))
	if bytesPerSecond <= 0 {
		return 0, invalidRateLimitError(raw)
	}
	return bytesPerSecond, nil
}

func invalidRateLimitError(raw string) error {
	err := media.New(media.ErrInvalidInput, "cli", "", fmt.Sprintf("invalid rate limit %q", raw))
	err.Hint = "Use a positive value like 5M, 500K, 2MiB, or bytes per second"
	return err
}

var allowedAudioFormats = map[string]bool{
	"mp3":  true,
	"m4a":  true,
	"opus": true,
	"flac": true,
	"wav":  true,
	"ogg":  true,
}

func parseAllowedAudioFormat(raw string) (string, error) {
	normalized := strings.ToLower(strings.TrimSpace(raw))
	if allowedAudioFormats[normalized] {
		return normalized, nil
	}
	err := media.New(media.ErrInvalidInput, "cli", "", fmt.Sprintf("unsupported audio format %q", raw))
	err.Hint = "Use one of: mp3, m4a, opus, flac, wav, ogg"
	return "", err
}

type itemRange struct {
	start int
	end   int // 0 means open-ended to the end of the collection
}

type itemSelection struct {
	ranges []itemRange
}

func (selection itemSelection) matches(index int) bool {
	if len(selection.ranges) == 0 {
		return true
	}
	for _, span := range selection.ranges {
		if index >= span.start && (span.end == 0 || index <= span.end) {
			return true
		}
	}
	return false
}

// parseItemSelection parses 1-based playlist specs such as "1-5,8,12-".
func parseItemSelection(spec string) (itemSelection, error) {
	trimmed := strings.TrimSpace(spec)
	if trimmed == "" {
		return itemSelection{}, nil
	}
	var ranges []itemRange
	for _, token := range strings.Split(trimmed, ",") {
		part := strings.TrimSpace(token)
		if part == "" {
			continue
		}
		if startText, endText, isRange := strings.Cut(part, "-"); isRange {
			start := 1
			end := 0
			if strings.TrimSpace(startText) != "" {
				parsed, err := strconv.Atoi(strings.TrimSpace(startText))
				if err != nil || parsed < 1 {
					return itemSelection{}, invalidItemsError(spec)
				}
				start = parsed
			}
			if strings.TrimSpace(endText) != "" {
				parsed, err := strconv.Atoi(strings.TrimSpace(endText))
				if err != nil || parsed < start {
					return itemSelection{}, invalidItemsError(spec)
				}
				end = parsed
			}
			ranges = append(ranges, itemRange{start: start, end: end})
			continue
		}
		index, err := strconv.Atoi(part)
		if err != nil || index < 1 {
			return itemSelection{}, invalidItemsError(spec)
		}
		ranges = append(ranges, itemRange{start: index, end: index})
	}
	if len(ranges) == 0 {
		return itemSelection{}, invalidItemsError(spec)
	}
	return itemSelection{ranges: ranges}, nil
}

func invalidItemsError(spec string) error {
	err := media.New(media.ErrInvalidInput, "cli", "", fmt.Sprintf("invalid --items selector %q", spec))
	err.Hint = "Use 1-based indices and ranges like 1-5,8,12-"
	return err
}

// selectCollectionItems applies reverse, --items, and --limit consistently.
func selectCollectionItems(items []*media.Media, selection itemSelection, limit int, reverse bool) []*media.Media {
	working := slices.Clone(items)
	if reverse {
		slices.Reverse(working)
	}
	selected := make([]*media.Media, 0, len(working))
	for position, item := range working {
		if !selection.matches(position + 1) {
			continue
		}
		selected = append(selected, item)
		if limit > 0 && len(selected) >= limit {
			break
		}
	}
	return selected
}

// looksLikeCollectionURL performs a lightweight check for obvious playlist or
// set URLs when neither --yes-playlist nor --no-playlist is passed.
func looksLikeCollectionURL(rawURL string) bool {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	path := strings.ToLower(parsed.Path)
	if strings.Contains(path, "/playlist") || strings.Contains(path, "/sets/") {
		return true
	}
	query := parsed.Query()
	return query.Get("list") != "" && !strings.Contains(path, "/watch")
}
