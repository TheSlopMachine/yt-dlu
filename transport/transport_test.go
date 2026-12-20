package transport

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TheSlopMachine/yt-dlu/cache"
	"github.com/TheSlopMachine/yt-dlu/media"
)

func TestRedactURLAndProxy(test *testing.T) {
	raw := "https://alice:secret@example.com/watch?v=1&token=abc&sig=xyz&api_key=k1&keep=yes"
	redacted := RedactURL(raw)
	if strings.Contains(redacted, "secret") || strings.Contains(redacted, "abc") ||
		strings.Contains(redacted, "xyz") || strings.Contains(redacted, "k1") {
		test.Fatalf("secret leaked in redacted URL: %s", redacted)
	}
	if !strings.Contains(redacted, "keep=yes") || !strings.Contains(redacted, "v=1") {
		test.Fatalf("non-secret query parameter dropped: %s", redacted)
	}

	proxy := RedactProxyURL("socks5://user:pass123@proxy.local:1080")
	if strings.Contains(proxy, "pass123") || !strings.Contains(proxy, "proxy.local:1080") {
		test.Fatalf("unexpected redacted proxy URL: %s", proxy)
	}
}

func TestRetryBackoffAndRetryAfterCap(test *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		count := attempts.Add(1)
		if count < 3 {
			writer.WriteHeader(http.StatusServiceUnavailable)
			_, _ = writer.Write([]byte("busy"))
			return
		}
		writer.WriteHeader(http.StatusOK)
		_, _ = writer.Write([]byte("ok"))
	}))
	defer server.Close()

	client, err := New(Options{
		Retry: &RetryPolicy{
			MaxAttempts:   3,
			BaseDelay:     time.Millisecond,
			MaxDelay:      2 * time.Millisecond,
			MaxRetryAfter: time.Second,
			Sleep:         func(_ context.Context, _ time.Duration) error { return nil },
		},
	})
	if err != nil {
		test.Fatalf("New failed: %v", err)
	}
	defer client.CloseIdleConnections()

	response, err := client.DoSpec(context.Background(), media.RequestSpec{URL: server.URL})
	if err != nil {
		test.Fatalf("DoSpec failed: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK || attempts.Load() != 3 {
		test.Fatalf("got status=%d attempts=%d, want 200 and 3", response.StatusCode, attempts.Load())
	}

	// Retry-After exceeding MaxRetryAfter must fail fast with ErrRateLimited.
	limitedServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Retry-After", "120")
		writer.WriteHeader(http.StatusTooManyRequests)
	}))
	defer limitedServer.Close()

	_, err = client.DoSpec(context.Background(), media.RequestSpec{URL: limitedServer.URL})
	if !errors.Is(err, media.ErrRateLimited) {
		test.Fatalf("expected ErrRateLimited, got %v", err)
	}
	var mediaError *media.Error
	if !errors.As(err, &mediaError) || !mediaError.Retryable || mediaError.RetryAfter != 120*time.Second {
		test.Fatalf("unexpected media error metadata: %+v", mediaError)
	}
}

func TestConditionalCacheAndRangeBypass(test *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		hits.Add(1)
		if request.Header.Get("If-None-Match") == `"v1"` {
			writer.WriteHeader(http.StatusNotModified)
			return
		}
		writer.Header().Set("ETag", `"v1"`)
		writer.WriteHeader(http.StatusOK)
		_, _ = writer.Write([]byte("payload-v1"))
	}))
	defer server.Close()

	store := cache.NewMemoryStore(cache.Options{MaxEntries: 16, MaxBytes: 64 * 1024})
	client, err := New(Options{Cache: store, CacheMaxBodyBytes: 1024})
	if err != nil {
		test.Fatalf("New failed: %v", err)
	}
	defer client.CloseIdleConnections()

	first, err := client.DoSpec(context.Background(), media.RequestSpec{URL: server.URL})
	if err != nil {
		test.Fatalf("first DoSpec failed: %v", err)
	}
	body, _ := io.ReadAll(first.Body)
	_ = first.Body.Close()
	if string(body) != "payload-v1" {
		test.Fatalf("unexpected first body: %q", string(body))
	}

	second, err := client.DoSpec(context.Background(), media.RequestSpec{URL: server.URL})
	if err != nil {
		test.Fatalf("second DoSpec failed: %v", err)
	}
	body, _ = io.ReadAll(second.Body)
	_ = second.Body.Close()
	if string(body) != "payload-v1" {
		test.Fatalf("unexpected revalidated body: %q", string(body))
	}

	// Range request must bypass conditional cache.
	ranged, err := client.DoSpec(context.Background(), media.RequestSpec{
		URL:     server.URL,
		Headers: []media.Header{{Name: "Range", Value: "bytes=0-3"}},
	})
	if err != nil {
		test.Fatalf("range DoSpec failed: %v", err)
	}
	_ = ranged.Body.Close()
	if hits.Load() != 3 {
		test.Fatalf("expected 3 server hits, got %d", hits.Load())
	}
}

