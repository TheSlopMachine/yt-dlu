package manifest

import (
	"errors"
	"testing"
	"time"

	"github.com/TheSlopMachine/yt-dlu/media"
)

func TestParseHLSMasterPlaylist(test *testing.T) {
	raw := `#EXTM3U
#EXT-X-VERSION:6
#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="audio",LANGUAGE="en",NAME="English",DEFAULT=YES,AUTOSELECT=YES,URI="audio/en.m3u8"
#EXT-X-STREAM-INF:BANDWIDTH=2500000,AVERAGE-BANDWIDTH=2000000,RESOLUTION=1280x720,FRAME-RATE=30.000,CODECS="avc1.64001f,mp4a.40.2",AUDIO="audio"
video/720p.m3u8
#EXT-X-STREAM-INF:BANDWIDTH=5000000,RESOLUTION=1920x1080,FRAME-RATE=60,CODECS="avc1.640028,mp4a.40.2"
https://cdn.example.com/1080p.m3u8
`
	playlist, err := ParseHLS([]byte(raw), "https://origin.example.com/live/master.m3u8")
	if err != nil {
		test.Fatalf("ParseHLS master failed: %v", err)
	}
	if !playlist.IsMaster || playlist.HasDRM || playlist.Version != 6 {
		test.Fatalf("unexpected playlist flags: master=%v drm=%v version=%d", playlist.IsMaster, playlist.HasDRM, playlist.Version)
	}
	if len(playlist.Renditions) != 1 || playlist.Renditions[0].URI != "https://origin.example.com/live/audio/en.m3u8" || !playlist.Renditions[0].Default {
		test.Fatalf("unexpected renditions: %+v", playlist.Renditions)
	}
	if len(playlist.Variants) != 2 {
		test.Fatalf("expected 2 variants, got %d", len(playlist.Variants))
	}
	if playlist.Variants[0].URI != "https://origin.example.com/live/video/720p.m3u8" || playlist.Variants[0].Height != 720 || playlist.Variants[0].FrameRate != 30 {
		test.Fatalf("unexpected first variant: %+v", playlist.Variants[0])
	}
	if playlist.Variants[1].URI != "https://cdn.example.com/1080p.m3u8" || playlist.Variants[1].Width != 1920 {
		test.Fatalf("unexpected second variant: %+v", playlist.Variants[1])
	}
}

func TestParseHLSMediaByteRangeMapKeyAndDiscontinuity(test *testing.T) {
	raw := `#EXTM3U
#EXT-X-VERSION:7
#EXT-X-TARGETDURATION:6
#EXT-X-MEDIA-SEQUENCE:10
#EXT-X-PLAYLIST-TYPE:VOD
#EXT-X-MAP:URI="init.mp4",BYTERANGE="500@0"
#EXT-X-KEY:METHOD=AES-128,URI="keys/1.key",IV=0x00000000000000000000000000000001
#EXTINF:6.0,first
#EXT-X-BYTERANGE:1000@500
media.mp4
#EXT-X-DISCONTINUITY
#EXT-X-KEY:METHOD=NONE
#EXTINF:4.5,second
#EXT-X-BYTERANGE:800
media.mp4
#EXT-X-ENDLIST
`
	playlist, err := ParseHLS([]byte(raw), "https://cdn.example.com/vod/index.m3u8")
	if err != nil {
		test.Fatalf("ParseHLS media failed: %v", err)
	}
	if playlist.PlaylistType != HLSTypeVOD || !playlist.EndList || playlist.MediaSequence != 10 || playlist.HasDRM {
		test.Fatalf("unexpected media metadata: %+v", playlist)
	}
	if len(playlist.Segments) != 2 {
		test.Fatalf("expected 2 segments, got %d", len(playlist.Segments))
	}

	first := playlist.Segments[0]
	if first.Sequence != 10 || first.Duration != 6.0 || first.Title != "first" {
		test.Fatalf("unexpected first segment: %+v", first)
	}
	if first.Map == nil || first.Map.URI != "https://cdn.example.com/vod/init.mp4" || first.Map.ByteRange.Length != 500 {
		test.Fatalf("unexpected init map: %+v", first.Map)
	}
	if first.Key == nil || first.Key.Method != HLSKeyAES128 || first.Key.URI != "https://cdn.example.com/vod/keys/1.key" || first.Key.IsDRM {
		test.Fatalf("unexpected AES-128 key: %+v", first.Key)
	}
	if first.ByteRange == nil || first.ByteRange.Offset != 500 || first.ByteRange.Length != 1000 {
		test.Fatalf("unexpected first byte range: %+v", first.ByteRange)
	}

	second := playlist.Segments[1]
	if second.Sequence != 11 || !second.Discontinuity || second.Key != nil {
		test.Fatalf("expected discontinuity and cleared key on second segment: %+v", second)
	}
	if second.ByteRange == nil || second.ByteRange.Offset != 1500 || second.ByteRange.Length != 800 {
		test.Fatalf("expected running byte range offset 1500, got %+v", second.ByteRange)
	}
}

