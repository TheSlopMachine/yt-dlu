package format

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/TheSlopMachine/yt-dlu/media"
)

// Options customizes format selection and plan creation.
type Options struct {
	TargetContainer media.Container
	Streamable      bool
	CodecOrder      []media.CodecFamily
}

var defaultCodecOrder = []media.CodecFamily{
	media.CodecAV1,
	media.CodecVP9,
	media.CodecH265,
	media.CodecH264,
	media.CodecOpus,
	media.CodecFLAC,
	media.CodecAAC,
	media.CodecVorbis,
	media.CodecMP3,
}

// Select parses expression and evaluates it against item.
func Select(item *media.Media, expression string) (media.StreamPlan, error) {
	return SelectWithOptions(item, expression, Options{})
}

// SelectWithOptions parses expression and evaluates it against item with options.
func SelectWithOptions(item *media.Media, expression string, options Options) (media.StreamPlan, error) {
	selector, err := Parse(expression)
	if err != nil {
		return media.StreamPlan{}, err
	}
	return Evaluate(item, selector, options)
}

// Evaluate applies a compiled Selector to item and builds a media.StreamPlan.
func Evaluate(item *media.Media, selector *Selector, options Options) (media.StreamPlan, error) {
	if item == nil {
		return media.StreamPlan{}, &media.Error{
			Kind:    media.ErrInvalidInput,
			Message: "cannot select formats from nil media",
		}
	}
	if selector == nil || selector.Root == nil {
		return media.StreamPlan{}, &media.Error{
			Kind:    media.ErrInvalidInput,
			Message: "format selector is nil",
		}
	}
	if len(item.Formats) == 0 {
		return media.StreamPlan{}, &media.Error{
			Kind:      media.ErrNotFound,
			Extractor: item.Extractor,
			URL:       item.WebURL,
			Message:   "media exposes no downloadable formats",
		}
	}

	usable := make([]media.Format, 0, len(item.Formats))
	drmCount := 0
	for _, candidate := range item.Formats {
		if candidate.DRMProtected {
			drmCount++
			continue
		}
		usable = append(usable, candidate)
	}
	if len(usable) == 0 && drmCount > 0 {
		return media.StreamPlan{}, &media.Error{
			Kind:      media.ErrDRMProtected,
			Extractor: item.Extractor,
			URL:       item.WebURL,
			Message:   "all available formats are DRM protected",
			Hint:      "yt-dlu does not bypass DRM protection",
		}
	}

	tracks, matched := evaluateNode(selector.Root, usable, options)
	if !matched || len(tracks) == 0 {
		return media.StreamPlan{}, &media.Error{
			Kind:      media.ErrNotFound,
			Extractor: item.Extractor,
			URL:       item.WebURL,
			Message:   fmt.Sprintf("no formats matched selector %q", selector.Raw),
			Hint:      summarizeAvailableFormats(usable),
		}
	}

	return buildPlan(item.ID, tracks, options), nil
}

func evaluateNode(node Node, candidates []media.Format, options Options) ([]media.Track, bool) {
	switch typed := node.(type) {
	case *FallbackNode:
		for _, branch := range typed.Branches {
			if tracks, ok := evaluateNode(branch, candidates, options); ok {
				return tracks, true
			}
		}
		return nil, false

	case *MergeNode:
		merged := make([]media.Track, 0, len(typed.Terms))
		seenIDs := make(map[string]struct{}, len(typed.Terms))
		for _, term := range typed.Terms {
			tracks, ok := evaluateNode(term, candidates, options)
			if !ok {
				return nil, false
			}
			for _, track := range tracks {
				if track.Format.ID != "" {
					if _, duplicate := seenIDs[track.Format.ID]; duplicate {
						continue
					}
					seenIDs[track.Format.ID] = struct{}{}
				}
				merged = append(merged, track)
			}
		}
		if len(merged) == 1 && merged[0].Format.IsCombined() {
			merged[0].Role = media.TrackCombined
		}
		return merged, true

	case *FilterNode:
		filtered := filterFormats(candidates, typed.Predicates)
		if len(filtered) == 0 {
			return nil, false
		}
		return evaluateNode(typed.Inner, filtered, options)

	case *IDNode:
		for _, candidate := range candidates {
			if candidate.ID == typed.ID {
				return []media.Track{trackForFormat(candidate)}, true
			}
		}
		return nil, false

	case *PresetNode:
		selected, ok := selectPreset(typed.Preset, candidates, options)
		if !ok {
			return nil, false
		}
		return []media.Track{trackForPreset(typed.Preset, selected)}, true

	default:
		return nil, false
	}
}