func TestRedirectPolicyStripsCrossOriginCredentials(test *testing.T) {
	var seenAuth, seenCookie string
	target := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		seenAuth = request.Header.Get("Authorization")
		seenCookie = request.Header.Get("Cookie")
		writer.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		http.Redirect(writer, request, target.URL, http.StatusFound)
	}))
	defer redirector.Close()

	client, err := New(Options{})
	if err != nil {
		test.Fatalf("New failed: %v", err)
	}
	defer client.CloseIdleConnections()

	response, err := client.DoSpec(context.Background(), media.RequestSpec{
		URL: redirector.URL,
		Headers: []media.Header{
			{Name: "Authorization", Value: "Bearer top-secret"},
			{Name: "Cookie", Value: "sid=xyz"},
		},
	})
	if err != nil {
		test.Fatalf("DoSpec failed: %v", err)
	}
	_ = response.Body.Close()

	if seenAuth != "" || seenCookie != "" {
		test.Fatalf("cross-origin redirect leaked credentials: auth=%q cookie=%q", seenAuth, seenCookie)
	}
}

func TestRedirectPolicyBlocksDowngrade(test *testing.T) {
	downgrade := DoerFunc(func(request *http.Request) (*http.Response, error) {
		header := make(http.Header)
		header.Set("Location", "http://example.com/insecure")
		return &http.Response{
			StatusCode: http.StatusFound,
			Header:     header,
			Body:       io.NopCloser(strings.NewReader("")),
		}, nil
	})
	wrapped := WithRedirectPolicy(DefaultRedirectPolicy())(downgrade)
	request, _ := http.NewRequest(http.MethodGet, "https://example.com/start", nil)
	_, err := wrapped.Do(request)
	if !errors.Is(err, media.ErrProtocol) {
		test.Fatalf("expected ErrProtocol on HTTPS->HTTP downgrade, got %v", err)
	}
}

func TestClientProfileAndImpersonationFailClosed(test *testing.T) {
	var seenUA string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		seenUA = request.Header.Get("User-Agent")
		writer.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	client, err := New(Options{
		Profile: ClientProfile{
			Client:  "chrome",
			Headers: []media.Header{{Name: "User-Agent", Value: "ProfileUA/1"}},
		},
	})
	if err != nil {
		test.Fatalf("New failed: %v", err)
	}
	defer client.CloseIdleConnections()

	response, err := client.DoSpec(context.Background(), media.RequestSpec{URL: server.URL})
	if err != nil {
		test.Fatalf("optional profile should fall back, got %v", err)
	}
	_ = response.Body.Close()
	if seenUA != "ProfileUA/1" {
		test.Fatalf("expected profile User-Agent, got %q", seenUA)
	}

	// Required profile without adapter must fail closed.
	strictClient, err := New(Options{
		Profile: ClientProfile{Client: "safari", Required: true},
	})
	if err != nil {
		test.Fatalf("New failed: %v", err)
	}
	defer strictClient.CloseIdleConnections()

	_, err = strictClient.DoSpec(context.Background(), media.RequestSpec{URL: server.URL})
	if !errors.Is(err, media.ErrUnsupported) {
		test.Fatalf("expected ErrUnsupported for missing required adapter, got %v", err)
	}
}