func TestParseHLSLiveAndDRMDetection(test *testing.T) {
	liveRaw := "#EXTM3U\n#EXT-X-TARGETDURATION:4\n#EXT-X-MEDIA-SEQUENCE:42\n#EXTINF:4.0,\nseg42.ts\n"
	livePlaylist, err := ParseHLS([]byte(liveRaw), "https://live.example.com/stream.m3u8")
	if err != nil {
		test.Fatalf("ParseHLS live failed: %v", err)
	}
	if livePlaylist.PlaylistType != HLSTypeLive || livePlaylist.EndList {
		test.Fatalf("expected LIVE playlist without ENDLIST: %+v", livePlaylist)
	}

	drmCases := []struct {
		name string
		body string
	}{
		{"sample-aes", "#EXTM3U\n#EXT-X-KEY:METHOD=SAMPLE-AES,URI=\"key\"\n"},
		{"fairplay-skd", "#EXTM3U\n#EXT-X-SESSION-KEY:METHOD=AES-128,URI=\"skd://asset\",KEYFORMAT=\"com.apple.streamingkeydelivery\"\n"},
		{"playready", "#EXTM3U\n#EXT-X-KEY:METHOD=AES-128,URI=\"https://k\",KEYFORMAT=\"com.microsoft.playready\"\n"},
		{"faxs", "#EXTM3U\n#EXT-X-FAXS-CM:abc\n"},
	}
	for _, item := range drmCases {
		test.Run(item.name, func(subtest *testing.T) {
			parsed, err := ParseHLS([]byte(item.body), "https://example.com/m.m3u8")
			if err != nil {
				subtest.Fatalf("ParseHLS failed: %v", err)
			}
			if !parsed.HasDRM {
				subtest.Fatalf("expected HasDRM=true for %s", item.name)
			}
		})
	}

	if _, err := ParseHLS([]byte("not a playlist"), "https://example.com/bad.m3u8"); !errors.Is(err, media.ErrProtocol) {
		test.Fatalf("expected ErrProtocol for missing #EXTM3U, got %v", err)
	}
}

func TestParseDASHSegmentTemplateTimelineAndLive(test *testing.T) {
	raw := `<?xml version="1.0" encoding="UTF-8"?>
<MPD type="static" mediaPresentationDuration="PT12S">
  <Period id="p1" start="PT0S">
    <AdaptationSet id="v" contentType="video" mimeType="video/mp4" codecs="avc1.640028">
      <SegmentTemplate timescale="1000" initialization="init-$RepresentationID$.mp4" media="seg-$RepresentationID$-$Number%03d$-$Time$.m4s" startNumber="1">
        <SegmentTimeline>
          <S t="0" d="4000" r="1"/>
          <S d="4000"/>
        </SegmentTimeline>
      </SegmentTemplate>
      <Representation id="1080p" bandwidth="4000000" width="1920" height="1080"/>
    </AdaptationSet>
    <AdaptationSet id="a" contentType="audio" mimeType="audio/mp4" lang="en" codecs="mp4a.40.2">
      <SegmentTemplate timescale="1000" duration="6000" media="audio-$Number$.m4s" startNumber="10"/>
      <Representation id="aac" bandwidth="128000" audioSamplingRate="48000"/>
    </AdaptationSet>
  </Period>
</MPD>`
	manifest, err := ParseDASH([]byte(raw), "https://cdn.example.com/dash/manifest.mpd")
	if err != nil {
		test.Fatalf("ParseDASH failed: %v", err)
	}
	if manifest.IsLive || manifest.HasDRM || manifest.MediaPresentationDuration != 12*time.Second {
		test.Fatalf("unexpected MPD metadata: %+v", manifest)
	}
	videoRep := manifest.Periods[0].AdaptationSets[0].Representations[0]
	if videoRep.InitializationURL != "https://cdn.example.com/dash/init-1080p.mp4" {
		test.Fatalf("unexpected init URL: %s", videoRep.InitializationURL)
	}
	if len(videoRep.Segments) != 3 {
		test.Fatalf("expected 3 timeline segments, got %d", len(videoRep.Segments))
	}
	if videoRep.Segments[2].URL != "https://cdn.example.com/dash/seg-1080p-003-8000.m4s" {
		test.Fatalf("unexpected segment URL: %s", videoRep.Segments[2].URL)
	}

	audioRep := manifest.Periods[0].AdaptationSets[1].Representations[0]
	if len(audioRep.Segments) != 2 || audioRep.Segments[1].URL != "https://cdn.example.com/dash/audio-11.m4s" {
		test.Fatalf("unexpected fixed-duration audio segments: %+v", audioRep.Segments)
	}

	dynamicRaw := `<MPD type="dynamic" minimumUpdatePeriod="PT2S" timeShiftBufferDepth="PT30S" availabilityStartTime="2026-01-01T00:00:00Z">
  <Period id="0"><AdaptationSet contentType="video"><ContentProtection schemeIdUri="urn:uuid:edef8ba9-79d6-4ace-a3c8-27dcd51d21ed"/><Representation id="1" bandwidth="1000"/></AdaptationSet></Period>
</MPD>`
	live, err := ParseDASH([]byte(dynamicRaw), "https://live.example.com/live.mpd")
	if err != nil {
		test.Fatalf("ParseDASH live failed: %v", err)
	}
	if !live.IsLive || !live.HasDRM || live.MinimumUpdatePeriod != 2*time.Second || live.TimeShiftBufferDepth != 30*time.Second || live.AvailabilityStartTime == nil {
		test.Fatalf("unexpected dynamic/DRM manifest: %+v", live)
	}
}

