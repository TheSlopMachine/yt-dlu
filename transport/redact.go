package transport

import (
	"net/url"

	"github.com/TheSlopMachine/yt-dlu/media"
)

// IsSensitiveHeader reports whether headerName carries credentials or cookies.
func IsSensitiveHeader(headerName string) bool {
	return media.IsSensitiveHeader(headerName)
}

// RedactURL removes userinfo credentials and masks known secret query parameters.
func RedactURL(rawURL string) string {
	return media.RedactURL(rawURL)
}

// RedactProxyURL masks embedded proxy credentials while keeping scheme, host, and port.
func RedactProxyURL(rawProxyURL string) string {
	if rawProxyURL == "" {
		return ""
	}
	parsed, err := url.Parse(rawProxyURL)
	if err != nil {
		return "[invalid-proxy-url]"
	}
	if parsed.User != nil {
		parsed.User = url.User("***")
	}
	return parsed.String()
}