func TestCircuitBreakerAndRateLimiter(test *testing.T) {
	now := time.Unix(1000, 0)
	nowFunction := func() time.Time { return now }

	calls := 0
	doer := WithCircuitBreaker(CircuitBreakerPolicy{
		FailureThreshold: 2,
		OpenDuration:     10 * time.Second,
	}, nowFunction)(DoerFunc(func(_ *http.Request) (*http.Response, error) {
		calls++
		if calls <= 2 {
			return &http.Response{StatusCode: http.StatusInternalServerError, Body: io.NopCloser(strings.NewReader(""))}, nil
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("ok"))}, nil
	}))

	request, _ := http.NewRequest(http.MethodGet, "https://origin.example/item", nil)
	_, _ = doer.Do(request)
	_, _ = doer.Do(request)
	_, err := doer.Do(request)
	if !errors.Is(err, media.ErrExhausted) {
		test.Fatalf("expected open circuit ErrExhausted, got %v", err)
	}

	now = now.Add(11 * time.Second)
	response, err := doer.Do(request)
	if err != nil || response.StatusCode != http.StatusOK {
		test.Fatalf("expected half-open recovery 200, got response=%v err=%v", response, err)
	}

	// Rate limiter must cancel cleanly when context expires.
	limited := WithRateLimiter(RateLimitPolicy{RequestsPerSecond: 0.1, Burst: 1}, time.Now)(
		DoerFunc(func(_ *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("ok"))}, nil
		}),
	)
	firstResponse, err := limited.Do(request)
	if err != nil || firstResponse.StatusCode != http.StatusOK {
		test.Fatalf("first rate-limited request failed: %v", err)
	}
	canceledCtx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	secondRequest, _ := http.NewRequestWithContext(canceledCtx, http.MethodGet, "https://origin.example/item", nil)
	_, err = limited.Do(secondRequest)
	if !errors.Is(err, media.ErrCanceled) {
		test.Fatalf("expected ErrCanceled on rate limiter wait, got %v", err)
	}
}

