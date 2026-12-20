package transport

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/TheSlopMachine/yt-dlu/cache"
	"github.com/TheSlopMachine/yt-dlu/media"
)

const (
	defaultDialTimeout           = 10 * time.Second
	defaultTLSHandshakeTimeout   = 10 * time.Second
	defaultResponseHeaderTimeout = 20 * time.Second
	defaultMaxIdleConns          = 128
	defaultMaxIdleConnsPerHost   = 16
	defaultIdleConnTimeout       = 90 * time.Second
	defaultMaxRedirects          = 10
)

// Doer executes a single HTTP request and returns the response.
// Callers own closing response.Body when error is nil.
type Doer interface {
	Do(request *http.Request) (*http.Response, error)
}

// DoerFunc adapts a function to the Doer interface.
type DoerFunc func(request *http.Request) (*http.Response, error)

// Do calls the wrapped function.
func (function DoerFunc) Do(request *http.Request) (*http.Response, error) {
	return function(request)
}

// Middleware wraps a Doer to add one policy or behavior.
type Middleware func(next Doer) Doer

// Chain wraps base with middlewares from outermost (index 0) to innermost.
func Chain(base Doer, middlewares ...Middleware) Doer {
	wrapped := base
	for index := len(middlewares) - 1; index >= 0; index-- {
		if middlewares[index] != nil {
			wrapped = middlewares[index](wrapped)
		}
	}
	return wrapped
}

// Transport is the configured HTTP client surface passed to extractors and downloaders.
type Transport interface {
	Doer
	DoSpec(ctx context.Context, specification media.RequestSpec) (*http.Response, error)
	CookieJar() CookieJar
	CloseIdleConnections()
}

// ClientProfile identifies a browser or client fingerprint preset.
// Empty fields act as wildcards.
type ClientProfile struct {
	Client    string
	Version   string
	OS        string
	OSVersion string
	Headers   []media.Header
	Required  bool
}

// ImpersonationAdapter executes HTTP requests using a specific TLS/H2/H3 stack.
type ImpersonationAdapter interface {
	Name() string
	Supports(profile ClientProfile) bool
	Do(request *http.Request, profile ClientProfile) (*http.Response, error)
	CloseIdleConnections()
}

// LogEntry carries redacted request metadata emitted by logging middleware.
type LogEntry struct {
	Method     string
	URL        string
	Host       string
	StatusCode int
	Duration   time.Duration
	BytesHint  int64
	Attempt    int
	Error      string
}

// Logger receives structured, redacted transport log entries.
type Logger func(entry LogEntry)

// Options configures a new Transport instance.
type Options struct {
	Base                  *http.Transport
	Proxy                 ProxyProvider
	Impersonation         ImpersonationAdapter
	Profile               ClientProfile
	Profiles              map[string]ClientProfile
	CookieJar             CookieJar
	AuthProviders         []AuthProvider
	Cache                 cache.Store
	CacheMaxBodyBytes     int64
	CacheTimeToLive       time.Duration
	Retry                 *RetryPolicy
	Redirect              *RedirectPolicy
	CircuitBreaker        *CircuitBreakerPolicy
	RateLimit             *RateLimitPolicy
	MaxResponseBodyBytes  int64
	Logger                Logger
	InsecureSkipTLSVerify bool
	UseEnvironmentProxy   bool
	ExtraMiddleware       []Middleware
	Now                   func() time.Time
}

type clientTransport struct {
	doer          Doer
	base          *http.Transport
	proxy         ProxyProvider
	impersonation ImpersonationAdapter
	cookieJar     CookieJar
	profiles      map[string]ClientProfile
}

type profileContextKey struct{}

// WithRequestProfile attaches a per-request ClientProfile to ctx.
func WithRequestProfile(ctx context.Context, profile ClientProfile) context.Context {
	return context.WithValue(ctx, profileContextKey{}, profile)
}

func requestProfileFromContext(ctx context.Context) (ClientProfile, bool) {
	if ctx == nil {
		return ClientProfile{}, false
	}
	profile, ok := ctx.Value(profileContextKey{}).(ClientProfile)
	return profile, ok
}