func TestParseDASHSegmentListAndBase(test *testing.T) {
	raw := `<MPD type="static">
  <Period id="0">
    <AdaptationSet>
      <Representation id="list" bandwidth="1000">
        <SegmentList duration="2">
          <Initialization sourceURL="init.mp4"/>
          <SegmentURL media="part1.m4s" mediaRange="0-999"/>
          <SegmentURL media="part2.m4s" mediaRange="1000-1999"/>
        </SegmentList>
      </Representation>
      <Representation id="base" bandwidth="500">
        <BaseURL>single.mp4</BaseURL>
        <SegmentBase indexRange="800-1200">
          <Initialization range="0-799"/>
        </SegmentBase>
      </Representation>
    </AdaptationSet>
  </Period>
</MPD>`
	manifest, err := ParseDASH([]byte(raw), "https://cdn.example.com/m.mpd")
	if err != nil {
		test.Fatalf("ParseDASH list/base failed: %v", err)
	}
	listRep := manifest.Periods[0].AdaptationSets[0].Representations[0]
	if len(listRep.Segments) != 2 || listRep.Segments[1].ByteRange != "1000-1999" {
		test.Fatalf("unexpected SegmentList: %+v", listRep)
	}
	baseRep := manifest.Periods[0].AdaptationSets[0].Representations[1]
	if baseRep.IndexRange != "800-1200" || baseRep.InitializationRange != "0-799" || baseRep.InitializationURL != "https://cdn.example.com/single.mp4" {
		test.Fatalf("unexpected SegmentBase: %+v", baseRep)
	}
}

func TestParseISMAndExpandSegments(test *testing.T) {
	raw := `<?xml version="1.0" encoding="utf-8"?>
<SmoothStreamingMedia MajorVersion="2" MinorVersion="2" TimeScale="10000000" Duration="60000000">
  <Protection><ProtectionHeader SystemID="9A04F079-9840-4286-AB92-E65BE0885F95">AAA=</ProtectionHeader></Protection>
  <StreamIndex Type="video" Name="video" Chunks="2" Url="QualityLevels({bitrate})/Fragments(video={start time})">
    <QualityLevel Index="0" Bitrate="1500000" FourCC="H264" MaxWidth="1280" MaxHeight="720"/>
    <c t="0" d="20000000"/>
    <c d="40000000"/>
  </StreamIndex>
</SmoothStreamingMedia>`
	manifest, err := ParseISM([]byte(raw), "https://cdn.example.com/stream.ism/Manifest")
	if err != nil {
		test.Fatalf("ParseISM failed: %v", err)
	}
	if !manifest.HasDRM || manifest.Duration != 6*time.Second || len(manifest.Streams) != 1 {
		test.Fatalf("unexpected ISM manifest: %+v", manifest)
	}
	segments, err := manifest.Streams[0].ExpandSegments(manifest.BaseURL, manifest.Streams[0].QualityLevels[0])
	if err != nil {
		test.Fatalf("ExpandSegments failed: %v", err)
	}
	if len(segments) != 2 || segments[1].URL != "https://cdn.example.com/stream.ism/QualityLevels(1500000)/Fragments(video=20000000)" {
		test.Fatalf("unexpected expanded ISM segments: %+v", segments)
	}
}