func TestCookieJarNetscapeAndJSONRoundTrip(test *testing.T) {
	jar := NewMemoryCookieJar()
	targetURL, _ := url.Parse("https://video.example.com/watch")
	jar.SetCookies(targetURL, []*http.Cookie{
		{Name: "session", Value: "abc", Domain: "example.com", Path: "/", Secure: true, HttpOnly: true},
		{Name: "evil", Value: "no", Domain: "other.org", Path: "/"},
	})
	if len(jar.Entries()) != 1 {
		test.Fatalf("expected cross-domain cookie rejected, got %d entries", len(jar.Entries()))
	}

	var netscapeBuffer bytes.Buffer
	if err := jar.ExportNetscape(&netscapeBuffer); err != nil {
		test.Fatalf("ExportNetscape failed: %v", err)
	}
	if !strings.Contains(netscapeBuffer.String(), "#HttpOnly_.example.com") {
		test.Fatalf("expected #HttpOnly_ prefix in Netscape export: %s", netscapeBuffer.String())
	}
	imported, err := ImportNetscape(&netscapeBuffer)
	if err != nil || len(imported) != 1 || !imported[0].HTTPOnly || imported[0].Value != "abc" {
		test.Fatalf("ImportNetscape mismatch: entries=%+v err=%v", imported, err)
	}

	var jsonBuffer bytes.Buffer
	if err := jar.ExportJSON(&jsonBuffer); err != nil {
		test.Fatalf("ExportJSON failed: %v", err)
	}
	jsonEntries, err := ImportJSON(&jsonBuffer)
	if err != nil || len(jsonEntries) != 1 || jsonEntries[0].Name != "session" {
		test.Fatalf("ImportJSON mismatch: entries=%+v err=%v", jsonEntries, err)
	}

	// Atomic file write check.
	destination := filepath.Join(test.TempDir(), "cookies.txt")
	if err := WriteFileAtomic(destination, jar.ExportNetscape); err != nil {
		test.Fatalf("WriteFileAtomic failed: %v", err)
	}
	info, err := os.Stat(destination)
	if err != nil {
		test.Fatalf("stat failed: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		test.Fatalf("expected 0600 permissions, got %o", info.Mode().Perm())
	}
}

func TestAuthProvidersAndRefreshOnce(test *testing.T) {
	var refreshCount atomic.Int32
	var seenHeader string
	var attempts atomic.Int32

	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		seenHeader = request.Header.Get("Authorization")
		if attempts.Add(1) == 1 {
			writer.WriteHeader(http.StatusUnauthorized)
			return
		}
		writer.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	parsed, _ := url.Parse(server.URL)
	provider := NewRefreshingAuthProvider("oauth", []string{parsed.Hostname()}, func(_ context.Context) (AuthResult, error) {
		count := refreshCount.Add(1)
		token := "initial"
		if count > 1 {
			token = "refreshed"
		}
		return AuthResult{Headers: []media.Header{{Name: "Authorization", Value: "Bearer " + token}}}, nil
	})

	client, err := New(Options{AuthProviders: []AuthProvider{provider}})
	if err != nil {
		test.Fatalf("New failed: %v", err)
	}
	defer client.CloseIdleConnections()

	response, err := client.DoSpec(context.Background(), media.RequestSpec{URL: server.URL})
	if err != nil || response.StatusCode != http.StatusOK {
		test.Fatalf("expected refreshed 200, got %v err=%v", response, err)
	}
	if seenHeader != "Bearer refreshed" || refreshCount.Load() != 2 {
		test.Fatalf("unexpected refresh behavior: header=%q refreshes=%d", seenHeader, refreshCount.Load())
	}

	netrc, err := ParseNetrc(strings.NewReader("machine api.example.com login alice password secret\n"))
	if err != nil {
		test.Fatalf("ParseNetrc failed: %v", err)
	}
	apiURL, _ := url.Parse("https://api.example.com/v1")
	result, ok, err := netrc.Provide(context.Background(), AuthRequest{URL: apiURL})
	if err != nil || !ok || len(result.Headers) != 1 {
		test.Fatalf("expected netrc match, got ok=%v err=%v", ok, err)
	}
	otherURL, _ := url.Parse("https://other.example.com/v1")
	if _, ok, _ := netrc.Provide(context.Background(), AuthRequest{URL: otherURL}); ok {
		test.Fatalf("netrc must not match unrelated host")
	}
}

func TestStaticProxyNoProxyAndSOCKS5(test *testing.T) {
	// Start a minimal loopback SOCKS5 server forwarding CONNECT to target.
	target := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		_, _ = writer.Write([]byte("via-socks5"))
	}))
	defer target.Close()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		test.Fatalf("listen failed: %v", err)
	}
	defer func() { _ = listener.Close() }()

	go serveMinimalSOCKS5(listener)

	provider, err := NewStaticProxyProvider("socks5://"+listener.Addr().String(), "bypass.local,10.0.0.0/8", 2*time.Second, false)
	if err != nil {
		test.Fatalf("NewStaticProxyProvider failed: %v", err)
	}
	defer func() { _ = provider.Close() }()

	client, err := New(Options{Proxy: provider})
	if err != nil {
		test.Fatalf("New failed: %v", err)
	}
	defer client.CloseIdleConnections()

	response, err := client.DoSpec(context.Background(), media.RequestSpec{URL: target.URL})
	if err != nil {
		test.Fatalf("SOCKS5 request failed: %v", err)
	}
	body, _ := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if string(body) != "via-socks5" {
		test.Fatalf("unexpected SOCKS5 body: %q", string(body))
	}

	matcher := parseNoProxy("bypass.local,.internal,10.0.0.0/8")
	if !matcher.matches("bypass.local") || !matcher.matches("svc.internal") || !matcher.matches("10.2.3.4") || matcher.matches("public.example.com") {
		test.Fatalf("NO_PROXY matcher behaved unexpectedly")
	}
}

func serveMinimalSOCKS5(listener net.Listener) {
	for {
		clientConn, err := listener.Accept()
		if err != nil {
			return
		}
		go func(conn net.Conn) {
			defer func() { _ = conn.Close() }()
			header := make([]byte, 2)
			if _, err := io.ReadFull(conn, header); err != nil {
				return
			}
			methods := make([]byte, header[1])
			if _, err := io.ReadFull(conn, methods); err != nil {
				return
			}
			_, _ = conn.Write([]byte{0x05, 0x00})

			requestHeader := make([]byte, 4)
			if _, err := io.ReadFull(conn, requestHeader); err != nil {
				return
			}
			var host string
			switch requestHeader[3] {
			case 0x01:
				addr := make([]byte, 4)
				if _, err := io.ReadFull(conn, addr); err != nil {
					return
				}
				host = net.IP(addr).String()
			case 0x03:
				length := make([]byte, 1)
				if _, err := io.ReadFull(conn, length); err != nil {
					return
				}
				addr := make([]byte, length[0])
				if _, err := io.ReadFull(conn, addr); err != nil {
					return
				}
				host = string(addr)
			default:
				return
			}
			portBytes := make([]byte, 2)
			if _, err := io.ReadFull(conn, portBytes); err != nil {
				return
			}
			port := int(portBytes[0])<<8 | int(portBytes[1])
			upstream, err := net.Dial("tcp", net.JoinHostPort(host, strconv.Itoa(port)))
			if err != nil {
				return
			}
			defer func() { _ = upstream.Close() }()
			_, _ = conn.Write([]byte{0x05, 0x00, 0x00, 0x01, 127, 0, 0, 1, 0, 0})

			go func() {
				_, _ = io.Copy(upstream, conn)
			}()
			_, _ = io.Copy(conn, upstream)
		}(clientConn)
	}
}