// WithEnvironmentProxy opts a Transport into honoring HTTP_PROXY/HTTPS_PROXY/NO_PROXY.
// By default, library Transports keep Proxy nil to avoid implicit environment leakage.
func WithEnvironmentProxy(enabled bool) func(*Options) {
	return func(options *Options) {
		options.UseEnvironmentProxy = enabled
	}
}

// DefaultHTTPTransport returns a pure-Go *http.Transport with safe streaming defaults.
// Proxy is nil so library callers never inherit environment proxy variables implicitly.
func DefaultHTTPTransport(insecureSkipTLSVerify bool) *http.Transport {
	return &http.Transport{
		Proxy: nil,
		DialContext: (&net.Dialer{
			Timeout:   defaultDialTimeout,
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
}

// New constructs an isolated Transport with the deterministic 10-stage middleware stack.
func New(options Options) (Transport, error) {
	nowFunction := options.Now
	if nowFunction == nil {
		nowFunction = time.Now
	}

	cookieJar := options.CookieJar
	if cookieJar == nil {
		cookieJar = NewMemoryCookieJar()
	}

	baseTransport := options.Base
	if baseTransport == nil {
		baseTransport = DefaultHTTPTransport(options.InsecureSkipTLSVerify)
		if options.UseEnvironmentProxy {
			baseTransport.Proxy = http.ProxyFromEnvironment
		}
	}

	var roundTripper http.RoundTripper = baseTransport
	if options.Proxy != nil {
		roundTripper = options.Proxy.RoundTripper()
	}

	baseDoer := newBaseDoer(roundTripper, options.Impersonation, options.Profile)

	redirectPolicy := DefaultRedirectPolicy()
	if options.Redirect != nil {
		redirectPolicy = *options.Redirect
	}

	retryPolicy := DefaultRetryPolicy()
	if options.Retry != nil {
		retryPolicy = *options.Retry
	}

	middlewares := make([]Middleware, 0, 12+len(options.ExtraMiddleware))
	if options.Logger != nil {
		middlewares = append(middlewares, WithRedactedLogging(options.Logger, nowFunction))
	}
	if len(options.AuthProviders) > 0 {
		middlewares = append(middlewares, WithAuth(options.AuthProviders...))
	}
	middlewares = append(middlewares, WithRetry(retryPolicy, nowFunction))
	if options.Cache != nil {
		maxBytes := options.CacheMaxBodyBytes
		if maxBytes <= 0 {
			maxBytes = defaultCacheMaxBodyBytes
		}
		timeToLive := options.CacheTimeToLive
		if timeToLive <= 0 {
			timeToLive = defaultCacheTimeToLive
		}
		middlewares = append(middlewares, WithConditionalCache(options.Cache, maxBytes, timeToLive, nowFunction))
	}
	middlewares = append(middlewares, WithRedirectPolicy(redirectPolicy))
	if len(options.Profile.Headers) > 0 || options.Profile.Client != "" {
		middlewares = append(middlewares, WithClientProfile(options.Profile))
	}
	middlewares = append(middlewares, WithCookieJar(cookieJar))
	if options.CircuitBreaker != nil {
		middlewares = append(middlewares, WithCircuitBreaker(*options.CircuitBreaker, nowFunction))
	}
	if options.RateLimit != nil {
		middlewares = append(middlewares, WithRateLimiter(*options.RateLimit, nowFunction))
	}
	if options.MaxResponseBodyBytes > 0 {
		middlewares = append(middlewares, WithResponseSizeLimit(options.MaxResponseBodyBytes))
	}
	middlewares = append(middlewares, options.ExtraMiddleware...)

	profilesCopy := make(map[string]ClientProfile, len(options.Profiles))
	for name, profile := range options.Profiles {
		profilesCopy[strings.ToLower(name)] = profile
	}

	return &clientTransport{
		doer:          Chain(baseDoer, middlewares...),
		base:          baseTransport,
		proxy:         options.Proxy,
		impersonation: options.Impersonation,
		cookieJar:     cookieJar,
		profiles:      profilesCopy,
	}, nil
}

func newBaseDoer(roundTripper http.RoundTripper, adapter ImpersonationAdapter, defaultProfile ClientProfile) Doer {
	return DoerFunc(func(request *http.Request) (*http.Response, error) {
		if request == nil || request.URL == nil {
			return nil, media.New(media.ErrInvalidInput, "transport", "", "request or request URL is nil")
		}

		profile := defaultProfile
		if override, ok := requestProfileFromContext(request.Context()); ok {
			profile = override
		}

		if profile.Client != "" {
			if adapter != nil && adapter.Supports(profile) {
				response, err := adapter.Do(request, profile)
				if err != nil {
					return nil, classifyTransportError(request.URL.String(), err)
				}
				return response, nil
			}
			if profile.Required {
				failure := media.New(
					media.ErrUnsupported,
					"transport",
					request.URL.String(),
					fmt.Sprintf("required client profile %q is not supported by any registered adapter", profile.Client),
				)
				failure.Hint = "Register a compatible ImpersonationAdapter or clear ClientProfile.Required."
				return nil, failure
			}
		}

		response, err := roundTripper.RoundTrip(request)
		if err != nil {
			return nil, classifyTransportError(request.URL.String(), err)
		}
		return response, nil
	})
}

func (client *clientTransport) Do(request *http.Request) (*http.Response, error) {
	return client.doer.Do(request)
}

func (client *clientTransport) DoSpec(ctx context.Context, specification media.RequestSpec) (*http.Response, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	parsedURL, err := url.Parse(specification.URL)
	if err != nil || parsedURL.Scheme == "" || parsedURL.Host == "" {
		return nil, media.Wrap(media.ErrInvalidInput, "transport", specification.URL, "invalid request URL", err)
	}

	method := specification.Method
	if method == "" {
		method = http.MethodGet
	}

	var bodyReader io.Reader
	if len(specification.Body) > 0 {
		bodyReader = bytes.NewReader(specification.Body)
	}

	request, err := http.NewRequestWithContext(ctx, method, parsedURL.String(), bodyReader)
	if err != nil {
		return nil, media.Wrap(media.ErrInvalidInput, "transport", specification.URL, "failed to construct HTTP request", err)
	}
	if len(specification.Body) > 0 {
		snapshot := bytes.Clone(specification.Body)
		request.GetBody = func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(snapshot)), nil
		}
	}

	for _, header := range specification.Headers {
		request.Header.Add(header.Name, header.Value)
	}
	if specification.FollowRedirects != nil && !*specification.FollowRedirects {
		request = request.WithContext(withDisableRedirects(request.Context()))
	}
	if specification.Profile != "" {
		if profile, ok := client.profiles[strings.ToLower(specification.Profile)]; ok {
			request = request.WithContext(WithRequestProfile(request.Context(), profile))
		} else {
			request = request.WithContext(WithRequestProfile(request.Context(), ClientProfile{
				Client: specification.Profile,
			}))
		}
	}

	return client.doer.Do(request)
}

func (client *clientTransport) CookieJar() CookieJar {
	return client.cookieJar
}

func (client *clientTransport) CloseIdleConnections() {
	if client.base != nil {
		client.base.CloseIdleConnections()
	}
	if client.impersonation != nil {
		client.impersonation.CloseIdleConnections()
	}
	if client.proxy != nil {
		_ = client.proxy.Close()
	}
}

func classifyTransportError(rawURL string, err error) error {
	var mediaError *media.Error
	if errors.As(err, &mediaError) {
		return err
	}
	if errors.Is(err, context.Canceled) {
		return media.Wrap(media.ErrCanceled, "transport", rawURL, "request canceled", err)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		failure := media.Wrap(media.ErrProtocol, "transport", rawURL, "request deadline exceeded", err)
		failure.Retryable = true
		return failure
	}
	var netError net.Error
	if errors.As(err, &netError) && netError.Timeout() {
		failure := media.Wrap(media.ErrProtocol, "transport", rawURL, "network timeout", err)
		failure.Retryable = true
		return failure
	}
	failure := media.Wrap(media.ErrProtocol, "transport", rawURL, "HTTP transport failure", err)
	failure.Retryable = true
	return failure
}
