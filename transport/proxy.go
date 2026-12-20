package transport

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/TheSlopMachine/yt-dlu/media"
)

// ProxyProvider supplies a proxy-aware http.RoundTripper.
type ProxyProvider interface {
	RoundTripper() http.RoundTripper
	Close() error
}

// StaticProxyProvider routes HTTP requests through one static HTTP(S) or SOCKS5 proxy
// while honoring an optional NO_PROXY bypass list.
type StaticProxyProvider struct {
	transport *http.Transport
	redacted  string
}

// NewStaticProxyProvider validates rawProxyURL and constructs a pure-Go proxy transport.
// Supported schemes: http, https, socks5, socks5h.
func NewStaticProxyProvider(rawProxyURL string, noProxyList string, dialTimeout time.Duration, insecureSkipTLSVerify bool) (*StaticProxyProvider, error) {
	parsedProxy, err := url.Parse(rawProxyURL)
	if err != nil || parsedProxy.Scheme == "" || parsedProxy.Host == "" {
		return nil, media.New(media.ErrInvalidInput, "transport", RedactProxyURL(rawProxyURL), "invalid proxy URL")
	}
	if dialTimeout <= 0 {
		dialTimeout = defaultDialTimeout
	}

	bypass := parseNoProxy(noProxyList)
	scheme := strings.ToLower(parsedProxy.Scheme)
	redacted := RedactProxyURL(rawProxyURL)

	var httpTransport *http.Transport
	switch scheme {
	case "http", "https":
		httpTransport = &http.Transport{
			Proxy: func(request *http.Request) (*url.URL, error) {
				if bypass.matches(request.URL.Hostname()) {
					return nil, nil
				}
				return parsedProxy, nil
			},
			DialContext: (&net.Dialer{
				Timeout:   dialTimeout,
				KeepAlive: 30 * time.Second,
			}).DialContext,
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          defaultMaxIdleConns,
			MaxIdleConnsPerHost:   defaultMaxIdleConnsPerHost,
			IdleConnTimeout:       defaultIdleConnTimeout,
			TLSHandshakeTimeout:   defaultTLSHandshakeTimeout,
			ResponseHeaderTimeout: defaultResponseHeaderTimeout,
			TLSClientConfig: &tls.Config{
				MinVersion:         tls.VersionTLS12,
				InsecureSkipVerify: insecureSkipTLSVerify, //nolint:gosec // explicit caller option only.
			},
		}
	case "socks5", "socks5h":
		directDialer := &net.Dialer{
			Timeout:   dialTimeout,
			KeepAlive: 30 * time.Second,
		}
		httpTransport = &http.Transport{
			DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
				host, _, splitErr := net.SplitHostPort(address)
				if splitErr == nil && bypass.matches(host) {
					return directDialer.DialContext(ctx, network, address)
				}
				return dialSOCKS5(ctx, parsedProxy, address, dialTimeout, redacted)
			},
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          defaultMaxIdleConns,
			MaxIdleConnsPerHost:   defaultMaxIdleConnsPerHost,
			IdleConnTimeout:       defaultIdleConnTimeout,
			TLSHandshakeTimeout:   defaultTLSHandshakeTimeout,
			ResponseHeaderTimeout: defaultResponseHeaderTimeout,
			TLSClientConfig: &tls.Config{
				MinVersion:         tls.VersionTLS12,
				InsecureSkipVerify: insecureSkipTLSVerify, //nolint:gosec // explicit caller option only.
			},
		}
	default:
		return nil, media.New(media.ErrUnsupported, "transport", redacted, fmt.Sprintf("unsupported proxy scheme %q", scheme))
	}

	return &StaticProxyProvider{
		transport: httpTransport,
		redacted:  redacted,
	}, nil
}

// RoundTripper returns the underlying proxy-configured http.RoundTripper.
func (provider *StaticProxyProvider) RoundTripper() http.RoundTripper {
	return provider.transport
}

// Close closes idle connections held by the proxy transport.
func (provider *StaticProxyProvider) Close() error {
	if provider.transport != nil {
		provider.transport.CloseIdleConnections()
	}
	return nil
}

// RedactedURL returns the credential-masked proxy URL.
func (provider *StaticProxyProvider) RedactedURL() string {
	return provider.redacted
}

type noProxyMatcher struct {
	allowAll bool
	hosts    []string
	suffixes []string
	prefixes []netip.Prefix
}

func parseNoProxy(raw string) noProxyMatcher {
	var matcher noProxyMatcher
	for _, item := range strings.Split(raw, ",") {
		trimmed := strings.ToLower(strings.TrimSpace(item))
		if trimmed == "" {
			continue
		}
		if trimmed == "*" {
			matcher.allowAll = true
			return matcher
		}
		if prefix, err := netip.ParsePrefix(trimmed); err == nil {
			matcher.prefixes = append(matcher.prefixes, prefix)
			continue
		}
		if strings.HasPrefix(trimmed, ".") {
			matcher.suffixes = append(matcher.suffixes, trimmed)
			continue
		}
		matcher.hosts = append(matcher.hosts, trimmed)
	}
	return matcher
}

func (matcher noProxyMatcher) matches(host string) bool {
	if matcher.allowAll {
		return true
	}
	normalized := strings.ToLower(strings.TrimSpace(host))
	if normalized == "" {
		return false
	}
	if address, err := netip.ParseAddr(normalized); err == nil {
		for _, prefix := range matcher.prefixes {
			if prefix.Contains(address) {
				return true
			}
		}
	}
	for _, exact := range matcher.hosts {
		if normalized == exact {
			return true
		}
	}
	for _, suffix := range matcher.suffixes {
		bare := strings.TrimPrefix(suffix, ".")
		if normalized == bare || strings.HasSuffix(normalized, suffix) {
			return true
		}
	}
	return false
}

