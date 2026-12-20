package downloader

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TheSlopMachine/yt-dlu/media"
	"github.com/TheSlopMachine/yt-dlu/transport"
)

func encryptAES128CBCForTest(plaintext, key, iv []byte) []byte {
	padding := aes.BlockSize - (len(plaintext) % aes.BlockSize)
	padded := append(bytes.Clone(plaintext), bytes.Repeat([]byte{byte(padding)}, padding)...)
	ciphertext := make([]byte, len(padded))
	block, _ := aes.NewCipher(key)
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(ciphertext, padded)
	return ciphertext
}

func TestHLSDownloaderVODAES128MapByteRangeAndMaster(test *testing.T) {
	key := []byte("0123456789abcdef")
	var iv [16]byte
	binary.BigEndian.PutUint64(iv[8:], 7) // media sequence 7

	initSegment := []byte("INIT")
	plainSeg0 := []byte("segment-zero-aes-data!")
	cipherSeg0 := encryptAES128CBCForTest(plainSeg0, key, iv[:])
	plainSeg1 := []byte("segment-one-plain")

	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/master.m3u8":
			_, _ = writer.Write([]byte("#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1000\nlow.m3u8\n#EXT-X-STREAM-INF:BANDWIDTH=5000\nhigh.m3u8\n"))
		case "/high.m3u8":
			_, _ = writer.Write([]byte(
				"#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-TARGETDURATION:6\n#EXT-X-MEDIA-SEQUENCE:7\n#EXT-X-PLAYLIST-TYPE:VOD\n" +
					"#EXT-X-MAP:URI=\"init.mp4\"\n" +
					"#EXT-X-KEY:METHOD=AES-128,URI=\"k.key\"\n" +
					"#EXTINF:6.0,\nseg0.ts\n" +
					"#EXT-X-DISCONTINUITY\n" +
					"#EXT-X-KEY:METHOD=NONE\n" +
					"#EXTINF:4.0,\n#EXT-X-BYTERANGE:17@5\nbundle.bin\n" +
					"#EXT-X-ENDLIST\n",
			))
		case "/init.mp4":
			_, _ = writer.Write(initSegment)
		case "/k.key":
			_, _ = writer.Write(key)
		case "/seg0.ts":
			_, _ = writer.Write(cipherSeg0)
		case "/bundle.bin":
			if request.Header.Get("Range") != "bytes=5-21" {
				writer.WriteHeader(http.StatusBadRequest)
				return
			}
			writer.Header().Set("Content-Range", "bytes 5-21/30")
			writer.WriteHeader(http.StatusPartialContent)
			_, _ = writer.Write(plainSeg1)
		default:
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	client, _ := transport.New(transport.Options{})
	hls := NewHLSDownloader(client)

	var discontinuitySeen atomic.Bool
	stream, err := hls.Open(context.Background(), Request{
		Format: media.Format{
			ID:       "hls-1",
			URL:      server.URL + "/master.m3u8",
			Protocol: media.ProtocolHLS,
		},
		Concurrency: 2,
		OnEvent: func(event media.Event) {
			if event.Message == "HLS discontinuity encountered" {
				discontinuitySeen.Store(true)
			}
		},
	})
	if err != nil {
		test.Fatalf("HLS Open failed: %v", err)
	}
	defer func() { _ = stream.Close() }()

	got, err := io.ReadAll(stream)
	if err != nil {
		test.Fatalf("HLS ReadAll failed: %v", err)
	}
	// Per RFC 8216, EXT-X-MAP re-emits after EXT-X-DISCONTINUITY.
	want := append(append(append(bytes.Clone(initSegment), plainSeg0...), initSegment...), plainSeg1...)
	if !bytes.Equal(got, want) {
		test.Fatalf("HLS output mismatch: got %q, want %q", string(got), string(want))
	}
	if !discontinuitySeen.Load() {
		test.Fatalf("expected discontinuity event emitted")
	}
}

