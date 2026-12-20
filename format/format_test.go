package format_test

import (
	"errors"
	"testing"

	"github.com/TheSlopMachine/yt-dlu/format"
	"github.com/TheSlopMachine/yt-dlu/media"
)

func sampleMedia() *media.Media {
	return &media.Media{
		ID:        "vid1",
		Extractor: "example",
		WebURL:    "https://example.com/vid1",
		Formats: []media.Format{
			{
				ID:         "18",
				Container:  media.ContainerMP4,
				Protocol:   media.ProtocolHTTPS,
				VideoCodec: media.Codec{Family: media.CodecH264, Profile: "avc1.42001E"},
				AudioCodec: media.Codec{Family: media.CodecAAC, Profile: "mp4a.40.2"},
				Height:     360,
				FrameRate:  30,
				Bitrate:    500_000,
			},
			{
				ID:           "137",
				Container:    media.ContainerMP4,
				Protocol:     media.ProtocolHTTPS,
				VideoCodec:   media.Codec{Family: media.CodecH264, Profile: "avc1.640028"},
				Height:       1080,
				FrameRate:    30,
				VideoBitrate: 4_000_000,
			},
			{
				ID:           "248",
				Container:    media.ContainerWebM,
				Protocol:     media.ProtocolHTTPS,
				VideoCodec:   media.Codec{Family: media.CodecVP9, Profile: "vp9"},
				Height:       1080,
				FrameRate:    30,
				VideoBitrate: 4_000_000,
			},
			{
				ID:           "251",
				Container:    media.ContainerWebM,
				Protocol:     media.ProtocolHTTPS,
				AudioCodec:   media.Codec{Family: media.CodecOpus, Profile: "opus"},
				AudioBitrate: 160_000,
				Language:     "en",
			},
			{
				ID:           "140",
				Container:    media.ContainerM4A,
				Protocol:     media.ProtocolHTTPS,
				AudioCodec:   media.Codec{Family: media.CodecAAC, Profile: "mp4a.40.2"},
				AudioBitrate: 128_000,
				Language:     "en",
			},
		},
	}
}

func TestSelectMergeFallbackAndFilters(t *testing.T) {
	item := sampleMedia()

	plan, err := format.Select(item, "bestvideo[height<=1080]+bestaudio/best")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(plan.Tracks) != 2 {
		t.Fatalf("expected 2 merged tracks, got %d", len(plan.Tracks))
	}
	// VP9 ranks ahead of H264 at identical height, fps, and bitrate.
	if plan.Tracks[0].Format.ID != "248" || plan.Tracks[1].Format.ID != "251" {
		t.Fatalf("expected 248+251, got %s+%s", plan.Tracks[0].Format.ID, plan.Tracks[1].Format.ID)
	}
	if plan.TargetContainer != media.ContainerWebM {
		t.Fatalf("expected webm target container, got %q", plan.TargetContainer)
	}

	audioPlan, err := format.Select(item, "bestaudio[acodec=aac]/bestaudio")
	if err != nil {
		t.Fatalf("unexpected audio error: %v", err)
	}
	if audioPlan.Tracks[0].Format.ID != "140" || audioPlan.MuxStrategy != media.MuxNone {
		t.Fatalf("expected single track 140 with MuxNone, got %+v", audioPlan)
	}

	fallbackPlan, err := format.Select(item, "bestvideo[height>=2160]+bestaudio/best[container=mp4]")
	if err != nil {
		t.Fatalf("unexpected fallback error: %v", err)
	}
	if fallbackPlan.Tracks[0].Format.ID != "18" {
		t.Fatalf("expected fallback to format 18, got %s", fallbackPlan.Tracks[0].Format.ID)
	}

	pipePlan, err := format.SelectWithOptions(item, "bestvideo[container=mp4]+bestaudio[container=m4a]", format.Options{Streamable: true})
	if err != nil {
		t.Fatalf("unexpected pipe plan error: %v", err)
	}
	if pipePlan.TargetContainer != media.ContainerMKV || !pipePlan.Streamable || pipePlan.MuxStrategy != media.MuxFFmpegPipe {
		t.Fatalf("expected streamable mkv ffmpeg_pipe plan, got %+v", pipePlan)
	}
}

func TestSelectErrorsAndDRMFailClosed(t *testing.T) {
	item := sampleMedia()

	invalidSelectors := []string{
		"",
		"best[unknown=1]",
		"best[height=abc]",
		"best[height*=10]",
		"best[has_video>true]",
		"(best",
		"best[container=mp4",
	}
	for _, expression := range invalidSelectors {
		if _, err := format.Select(item, expression); !errors.Is(err, media.ErrInvalidInput) {
			t.Errorf("Select(%q): expected ErrInvalidInput, got %v", expression, err)
		}
	}

	if _, err := format.Select(item, "bestvideo[height>=4320]"); !errors.Is(err, media.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for unmatched height, got %v", err)
	}

	drmOnly := &media.Media{
		ID:        "drm1",
		Extractor: "example",
		Formats: []media.Format{
			{ID: "protected", DRMProtected: true, Height: 1080},
		},
	}
	if _, err := format.Select(drmOnly, "best"); !errors.Is(err, media.ErrDRMProtected) {
		t.Fatalf("expected ErrDRMProtected on DRM-only media, got %v", err)
	}
}

func TestMergeCollapsesDuplicateCombinedFormat(t *testing.T) {
	combinedOnly := &media.Media{
		ID:        "single1",
		Extractor: "example",
		Formats: []media.Format{
			{
				ID:         "18",
				Container:  media.ContainerMP4,
				Protocol:   media.ProtocolHTTPS,
				VideoCodec: media.Codec{Family: media.CodecH264},
				AudioCodec: media.Codec{Family: media.CodecAAC},
				Height:     720,
			},
		},
	}
	plan, err := format.Select(combinedOnly, "bestvideo+bestaudio/best")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(plan.Tracks) != 1 {
		t.Fatalf("expected duplicate combined format collapsed to 1 track, got %d (%+v)", len(plan.Tracks), plan.Tracks)
	}
	if plan.Tracks[0].Format.ID != "18" || plan.Tracks[0].Role != media.TrackCombined {
		t.Fatalf("expected single combined track 18, got %+v", plan.Tracks[0])
	}
	if plan.MuxStrategy != media.MuxNone || plan.RequiresExternalTool {
		t.Fatalf("expected MuxNone without external tool, got %+v", plan)
	}
}