// dialSOCKS5 performs an RFC 1928 / RFC 1929 SOCKS5 CONNECT handshake.
func dialSOCKS5(ctx context.Context, proxyURL *url.URL, targetAddress string, timeout time.Duration, redacted string) (net.Conn, error) {
	proxyHost := proxyURL.Hostname()
	proxyPort := proxyURL.Port()
	if proxyPort == "" {
		proxyPort = "1080"
	}
	proxyAddr := net.JoinHostPort(proxyHost, proxyPort)

	dialer := &net.Dialer{Timeout: timeout}
	conn, err := dialer.DialContext(ctx, "tcp", proxyAddr)
	if err != nil {
		return nil, media.Wrap(media.ErrProtocol, "transport", redacted, "failed to connect to SOCKS5 proxy", err)
	}
	fail := func(message string, cause error) (net.Conn, error) {
		_ = conn.Close()
		if cause != nil {
			return nil, media.Wrap(media.ErrProtocol, "transport", redacted, message, cause)
		}
		return nil, media.New(media.ErrProtocol, "transport", redacted, message)
	}

	deadline := time.Now().Add(timeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	_ = conn.SetDeadline(deadline)

	hasAuth := proxyURL.User != nil
	var username, password string
	if hasAuth {
		username = proxyURL.User.Username()
		password, _ = proxyURL.User.Password()
		if len(username) > 255 || len(password) > 255 {
			return fail("SOCKS5 credentials exceed 255 bytes", nil)
		}
		_, err = conn.Write([]byte{0x05, 0x02, 0x00, 0x02})
	} else {
		_, err = conn.Write([]byte{0x05, 0x01, 0x00})
	}
	if err != nil {
		return fail("failed to send SOCKS5 greeting", err)
	}

	greeting := make([]byte, 2)
	if _, err = io.ReadFull(conn, greeting); err != nil {
		return fail("failed to read SOCKS5 greeting reply", err)
	}
	if greeting[0] != 0x05 {
		return fail("invalid SOCKS5 version reply", nil)
	}
	switch greeting[1] {
	case 0x00:
		// No authentication required.
	case 0x02:
		if !hasAuth {
			return fail("SOCKS5 proxy requires authentication", nil)
		}
		packet := make([]byte, 0, 3+len(username)+len(password))
		packet = append(packet, 0x01, byte(len(username)))
		packet = append(packet, username...)
		packet = append(packet, byte(len(password)))
		packet = append(packet, password...)
		if _, err = conn.Write(packet); err != nil {
			return fail("failed to send SOCKS5 authentication", err)
		}
		authReply := make([]byte, 2)
		if _, err = io.ReadFull(conn, authReply); err != nil {
			return fail("failed to read SOCKS5 authentication reply", err)
		}
		if authReply[1] != 0x00 {
			return fail("SOCKS5 proxy rejected credentials", nil)
		}
	default:
		return fail("SOCKS5 proxy has no acceptable authentication method", nil)
	}

	targetHost, portString, err := net.SplitHostPort(targetAddress)
	if err != nil {
		return fail("invalid SOCKS5 target address", err)
	}
	targetPort, err := strconv.Atoi(portString)
	if err != nil || targetPort < 1 || targetPort > 65535 {
		return fail("invalid SOCKS5 target port", err)
	}

	request := make([]byte, 0, 7+len(targetHost))
	request = append(request, 0x05, 0x01, 0x00)
	if ipAddress := net.ParseIP(targetHost); ipAddress != nil {
		if ipv4 := ipAddress.To4(); ipv4 != nil {
			request = append(request, 0x01)
			request = append(request, ipv4...)
		} else {
			request = append(request, 0x04)
			request = append(request, ipAddress.To16()...)
		}
	} else {
		if len(targetHost) > 255 {
			return fail("SOCKS5 target hostname exceeds 255 bytes", nil)
		}
		request = append(request, 0x03, byte(len(targetHost)))
		request = append(request, targetHost...)
	}
	portBytes := make([]byte, 2)
	binary.BigEndian.PutUint16(portBytes, uint16(targetPort))
	request = append(request, portBytes...)

	if _, err = conn.Write(request); err != nil {
		return fail("failed to send SOCKS5 CONNECT request", err)
	}

	header := make([]byte, 4)
	if _, err = io.ReadFull(conn, header); err != nil {
		return fail("failed to read SOCKS5 CONNECT reply", err)
	}
	if header[0] != 0x05 || header[1] != 0x00 {
		return fail(fmt.Sprintf("SOCKS5 CONNECT rejected with code 0x%02x", header[1]), nil)
	}

	var discardLength int
	switch header[3] {
	case 0x01:
		discardLength = 4 + 2
	case 0x04:
		discardLength = 16 + 2
	case 0x03:
		lengthByte := make([]byte, 1)
		if _, err = io.ReadFull(conn, lengthByte); err != nil {
			return fail("failed to read SOCKS5 domain length", err)
		}
		discardLength = int(lengthByte[0]) + 2
	default:
		return fail("invalid SOCKS5 bound address type", nil)
	}
	if _, err = io.CopyN(io.Discard, conn, int64(discardLength)); err != nil {
		return fail("failed to read SOCKS5 bound address", err)
	}

	_ = conn.SetDeadline(time.Time{})
	return conn, nil
}