func TestHLSDownloaderLivePollingAndDRMFailClosed(test *testing.T) {
	var polls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/live.m3u8":
			if polls.Add(1) == 1 {
				_, _ = writer.Write([]byte("#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:1\n#EXTINF:0.5,\ns1.ts\n"))
				return
			}
			_, _ = writer.Write([]byte("#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:1\n#EXTINF:0.5,\ns1.ts\n#EXTINF:0.5,\ns2.ts\n#EXT-X-ENDLIST\n"))
		case "/s1.ts":
			_, _ = writer.Write([]byte("ONE"))
		case "/s2.ts":
			_, _ = writer.Write([]byte("TWO"))
		case "/drm.m3u8":
			_, _ = writer.Write([]byte("#EXTM3U\n#EXT-X-KEY:METHOD=SAMPLE-AES,URI=\"skd://asset\"\n"))
		}
	}))
	defer server.Close()

	client, _ := transport.New(transport.Options{})
	hls := NewHLSDownloader(client)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	stream, err := hls.Open(ctx, Request{
		Format: media.Format{ID: "live", URL: server.URL + "/live.m3u8", Protocol: media.ProtocolHLS},
	})
	if err != nil {
		test.Fatalf("live HLS Open failed: %v", err)
	}
	got, err := io.ReadAll(stream)
	_ = stream.Close()
	if err != nil || string(got) != "ONETWO" {
		test.Fatalf("live HLS got=%q err=%v, want ONETWO", string(got), err)
	}

	_, err = hls.Open(context.Background(), Request{
		Format: media.Format{ID: "drm", URL: server.URL + "/drm.m3u8", Protocol: media.ProtocolHLS},
	})
	if !errors.Is(err, media.ErrDRMProtected) {
		test.Fatalf("expected ErrDRMProtected on SAMPLE-AES HLS, got %v", err)
	}
}

func TestDASHDownloaderTemplateMultiPeriodAndDRM(test *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/manifest.mpd":
			_, _ = writer.Write([]byte(`<?xml version="1.0"?>
<MPD type="static">
  <Period id="p1" duration="PT4S">
    <AdaptationSet contentType="video">
      <SegmentTemplate timescale="1000" duration="2000" initialization="init1.mp4" media="p1-$Number$.m4s" startNumber="1"/>
      <Representation id="v1" bandwidth="1000"/>
    </AdaptationSet>
  </Period>
  <Period id="p2" duration="PT2S">
    <AdaptationSet contentType="video">
      <SegmentTemplate timescale="1000" duration="2000" media="p2-$Number$.m4s" startNumber="1"/>
      <Representation id="v1" bandwidth="1000"/>
    </AdaptationSet>
  </Period>
</MPD>`))
		case "/drm.mpd":
			_, _ = writer.Write([]byte(`<MPD type="static"><Period id="0"><AdaptationSet><ContentProtection schemeIdUri="urn:uuid:edef8ba9-79d6-4ace-a3c8-27dcd51d21ed"/><Representation id="v1" bandwidth="1000"/></AdaptationSet></Period></MPD>`))
		case "/init1.mp4":
			_, _ = writer.Write([]byte("INIT1|"))
		case "/p1-1.m4s":
			_, _ = writer.Write([]byte("A|"))
		case "/p1-2.m4s":
			_, _ = writer.Write([]byte("B|"))
		case "/p2-1.m4s":
			_, _ = writer.Write([]byte("C"))
		default:
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	client, _ := transport.New(transport.Options{})
	dash := NewDASHDownloader(client)

	stream, err := dash.Open(context.Background(), Request{
		Format:      media.Format{ID: "v1", URL: server.URL + "/manifest.mpd", Protocol: media.ProtocolDASH},
		Concurrency: 2,
	})
	if err != nil {
		test.Fatalf("DASH Open failed: %v", err)
	}
	got, err := io.ReadAll(stream)
	_ = stream.Close()
	if err != nil || string(got) != "INIT1|A|B|C" {
		test.Fatalf("DASH got=%q err=%v, want INIT1|A|B|C", string(got), err)
	}

	_, err = dash.Open(context.Background(), Request{
		Format: media.Format{ID: "v1", URL: server.URL + "/drm.mpd", Protocol: media.ProtocolDASH},
	})
	if !errors.Is(err, media.ErrDRMProtected) {
		test.Fatalf("expected ErrDRMProtected on DASH Widevine MPD, got %v", err)
	}
}

func TestFMP4Downloader(test *testing.T) {
	payload := []byte("ftypmoovmoofmdat")
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		_, _ = writer.Write(payload)
	}))
	defer server.Close()

	client, _ := transport.New(transport.Options{})
	fmp4 := NewFMP4Downloader(client)
	stream, err := fmp4.Open(context.Background(), Request{
		Format: media.Format{ID: "fmp4-1", URL: server.URL, Protocol: media.ProtocolFMP4},
	})
	if err != nil {
		test.Fatalf("FMP4 Open failed: %v", err)
	}
	got, err := io.ReadAll(stream)
	_ = stream.Close()
	if err != nil || !bytes.Equal(got, payload) {
		test.Fatalf("FMP4 mismatch: got=%q err=%v", string(got), err)
	}
}
