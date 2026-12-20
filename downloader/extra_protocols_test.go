package downloader

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/TheSlopMachine/yt-dlu/media"
	"github.com/TheSlopMachine/yt-dlu/transport"
)

func TestISMDownloaderPIFFHeaderSegmentsAndDRM(test *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/stream.ism/Manifest":
			_, _ = writer.Write([]byte(`<?xml version="1.0"?>
<SmoothStreamingMedia MajorVersion="2" MinorVersion="2" TimeScale="10000000" Duration="40000000">
  <StreamIndex Type="video" Name="video" Chunks="2" Url="QualityLevels({bitrate})/Fragments(video={start time})">
    <QualityLevel Index="0" Bitrate="1000000" FourCC="H264" MaxWidth="1280" MaxHeight="720"/>
    <c t="0" d="20000000"/>
    <c d="20000000"/>
  </StreamIndex>
</SmoothStreamingMedia>`))
		case "/stream.ism/QualityLevels(1000000)/Fragments(video=0)":
			_, _ = writer.Write([]byte("FRAG0"))
		case "/stream.ism/QualityLevels(1000000)/Fragments(video=20000000)":
			_, _ = writer.Write([]byte("FRAG1"))
		case "/drm.ism/Manifest":
			_, _ = writer.Write([]byte(`<SmoothStreamingMedia><Protection><ProtectionHeader SystemID="9A04F079">AAA=</ProtectionHeader></Protection></SmoothStreamingMedia>`))
		default:
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	client, _ := transport.New(transport.Options{})
	ism := NewISMDownloader(client)

	stream, err := ism.Open(context.Background(), Request{
		Format:      media.Format{ID: "ism-1", URL: server.URL + "/stream.ism/Manifest", Protocol: media.ProtocolISM},
		Concurrency: 2,
	})
	if err != nil {
		test.Fatalf("ISM Open failed: %v", err)
	}
	output, err := io.ReadAll(stream)
	_ = stream.Close()
	if err != nil {
		test.Fatalf("ISM ReadAll failed: %v", err)
	}
	if !bytes.Contains(output, []byte("ftyp")) || !bytes.Contains(output, []byte("moov")) || !bytes.HasSuffix(output, []byte("FRAG0FRAG1")) {
		test.Fatalf("unexpected ISM output: %d bytes", len(output))
	}

	_, err = ism.Open(context.Background(), Request{
		Format: media.Format{ID: "ism-drm", URL: server.URL + "/drm.ism/Manifest", Protocol: media.ProtocolISM},
	})
	if !errors.Is(err, media.ErrDRMProtected) {
		test.Fatalf("expected ErrDRMProtected on DRM ISM, got %v", err)
	}
}

func TestMHTMLDownloaderStreamingArchive(test *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "image/jpeg")
		switch request.URL.Path {
		case "/tile0.jpg":
			_, _ = writer.Write([]byte("TILE-ZERO"))
		case "/tile1.jpg":
			_, _ = writer.Write([]byte("TILE-ONE"))
		default:
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	client, _ := transport.New(transport.Options{})
	mhtml := NewMHTMLDownloader(client)

	stream, err := mhtml.Open(context.Background(), Request{
		Format: media.Format{
			ID:       "sb-1",
			URL:      server.URL + "/tile0.jpg\n" + server.URL + "/tile1.jpg",
			Protocol: media.ProtocolMHTML,
		},
	})
	if err != nil {
		test.Fatalf("MHTML Open failed: %v", err)
	}
	output, err := io.ReadAll(stream)
	_ = stream.Close()
	if err != nil {
		test.Fatalf("MHTML ReadAll failed: %v", err)
	}
	text := string(output)
	if !strings.Contains(text, "multipart/related") ||
		!strings.Contains(text, base64.StdEncoding.EncodeToString([]byte("TILE-ZERO"))) ||
		!strings.Contains(text, base64.StdEncoding.EncodeToString([]byte("TILE-ONE"))) {
		test.Fatalf("unexpected MHTML archive:\n%s", text)
	}
}

func TestExternalDownloaderMissingBinaryAndDRM(test *testing.T) {
	external := NewExternalFFmpegDownloader("nonexistent-yt-dlu-ffmpeg")
	_, err := external.Open(context.Background(), Request{
		Format: media.Format{
			ID:       "rtmp-1",
			URL:      "rtmp://example.com/live/stream",
			Protocol: media.ProtocolRTMP,
		},
	})
	if !errors.Is(err, media.ErrExternalTool) {
		test.Fatalf("expected ErrExternalTool for missing binary, got %v", err)
	}

	_, err = external.Open(context.Background(), Request{
		Format: media.Format{
			ID:           "rtmp-drm",
			URL:          "rtmpe://example.com/live/stream",
			Protocol:     media.ProtocolRTMPE,
			DRMProtected: true,
		},
	})
	if !errors.Is(err, media.ErrDRMProtected) {
		test.Fatalf("expected ErrDRMProtected on DRM RTMP format, got %v", err)
	}

	_, err = external.Open(context.Background(), Request{
		Format: media.Format{
			ID:       "bad-scheme",
			URL:      "file:///etc/passwd",
			Protocol: media.ProtocolRTMP,
		},
	})
	if !errors.Is(err, media.ErrInvalidInput) {
		test.Fatalf("expected ErrInvalidInput for disallowed scheme file://, got %v", err)
	}
}