func selectPreset(preset Preset, candidates []media.Format, options Options) (media.Format, bool) {
	var matching []media.Format
	preferWorst := false

	switch preset {
	case PresetBest, PresetWorst:
		preferWorst = preset == PresetWorst
		for _, candidate := range candidates {
			if candidate.IsCombined() {
				matching = append(matching, candidate)
			}
		}
		if len(matching) == 0 {
			matching = append(matching, candidates...)
		}
	case PresetBestVideo, PresetWorstVideo:
		preferWorst = preset == PresetWorstVideo
		for _, candidate := range candidates {
			if candidate.IsVideoOnly() {
				matching = append(matching, candidate)
			}
		}
		if len(matching) == 0 {
			for _, candidate := range candidates {
				if candidate.HasVideo() {
					matching = append(matching, candidate)
				}
			}
		}
	case PresetBestAudio, PresetWorstAudio:
		preferWorst = preset == PresetWorstAudio
		for _, candidate := range candidates {
			if candidate.IsAudioOnly() {
				matching = append(matching, candidate)
			}
		}
		if len(matching) == 0 {
			for _, candidate := range candidates {
				if candidate.HasAudio() {
					matching = append(matching, candidate)
				}
			}
		}
	}

	if len(matching) == 0 {
		return media.Format{}, false
	}

	codecOrder := options.CodecOrder
	if len(codecOrder) == 0 {
		codecOrder = defaultCodecOrder
	}

	slices.SortFunc(matching, func(left, right media.Format) int {
		comparison := compareFormats(left, right, preset, codecOrder)
		if preferWorst {
			return -comparison
		}
		return comparison
	})
	return matching[0].Clone(), true
}

// compareFormats returns negative when left ranks ahead of right (better quality).
func compareFormats(left, right media.Format, preset Preset, codecOrder []media.CodecFamily) int {
	if left.Preference != right.Preference {
		return cmp.Compare(right.Preference, left.Preference)
	}
	if preset == PresetBestAudio || preset == PresetWorstAudio {
		if left.AudioBitrate != right.AudioBitrate {
			return cmp.Compare(right.AudioBitrate, left.AudioBitrate)
		}
		if left.Bitrate != right.Bitrate {
			return cmp.Compare(right.Bitrate, left.Bitrate)
		}
		leftRank := codecRank(left.AudioCodec.Family, codecOrder)
		rightRank := codecRank(right.AudioCodec.Family, codecOrder)
		if leftRank != rightRank {
			return cmp.Compare(leftRank, rightRank)
		}
		return cmp.Compare(left.ID, right.ID)
	}

	if left.Height != right.Height {
		return cmp.Compare(right.Height, left.Height)
	}
	if left.FrameRate != right.FrameRate {
		return cmp.Compare(right.FrameRate, left.FrameRate)
	}
	leftBitrate := left.VideoBitrate
	if leftBitrate == 0 {
		leftBitrate = left.Bitrate
	}
	rightBitrate := right.VideoBitrate
	if rightBitrate == 0 {
		rightBitrate = right.Bitrate
	}
	if leftBitrate != rightBitrate {
		return cmp.Compare(rightBitrate, leftBitrate)
	}
	leftRank := codecRank(left.VideoCodec.Family, codecOrder)
	rightRank := codecRank(right.VideoCodec.Family, codecOrder)
	if leftRank != rightRank {
		return cmp.Compare(leftRank, rightRank)
	}
	return cmp.Compare(left.ID, right.ID)
}

func codecRank(family media.CodecFamily, order []media.CodecFamily) int {
	for index, candidate := range order {
		if candidate == family {
			return index
		}
	}
	return len(order)
}

