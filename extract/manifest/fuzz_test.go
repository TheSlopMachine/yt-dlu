package manifest

import "testing"

func FuzzParseM3U8(fuzz *testing.F) {
	seeds := [][]byte{
		[]byte("#EXTM3U\n#EXT-X-TARGETDURATION:6\n#EXTINF:6.0,\nseg0.ts\n#EXT-X-ENDLIST\n"),
		[]byte("#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1000,RESOLUTION=1280x720\nlow.m3u8\n"),
		[]byte("#EXTM3U\n#EXT-X-KEY:METHOD=AES-128,URI=\"k.key\",IV=0x01\n#EXT-X-BYTERANGE:100@0\nseg.mp4\n"),
		[]byte("#EXTM3U\n#EXT-X-KEY:METHOD=SAMPLE-AES,URI=\"skd://x\"\n"),
		[]byte(""),
		[]byte("garbage"),
	}
	for _, seed := range seeds {
		fuzz.Add(seed)
	}
	fuzz.Fuzz(func(test *testing.T, data []byte) {
		if len(data) > 256<<10 {
			return
		}
		_, _ = ParseHLS(data, "https://example.com/live/master.m3u8")
	})
}

func FuzzParseMPD(fuzz *testing.F) {
	seeds := [][]byte{
		[]byte(`<MPD type="static" mediaPresentationDuration="PT10S"><Period id="0"><AdaptationSet contentType="video"><SegmentTemplate timescale="1000" duration="2000" media="seg-$Number$.m4s"/><Representation id="1" bandwidth="1000"/></AdaptationSet></Period></MPD>`),
		[]byte(`<MPD type="dynamic" minimumUpdatePeriod="PT2S"><Period><AdaptationSet><SegmentTemplate timescale="1"><SegmentTimeline><S t="0" d="2" r="3"/></SegmentTimeline></SegmentTemplate><Representation id="a" bandwidth="64000"/></AdaptationSet></Period></MPD>`),
		[]byte(`<MPD><Period><AdaptationSet><ContentProtection schemeIdUri="urn:uuid:edef8ba9-79d6-4ace-a3c8-27dcd51d21ed"/></AdaptationSet></Period></MPD>`),
		[]byte(""),
		[]byte("<MPD"),
	}
	for _, seed := range seeds {
		fuzz.Add(seed)
	}
	fuzz.Fuzz(func(test *testing.T, data []byte) {
		if len(data) > 256<<10 {
			return
		}
		_, _ = ParseDASH(data, "https://example.com/dash/manifest.mpd")
	})
}
