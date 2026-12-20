package proxypool

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pool "github.com/TheSlopMachine/proxypool/v2"
	"github.com/TheSlopMachine/yt-dlu/media"
	"github.com/TheSlopMachine/yt-dlu/transport"
)

type fakeBackend struct {
	mutex          sync.Mutex
	proxies        []pool.ProxyInfo
	reportedFails  []string
	reportedOK     int
	selectOverride func(context.Context, pool.SelectRequest) (pool.SelectResult, error)
}

func (backend *fakeBackend) Select(ctx context.Context, request pool.SelectRequest) (pool.SelectResult, error) {
	if backend.selectOverride != nil {
		return backend.selectOverride(ctx, request)
	}
	excluded := make(map[string]struct{}, len(request.Exclude))
	for _, item := range request.Exclude {
		excluded[item] = struct{}{}
	}
	backend.mutex.Lock()
	defer backend.mutex.Unlock()
	var matched []pool.ProxyInfo
	for _, candidate := range backend.proxies {
		if _, skip := excluded[candidate.URL]; skip {
			continue
		}
		matched = append(matched, candidate)
	}
	return pool.SelectResult{Proxies: matched}, nil
}

func (backend *fakeBackend) ReportFailure(proxyURL string, _ pool.FailReason, _ bool) {
	backend.mutex.Lock()
	backend.reportedFails = append(backend.reportedFails, proxyURL)
	backend.mutex.Unlock()
}

func (backend *fakeBackend) ReportSuccess(_ string, _ time.Duration) {
	backend.mutex.Lock()
	backend.reportedOK++
	backend.mutex.Unlock()
}

func TestAdapterFailoverStickyAndObserverStats(test *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		_, _ = writer.Write([]byte("proxied-ok"))
	}))
	defer target.Close()

	var proxyHits atomic.Int32
	goodProxy := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		proxyHits.Add(1)
		response, err := http.Get(request.URL.String())
		if err != nil {
			writer.WriteHeader(http.StatusBadGateway)
			return
		}
		defer func() { _ = response.Body.Close() }()
		writer.WriteHeader(response.StatusCode)
		_, _ = io.Copy(writer, response.Body)
	}))
	defer goodProxy.Close()

	backend := &fakeBackend{
		proxies: []pool.ProxyInfo{
			{URL: "http://127.0.0.1:1"}, // unreachable proxy forces failover
			{URL: goodProxy.URL},
		},
	}

	adapter, err := New(Options{
		Backend:     backend,
		SessionID:   "sess-1",
		DialTimeout: 250 * time.Millisecond,
	})
	if err != nil {
		test.Fatalf("New failed: %v", err)
	}
	defer func() { _ = adapter.Close() }()

	client, err := transport.New(transport.Options{Proxy: adapter})
	if err != nil {
		test.Fatalf("transport.New failed: %v", err)
	}
	defer client.CloseIdleConnections()

	// First request fails over from dead proxy to goodProxy.
	first, err := client.DoSpec(context.Background(), media.RequestSpec{URL: target.URL})
	if err != nil {
		test.Fatalf("first DoSpec failed: %v", err)
	}
	body, _ := io.ReadAll(first.Body)
	_ = first.Body.Close()
	if string(body) != "proxied-ok" {
		test.Fatalf("unexpected body: %q", string(body))
	}

	// Second request should reuse goodProxy via sticky key without hitting dead proxy again.
	second, err := client.DoSpec(context.Background(), media.RequestSpec{URL: target.URL})
	if err != nil {
		test.Fatalf("second DoSpec failed: %v", err)
	}
	_ = second.Body.Close()

	stats := adapter.Stats()
	if stats.Successes != 2 || stats.Failures < 1 {
		test.Fatalf("unexpected adapter stats: %+v", stats)
	}
	if proxyHits.Load() != 2 {
		test.Fatalf("expected 2 sticky hits on goodProxy, got %d", proxyHits.Load())
	}
	if len(stats.SuccessLatency) != 1 {
		test.Fatalf("expected latency recorded for goodProxy, got %+v", stats.SuccessLatency)
	}
}

func TestAdapterFailClosedNoDirectLeak(test *testing.T) {
	var directHit atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		directHit.Store(true)
		_, _ = writer.Write([]byte("leaked"))
	}))
	defer target.Close()

	emptyBackend := &fakeBackend{
		selectOverride: func(_ context.Context, _ pool.SelectRequest) (pool.SelectResult, error) {
			return pool.SelectResult{TimedOut: true}, nil
		},
	}

	adapter, err := New(Options{Backend: emptyBackend})
	if err != nil {
		test.Fatalf("New failed: %v", err)
	}
	defer func() { _ = adapter.Close() }()

	client, err := transport.New(transport.Options{Proxy: adapter})
	if err != nil {
		test.Fatalf("transport.New failed: %v", err)
	}
	defer client.CloseIdleConnections()

	_, err = client.DoSpec(context.Background(), media.RequestSpec{URL: target.URL})
	if err == nil {
		test.Fatalf("expected fail-closed error when no proxy is available")
	}
	if directHit.Load() {
		test.Fatalf("real IP leaked via direct fallback despite FallbackFail default")
	}
}

func TestAdapterPoolMarkDeadAndStaticTransport(test *testing.T) {
	proxyPool, err := pool.NewPool(pool.NewMemoryCache())
	if err != nil {
		test.Fatalf("NewPool failed: %v", err)
	}
	adapter, err := New(Options{Pool: proxyPool})
	if err != nil {
		test.Fatalf("New with pool failed: %v", err)
	}
	defer func() { _ = adapter.Close() }()

	// Calling MarkDead/Suspect on unknown URL returns false cleanly without panicking.
	if adapter.MarkDead("http://1.2.3.4:8080", "tls_error") {
		test.Fatalf("expected false for unknown proxy MarkDead")
	}
	if adapter.Suspect("http://1.2.3.4:8080", pool.FailTimeout) {
		test.Fatalf("expected false for unknown proxy Suspect")
	}

	staticTransport, err := StaticProxyTransport("socks5://user:pass@127.0.0.1:1080", time.Second)
	if err != nil || staticTransport == nil {
		test.Fatalf("StaticProxyTransport failed: %v", err)
	}

	_, err = StaticProxyTransport("ftp://user:secret@127.0.0.1:21", time.Second)
	if err == nil || strings.Contains(err.Error(), "secret") {
		test.Fatalf("expected redacted error for invalid static proxy URL, got %v", err)
	}
}