func filterFormats(candidates []media.Format, predicates []Predicate) []media.Format {
	var matching []media.Format
	for _, candidate := range candidates {
		allMatch := true
		for _, predicate := range predicates {
			if !matchesPredicate(candidate, predicate) {
				allMatch = false
				break
			}
		}
		if allMatch {
			matching = append(matching, candidate)
		}
	}
	return matching
}

func matchesPredicate(candidate media.Format, predicate Predicate) bool {
	if _, isNumeric := numericFields[predicate.Field]; isNumeric {
		actual := numericFieldValue(candidate, predicate.Field)
		expected, err := parseNumber(predicate.Value)
		if err != nil {
			return false
		}
		switch predicate.Operator {
		case OperatorEqual:
			return actual == expected
		case OperatorNotEqual:
			return actual != expected
		case OperatorLess:
			return actual < expected
		case OperatorLessEqual:
			return actual <= expected
		case OperatorGreater:
			return actual > expected
		case OperatorGreaterEqual:
			return actual >= expected
		default:
			return false
		}
	}
	if _, isBoolean := booleanFields[predicate.Field]; isBoolean {
		actual := booleanFieldValue(candidate, predicate.Field)
		expected := strings.ToLower(predicate.Value) == "true" || predicate.Value == "1"
		switch predicate.Operator {
		case OperatorEqual:
			return actual == expected
		case OperatorNotEqual:
			return actual != expected
		default:
			return false
		}
	}

	actual := strings.ToLower(stringFieldValue(candidate, predicate.Field))
	expected := strings.ToLower(predicate.Value)
	if predicate.Field == "container" {
		actual = string(media.NormalizeContainer(actual))
		expected = string(media.NormalizeContainer(expected))
	} else if predicate.Field == "protocol" {
		actual = string(media.NormalizeProtocol(actual))
		expected = string(media.NormalizeProtocol(expected))
	}
	switch predicate.Operator {
	case OperatorEqual:
		return actual == expected
	case OperatorNotEqual:
		return actual != expected
	case OperatorStartsWith:
		return strings.HasPrefix(actual, expected)
	case OperatorEndsWith:
		return strings.HasSuffix(actual, expected)
	case OperatorContains:
		return strings.Contains(actual, expected)
	case OperatorLess:
		return actual < expected
	case OperatorLessEqual:
		return actual <= expected
	case OperatorGreater:
		return actual > expected
	case OperatorGreaterEqual:
		return actual >= expected
	default:
		return false
	}
}

func numericFieldValue(candidate media.Format, field string) float64 {
	switch field {
	case "width":
		return float64(candidate.Width)
	case "height":
		return float64(candidate.Height)
	case "fps":
		return candidate.FrameRate
	case "bitrate":
		return float64(candidate.Bitrate)
	case "vbitrate":
		return float64(candidate.VideoBitrate)
	case "abitrate":
		return float64(candidate.AudioBitrate)
	case "size":
		return float64(candidate.SizeBytes)
	default:
		return 0
	}
}

func booleanFieldValue(candidate media.Format, field string) bool {
	switch field {
	case "has_video":
		return candidate.HasVideo()
	case "has_audio":
		return candidate.HasAudio()
	case "drm":
		return candidate.DRMProtected
	default:
		return false
	}
}

func stringFieldValue(candidate media.Format, field string) string {
	switch field {
	case "id":
		return candidate.ID
	case "container":
		return string(candidate.Container)
	case "protocol":
		return string(candidate.Protocol)
	case "vcodec":
		if candidate.VideoCodec.Family != media.CodecUnknown {
			return string(candidate.VideoCodec.Family)
		}
		return candidate.VideoCodec.Profile
	case "acodec":
		if candidate.AudioCodec.Family != media.CodecUnknown {
			return string(candidate.AudioCodec.Family)
		}
		return candidate.AudioCodec.Profile
	case "lang":
		return candidate.Language
	case "dynamic_range":
		return candidate.DynamicRange
	default:
		return ""
	}
}

func trackForFormat(candidate media.Format) media.Track {
	role := media.TrackCombined
	if candidate.IsVideoOnly() {
		role = media.TrackVideo
	} else if candidate.IsAudioOnly() {
		role = media.TrackAudio
	}
	return media.Track{
		Role:     role,
		Format:   candidate.Clone(),
		Language: candidate.Language,
		Default:  true,
	}
}