func TestResponseSizeLimitAndRedactedLogging(test *testing.T) {
	var entries []LogEntry
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusOK)
		_, _ = writer.Write([]byte("0123456789abcdef"))
	}))
	defer server.Close()

	client, err := New(Options{
		MaxResponseBodyBytes: 8,
		Logger: func(entry LogEntry) {
			entries = append(entries, entry)
		},
	})
	if err != nil {
		test.Fatalf("New failed: %v", err)
	}
	defer client.CloseIdleConnections()

	_, err = client.DoSpec(context.Background(), media.RequestSpec{
		URL: server.URL + "?token=supersecret",
	})
	if !errors.Is(err, media.ErrProtocol) {
		test.Fatalf("expected ErrProtocol when Content-Length exceeds limit, got %v", err)
	}
	if len(entries) != 1 || strings.Contains(entries[0].URL, "supersecret") {
		test.Fatalf("expected redacted log entry, got %+v", entries)
	}
}

func TestDefaultTransportNoEnvProxyAndOptIn(test *testing.T) {
	defaultTransport := DefaultHTTPTransport(false)
	if defaultTransport.Proxy != nil {
		test.Fatalf("default library transport must keep Proxy nil")
	}

	options := Options{}
	WithEnvironmentProxy(true)(&options)
	if !options.UseEnvironmentProxy {
		test.Fatalf("expected UseEnvironmentProxy enabled")
	}
	client, err := New(options)
	if err != nil {
		test.Fatalf("New with env proxy failed: %v", err)
	}
	defer client.CloseIdleConnections()
	underlying, ok := client.(*clientTransport)
	if !ok || underlying.base.Proxy == nil {
		test.Fatalf("expected http.ProxyFromEnvironment attached when opted in")
	}
}

func TestRateLimiterHonorsRetryAfter(test *testing.T) {
	now := time.Unix(2000, 0)
	nowFunc := func() time.Time { return now }

	calls := 0
	limited := WithRateLimiter(RateLimitPolicy{RequestsPerSecond: 100, Burst: 10}, nowFunc)(
		DoerFunc(func(_ *http.Request) (*http.Response, error) {
			calls++
			header := make(http.Header)
			if calls == 1 {
				header.Set("Retry-After", "5")
				return &http.Response{
					StatusCode: http.StatusTooManyRequests,
					Header:     header,
					Body:       io.NopCloser(strings.NewReader("")),
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     header,
				Body:       io.NopCloser(strings.NewReader("ok")),
			}, nil
		}),
	)

	request, _ := http.NewRequest(http.MethodGet, "https://retry-after.example/item", nil)
	first, err := limited.Do(request)
	if err != nil || first.StatusCode != http.StatusTooManyRequests {
		test.Fatalf("first call unexpected: response=%v err=%v", first, err)
	}

	// Second call while Retry-After window is active must wait and honor ctx cancel.
	canceledCtx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	secondRequest, _ := http.NewRequestWithContext(canceledCtx, http.MethodGet, "https://retry-after.example/item", nil)
	_, err = limited.Do(secondRequest)
	if !errors.Is(err, media.ErrCanceled) {
		test.Fatalf("expected ErrCanceled during Retry-After backoff, got %v", err)
	}

	// Once Retry-After elapses, request succeeds immediately.
	now = now.Add(6 * time.Second)
	third, err := limited.Do(request)
	if err != nil || third.StatusCode != http.StatusOK {
		test.Fatalf("expected 200 after Retry-After elapsed, got response=%v err=%v", third, err)
	}
}
