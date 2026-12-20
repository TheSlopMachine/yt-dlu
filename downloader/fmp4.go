package downloader

import (
	"context"

	"github.com/TheSlopMachine/yt-dlu/media"
	"github.com/TheSlopMachine/yt-dlu/transport"
)

// FMP4Downloader downloads fragmented HTTP MP4 streams using the bounded
// concurrent HTTP byte-range engine.
type FMP4Downloader struct {
	httpDownloader *HTTPDownloader
}

// NewFMP4Downloader constructs a fragmented MP4 downloader backed by client.
func NewFMP4Downloader(client transport.Doer) *FMP4Downloader {
	return &FMP4Downloader{httpDownloader: NewHTTPDownloader(client)}
}

// Name returns the downloader identifier.
func (downloader *FMP4Downloader) Name() string { return "fmp4" }

// Protocols returns supported canonical protocols.
func (downloader *FMP4Downloader) Protocols() []media.Protocol {
	return []media.Protocol{media.ProtocolFMP4}
}

// Capabilities describes FMP4Downloader's runtime guarantees.
func (downloader *FMP4Downloader) Capabilities() media.Capabilities {
	return media.Capabilities{
		SupportsPipe:   true,
		SupportsResume: true,
		SupportsLive:   true,
		Idempotent:     true,
	}
}

// Open streams a fragmented MP4 resource over HTTP(S).
func (downloader *FMP4Downloader) Open(ctx context.Context, request Request) (StreamReader, error) {
	if request.Format.DRMProtected {
		return nil, media.New(media.ErrDRMProtected, "fmp4", request.Format.URL, "format is DRM-protected and cannot be downloaded")
	}
	stream, err := downloader.httpDownloader.Open(ctx, request)
	if err != nil {
		return nil, err
	}
	return stream, nil
}