func trackForPreset(preset Preset, candidate media.Format) media.Track {
	role := media.TrackCombined
	switch preset {
	case PresetBestVideo, PresetWorstVideo:
		role = media.TrackVideo
	case PresetBestAudio, PresetWorstAudio:
		role = media.TrackAudio
	default:
		if candidate.IsAudioOnly() {
			role = media.TrackAudio
		} else if candidate.IsVideoOnly() {
			role = media.TrackVideo
		}
	}
	return media.Track{
		Role:     role,
		Format:   candidate.Clone(),
		Language: candidate.Language,
		Default:  true,
	}
}

func buildPlan(mediaID string, tracks []media.Track, options Options) media.StreamPlan {
	if len(tracks) == 1 {
		container := options.TargetContainer
		if container == media.ContainerUnknown {
			container = tracks[0].Format.Container
		}
		return media.StreamPlan{
			MediaID:              mediaID,
			Tracks:               tracks,
			TargetContainer:      container,
			MuxStrategy:          media.MuxNone,
			Streamable:           true,
			RequiresExternalTool: false,
		}
	}

	target := options.TargetContainer
	if target == media.ContainerUnknown {
		target = chooseMergedContainer(tracks, options.Streamable)
	}
	strategy := media.MuxFFmpegFile
	streamable := false
	if options.Streamable {
		strategy = media.MuxFFmpegPipe
		streamable = target == media.ContainerMKV || target == media.ContainerMPEGTS || target == media.ContainerWebM
	}
	return media.StreamPlan{
		MediaID:              mediaID,
		Tracks:               tracks,
		TargetContainer:      target,
		MuxStrategy:          strategy,
		Streamable:           streamable,
		RequiresExternalTool: true,
	}
}

func chooseMergedContainer(tracks []media.Track, streamable bool) media.Container {
	if streamable {
		return media.ContainerMKV
	}
	allWebMCompatible := true
	allMP4Compatible := true
	for _, track := range tracks {
		video := track.Format.VideoCodec.Family
		audio := track.Format.AudioCodec.Family
		if video != media.CodecUnknown && video != media.CodecVP9 && video != media.CodecAV1 {
			allWebMCompatible = false
		}
		if audio != media.CodecUnknown && audio != media.CodecOpus && audio != media.CodecVorbis {
			allWebMCompatible = false
		}
		if video != media.CodecUnknown && video != media.CodecH264 && video != media.CodecH265 && video != media.CodecAV1 {
			allMP4Compatible = false
		}
		if audio != media.CodecUnknown && audio != media.CodecAAC && audio != media.CodecMP3 && audio != media.CodecOpus {
			allMP4Compatible = false
		}
	}
	if allMP4Compatible {
		return media.ContainerMP4
	}
	if allWebMCompatible {
		return media.ContainerWebM
	}
	return media.ContainerMKV
}

func parseNumber(value string) (float64, error) {
	return strconv.ParseFloat(strings.TrimSpace(value), 64)
}

func summarizeAvailableFormats(formats []media.Format) string {
	heights := make([]int, 0)
	containers := make([]string, 0)
	seenHeights := make(map[int]struct{})
	seenContainers := make(map[string]struct{})
	for _, candidate := range formats {
		if candidate.Height > 0 {
			if _, seen := seenHeights[candidate.Height]; !seen {
				seenHeights[candidate.Height] = struct{}{}
				heights = append(heights, candidate.Height)
			}
		}
		container := string(candidate.Container)
		if container != "" {
			if _, seen := seenContainers[container]; !seen {
				seenContainers[container] = struct{}{}
				containers = append(containers, container)
			}
		}
	}
	slices.Sort(heights)
	slices.Sort(containers)
	var parts []string
	if len(heights) > 0 {
		heightStrings := make([]string, len(heights))
		for index, height := range heights {
			heightStrings[index] = fmt.Sprintf("%dp", height)
		}
		parts = append(parts, "heights: "+strings.Join(heightStrings, ", "))
	}
	if len(containers) > 0 {
		parts = append(parts, "containers: "+strings.Join(containers, ", "))
	}
	if len(parts) == 0 {
		return "run yt-dlu formats <url> to inspect available streams"
	}
	return "available " + strings.Join(parts, "; ")
}
