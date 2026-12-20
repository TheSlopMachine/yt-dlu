// Package proxypool adapts github.com/TheSlopMachine/proxypool/v2 (v2.1.2)
// to transport.ProxyProvider with fail-closed defaults, per-host sticky sessions,
// and route-observer success/failure telemetry.
package proxypool

import (
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	pool "github.com/TheSlopMachine/proxypool/v2"
	"github.com/TheSlopMachine/yt-dlu/media"
	"github.com/TheSlopMachine/yt-dlu/transport"
)

const (
	defaultStickyTTL   = 5 * time.Minute
	defaultMaxAttempts = 3
)

// Options configures an Adapter wrapping proxypool/v2.
type Options struct {
	Pool            *pool.ProxyPool
	Backend         pool.Backend
	Policy          func(request *http.Request) (pool.RoutePolicy, error)
	Countries       []string
	Fallback        pool.FallbackMode // Defaults to pool.FallbackFail (fail closed).
	MaxAttempts     int
	DialTimeout     time.Duration
	RequireTimeout  time.Duration
	StickyTTL       time.Duration
	SessionID       string
	Guard           func(targetAddress string) error
	DirectTransport http.RoundTripper
	Observer        *pool.RouteObserver
}

// Stats captures route outcomes observed by the adapter.
// This tracks success latency directly because poolBackend.ReportSuccess is a no-op in proxypool/v2.
type Stats struct {
	Attempts       int64
	Successes      int64
	Failures       int64
	BodyFaults     int64
	SuccessLatency map[string]time.Duration
}

// Adapter integrates proxypool/v2 into transport.Transport as a transport.ProxyProvider.
type Adapter struct {
	pool         *pool.ProxyPool
	router       *pool.ProxyRouter
	roundTripper http.RoundTripper

	attempts   atomic.Int64
	successes  atomic.Int64
	failures   atomic.Int64
	bodyFaults atomic.Int64

	latencyMutex   sync.Mutex
	successLatency map[string]time.Duration
}

// New constructs a transport.ProxyProvider backed by options.Backend or options.Pool.
func New(options Options) (*Adapter, error) {
	backend := options.Backend
	if backend == nil && options.Pool != nil {
		backend = options.Pool.AsBackend()
	}
	if backend == nil {
		return nil, media.New(media.ErrInvalidInput, "proxypool", "", "proxypool adapter requires a non-nil Pool or Backend")
	}

	fallback := options.Fallback
	if fallback == "" {
		fallback = pool.FallbackFail
	}
	maxAttempts := options.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = defaultMaxAttempts
	}
	stickyTTL := options.StickyTTL
	if stickyTTL <= 0 {
		stickyTTL = defaultStickyTTL
	}

	router := pool.NewRouter(backend)
	adapter := &Adapter{
		pool:           options.Pool,
		router:         router,
		successLatency: make(map[string]time.Duration),
	}

	countriesCopy := append([]string(nil), options.Countries...)
	policyFunc := options.Policy
	if policyFunc == nil {
		policyFunc = func(request *http.Request) (pool.RoutePolicy, error) {
			stickyKey := strings.ToLower(request.URL.Hostname())
			if options.SessionID != "" {
				stickyKey = options.SessionID + ":" + stickyKey
			}
			return pool.RoutePolicy{
				Countries:      countriesCopy,
				Fallback:       fallback,
				MaxAttempts:    maxAttempts,
				DialTimeout:    options.DialTimeout,
				RequireTimeout: options.RequireTimeout,
				StickyKey:      stickyKey,
				StickyTTL:      stickyTTL,
				Guard:          options.Guard,
			}, nil
		}
	}

	userObserver := options.Observer
	observer := &pool.RouteObserver{
		OnAttempt: func(proxyURL string, attempt int) {
			adapter.attempts.Add(1)
			if userObserver != nil && userObserver.OnAttempt != nil {
				userObserver.OnAttempt(transport.RedactProxyURL(proxyURL), attempt)
			}
		},
		OnSuccess: func(proxyURL string, direct bool, latency time.Duration) {
			adapter.successes.Add(1)
			if proxyURL != "" {
				redacted := transport.RedactProxyURL(proxyURL)
				adapter.latencyMutex.Lock()
				adapter.successLatency[redacted] = latency
				adapter.latencyMutex.Unlock()
			}
			if userObserver != nil && userObserver.OnSuccess != nil {
				userObserver.OnSuccess(transport.RedactProxyURL(proxyURL), direct, latency)
			}
		},
		OnFailure: func(proxyURL string, direct bool, reason pool.FailReason, fatal bool, err error) {
			adapter.failures.Add(1)
			if userObserver != nil && userObserver.OnFailure != nil {
				userObserver.OnFailure(transport.RedactProxyURL(proxyURL), direct, reason, fatal, err)
			}
		},
		OnBodyFault: func(proxyURL string, reason pool.FailReason, err error) {
			adapter.bodyFaults.Add(1)
			if userObserver != nil && userObserver.OnBodyFault != nil {
				userObserver.OnBodyFault(transport.RedactProxyURL(proxyURL), reason, err)
			}
		},
	}

	adapter.roundTripper = router.Transport(policyFunc, &pool.TransportOptions{
		Observer:        observer,
		DirectTransport: options.DirectTransport,
	})
	return adapter, nil
}

// RoundTripper returns the proxypool-backed http.RoundTripper.
func (adapter *Adapter) RoundTripper() http.RoundTripper {
	return adapter.roundTripper
}

// Router exposes the underlying *proxypool.ProxyRouter for callers needing DialContext or ServeConn.
func (adapter *Adapter) Router() *pool.ProxyRouter {
	return adapter.router
}

// Close releases all idle proxy transports held by the router.
func (adapter *Adapter) Close() error {
	if adapter.router != nil {
		adapter.router.Close()
	}
	return nil
}

// MarkDead reports an upstream-observed fatal proxy fault orthogonally to probe scoring.
func (adapter *Adapter) MarkDead(proxyURL, reason string) bool {
	if adapter.pool == nil || proxyURL == "" {
		return false
	}
	return adapter.pool.MarkDead(proxyURL, reason)
}

// Suspect queues an immediate recheck for proxyURL after a transient fault.
func (adapter *Adapter) Suspect(proxyURL string, reason pool.FailReason) bool {
	if adapter.pool == nil || proxyURL == "" {
		return false
	}
	return adapter.pool.Suspect(proxyURL, reason)
}

// Stats returns a snapshot of adapter telemetry with redacted proxy URLs.
func (adapter *Adapter) Stats() Stats {
	adapter.latencyMutex.Lock()
	latencyCopy := make(map[string]time.Duration, len(adapter.successLatency))
	for key, value := range adapter.successLatency {
		latencyCopy[key] = value
	}
	adapter.latencyMutex.Unlock()

	return Stats{
		Attempts:       adapter.attempts.Load(),
		Successes:      adapter.successes.Load(),
		Failures:       adapter.failures.Load(),
		BodyFaults:     adapter.bodyFaults.Load(),
		SuccessLatency: latencyCopy,
	}
}

// StaticProxyTransport reuses proxypool.TransportFor for a single static proxy URL
// supporting http, https, socks4/socks4a, and socks5.
func StaticProxyTransport(proxyURL string, timeout time.Duration) (*http.Transport, error) {
	httpTransport, err := pool.TransportFor(proxyURL, timeout)
	if err != nil {
		return nil, media.Wrap(media.ErrInvalidInput, "proxypool", transport.RedactProxyURL(proxyURL), "invalid static proxy URL", err)
	}
	return httpTransport, nil
}
