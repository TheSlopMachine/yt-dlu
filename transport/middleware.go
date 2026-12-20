package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/TheSlopMachine/yt-dlu/cache"
	"github.com/TheSlopMachine/yt-dlu/media"
)

const (
	defaultCacheMaxBodyBytes = 1 << 20 // 1 MiB
	defaultCacheTimeToLive   = 5 * time.Minute
	maxDrainBodyBytes        = 4096
)

type disableRedirectsKey struct{}

func withDisableRedirects(ctx context.Context) context.Context {
	return context.WithValue(ctx, disableRedirectsKey{}, true)
}

func redirectsDisabled(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	disabled, _ := ctx.Value(disableRedirectsKey{}).(bool)
	return disabled
}

type attemptContextKey struct{}

func withAttempt(ctx context.Context, attempt int) context.Context {
	return context.WithValue(ctx, attemptContextKey{}, attempt)
}

func attemptFromContext(ctx context.Context) int {
	if ctx == nil {
		return 1
	}
	attempt, ok := ctx.Value(attemptContextKey{}).(int)
	if !ok || attempt <= 0 {
		return 1
	}
	return attempt
}

// WithRedactedLogging logs request outcomes without leaking secrets or tokens.
func WithRedactedLogging(logger Logger, nowFunction func() time.Time) Middleware {
	if nowFunction == nil {
		nowFunction = time.Now
	}
	return func(next Doer) Doer {
		return DoerFunc(func(request *http.Request) (*http.Response, error) {
			startedAt := nowFunction()
			response, err := next.Do(request)
			entry := LogEntry{
				Method:   request.Method,
				URL:      RedactURL(request.URL.String()),
				Host:     request.URL.Hostname(),
				Duration: nowFunction().Sub(startedAt),
				Attempt:  attemptFromContext(request.Context()),
			}
			if response != nil {
				entry.StatusCode = response.StatusCode
				entry.BytesHint = response.ContentLength
			}
			if err != nil {
				entry.Error = RedactURL(err.Error())
			}
			logger(entry)
			return response, err
		})
	}
}

// WithAuth injects host-scoped credentials from providers and retries once on 401 refresh.
func WithAuth(providers ...AuthProvider) Middleware {
	copied := append([]AuthProvider(nil), providers...)
	return func(next Doer) Doer {
		return DoerFunc(func(request *http.Request) (*http.Response, error) {
			attachedProvider, err := applyAuth(request, copied, false)
			if err != nil {
				return nil, err
			}
			response, err := next.Do(request)
			if err != nil {
				return nil, err
			}
			if response.StatusCode != http.StatusUnauthorized || attachedProvider == nil {
				return response, nil
			}
			if !canReplayBody(request) {
				return response, nil
			}
			refreshed, ok, refreshErr := attachedProvider.Provide(request.Context(), AuthRequest{
				URL:            request.URL,
				IsRetryRefresh: true,
			})
			if refreshErr != nil || !ok {
				return response, nil
			}
			drainAndClose(response.Body)
			retryRequest, cloneErr := cloneRequestForRetry(request)
			if cloneErr != nil {
				return nil, cloneErr
			}
			attachAuthResult(retryRequest, refreshed)
			return next.Do(retryRequest)
		})
	}
}

func applyAuth(request *http.Request, providers []AuthProvider, isRetry bool) (AuthProvider, error) {
	for _, provider := range providers {
		if provider == nil {
			continue
		}
		result, ok, err := provider.Provide(request.Context(), AuthRequest{
			URL:            request.URL,
			IsRetryRefresh: isRetry,
		})
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		if result.AllowedHost != "" && !strings.EqualFold(result.AllowedHost, request.URL.Hostname()) {
			continue
		}
		attachAuthResult(request, result)
		return provider, nil
	}
	return nil, nil
}

func attachAuthResult(request *http.Request, result AuthResult) {
	for _, header := range result.Headers {
		request.Header.Set(header.Name, header.Value)
	}
	for _, cookie := range result.Cookies {
		request.AddCookie(&http.Cookie{
			Name:  cookie.Name,
			Value: cookie.Value,
		})
	}
}

// RetryPolicy controls exponential backoff with full jitter and Retry-After caps.
type RetryPolicy struct {
	MaxAttempts   int
	BaseDelay     time.Duration
	MaxDelay      time.Duration
	MaxRetryAfter time.Duration
	Sleep         func(ctx context.Context, delay time.Duration) error
}

// DefaultRetryPolicy returns conservative retry defaults for idempotent requests.
func DefaultRetryPolicy() RetryPolicy {
	return RetryPolicy{
		MaxAttempts:   3,
		BaseDelay:     200 * time.Millisecond,
		MaxDelay:      5 * time.Second,
		MaxRetryAfter: 60 * time.Second,
		Sleep:         sleepWithContext,
	}
}

// WithRetry retries transient network errors, 408, 429, and 5xx responses with jitter.
func WithRetry(policy RetryPolicy, nowFunction func() time.Time) Middleware {
	if policy.MaxAttempts <= 0 {
		policy.MaxAttempts = 1
	}
	if policy.BaseDelay <= 0 {
		policy.BaseDelay = 200 * time.Millisecond
	}
	if policy.MaxDelay <= 0 {
		policy.MaxDelay = 5 * time.Second
	}
	if policy.MaxRetryAfter <= 0 {
		policy.MaxRetryAfter = 60 * time.Second
	}
	if policy.Sleep == nil {
		policy.Sleep = sleepWithContext
	}
	if nowFunction == nil {
		nowFunction = time.Now
	}

	return func(next Doer) Doer {
		return DoerFunc(func(request *http.Request) (*http.Response, error) {
			if !isRetryableMethod(request.Method) && !canReplayBody(request) {
				return next.Do(request)
			}

			var lastError error
			for attempt := 0; attempt < policy.MaxAttempts; attempt++ {
				attemptRequest := request
				if attempt > 0 {
					cloned, err := cloneRequestForRetry(request)
					if err != nil {
						return nil, err
					}
					attemptRequest = cloned
				}
				attemptRequest = attemptRequest.WithContext(withAttempt(attemptRequest.Context(), attempt+1))

				response, err := next.Do(attemptRequest)
				if err == nil {
					if !isRetryableStatus(response.StatusCode) {
						return response, nil
					}
					retryAfter, hasRetryAfter := parseRetryAfter(response.Header.Get("Retry-After"), nowFunction())
					if hasRetryAfter && retryAfter > policy.MaxRetryAfter {
						status := response.StatusCode
						drainAndClose(response.Body)
						failure := media.New(media.ErrRateLimited, "transport", request.URL.String(), "server requested retry delay exceeding configured limit")
						failure.Retryable = true
						failure.HTTPStatus = status
						failure.RetryAfter = retryAfter
						return nil, failure
					}
					if attempt == policy.MaxAttempts-1 {
						if response.StatusCode == http.StatusTooManyRequests {
							drainAndClose(response.Body)
							failure := media.New(media.ErrRateLimited, "transport", request.URL.String(), "rate limit retry budget exhausted")
							failure.Retryable = true
							failure.HTTPStatus = http.StatusTooManyRequests
							failure.RetryAfter = retryAfter
							return nil, failure
						}
						return response, nil
					}
					drainAndClose(response.Body)
					wait := backoffDelay(attempt, policy.BaseDelay, policy.MaxDelay)
					if hasRetryAfter && retryAfter > wait {
						wait = retryAfter
					}
					if sleepErr := policy.Sleep(request.Context(), wait); sleepErr != nil {
						return nil, media.Wrap(media.ErrCanceled, "transport", request.URL.String(), "retry wait canceled", sleepErr)
					}
					continue
				}

				if !isRetryableError(err) || attempt == policy.MaxAttempts-1 {
					return nil, err
				}
				lastError = err
				wait := backoffDelay(attempt, policy.BaseDelay, policy.MaxDelay)
				if sleepErr := policy.Sleep(request.Context(), wait); sleepErr != nil {
					return nil, media.Wrap(media.ErrCanceled, "transport", request.URL.String(), "retry wait canceled", sleepErr)
				}
			}
			return nil, lastError
		})
	}
}

func isRetryableMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodPut, http.MethodDelete:
		return true
	default:
		return false
	}
}

func isRetryableStatus(status int) bool {
	switch status {
	case http.StatusRequestTimeout, http.StatusTooManyRequests,
		http.StatusInternalServerError, http.StatusBadGateway,
		http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

func isRetryableError(err error) bool {
	if errors.Is(err, context.Canceled) {
		return false
	}
	var mediaError *media.Error
	if errors.As(err, &mediaError) {
		return mediaError.Retryable
	}
	return false
}

func backoffDelay(attempt int, baseDelay, maxDelay time.Duration) time.Duration {
	ceiling := float64(baseDelay) * math.Pow(2, float64(attempt))
	if ceiling > float64(maxDelay) {
		ceiling = float64(maxDelay)
	}
	if ceiling <= 0 {
		return 0
	}
	return time.Duration(rand.Int64N(int64(ceiling) + 1))
}

func parseRetryAfter(value string, now time.Time) (time.Duration, bool) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return 0, false
	}
	if seconds, err := strconv.Atoi(trimmed); err == nil {
		if seconds < 0 {
			seconds = 0
		}
		return time.Duration(seconds) * time.Second, true
	}
	parsedTime, err := http.ParseTime(trimmed)
	if err != nil {
		return 0, false
	}
	delay := parsedTime.Sub(now)
	if delay < 0 {
		delay = 0
	}
	return delay, true
}

func sleepWithContext(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func canReplayBody(request *http.Request) bool {
	return request.Body == nil || request.Body == http.NoBody || request.GetBody != nil
}

func cloneRequestForRetry(request *http.Request) (*http.Request, error) {
	cloned := request.Clone(request.Context())
	if request.GetBody != nil {
		body, err := request.GetBody()
		if err != nil {
			return nil, media.Wrap(media.ErrProtocol, "transport", request.URL.String(), "failed to replay request body", err)
		}
		cloned.Body = body
	}
	return cloned, nil
}

func drainAndClose(body io.ReadCloser) {
	if body == nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(body, maxDrainBodyBytes))
	_ = body.Close()
}

type cachedHTTPResponse struct {
	StatusCode   int         `json:"status_code"`
	Status       string      `json:"status"`
	Header       http.Header `json:"header"`
	ETag         string      `json:"etag,omitempty"`
	LastModified string      `json:"last_modified,omitempty"`
	Body         []byte      `json:"body"`
}

// WithConditionalCache performs ETag and Last-Modified revalidation using store.
// Media byte-range requests and non-storable/authenticated responses bypass the cache.
func WithConditionalCache(store cache.Store, maxBodyBytes int64, timeToLive time.Duration, nowFunction func() time.Time) Middleware {
	if maxBodyBytes <= 0 {
		maxBodyBytes = defaultCacheMaxBodyBytes
	}
	if timeToLive <= 0 {
		timeToLive = defaultCacheTimeToLive
	}
	if nowFunction == nil {
		nowFunction = time.Now
	}
	return func(next Doer) Doer {
		return DoerFunc(func(request *http.Request) (*http.Response, error) {
			if request.Method != http.MethodGet ||
				request.Header.Get("Range") != "" ||
				request.Header.Get("Authorization") != "" {
				return next.Do(request)
			}

			cacheKey := "http:" + request.URL.String()
			var cached cachedHTTPResponse
			hasCached := false
			if entry, ok := store.Get(cacheKey); ok {
				if err := json.Unmarshal(entry.Value, &cached); err == nil {
					hasCached = true
					if cached.ETag != "" && request.Header.Get("If-None-Match") == "" {
						request.Header.Set("If-None-Match", cached.ETag)
					}
					if cached.LastModified != "" && request.Header.Get("If-Modified-Since") == "" {
						request.Header.Set("If-Modified-Since", cached.LastModified)
					}
				}
			}

			response, err := next.Do(request)
			if err != nil {
				return nil, err
			}

			if response.StatusCode == http.StatusNotModified && hasCached {
				drainAndClose(response.Body)
				return &http.Response{
					Status:        cached.Status,
					StatusCode:    cached.StatusCode,
					Header:        cached.Header.Clone(),
					Body:          io.NopCloser(bytes.NewReader(cached.Body)),
					ContentLength: int64(len(cached.Body)),
					Request:       request,
				}, nil
			}

			if response.StatusCode != http.StatusOK || !isCacheableResponse(response) {
				return response, nil
			}
			if response.ContentLength > maxBodyBytes {
				return response, nil
			}

			originalBody := response.Body
			bodyBytes, readErr := io.ReadAll(io.LimitReader(originalBody, maxBodyBytes+1))
			if readErr != nil {
				_ = originalBody.Close()
				return nil, classifyTransportError(request.URL.String(), readErr)
			}
			if int64(len(bodyBytes)) > maxBodyBytes {
				// Preserve unread bytes instead of truncating chunked responses larger than maxBodyBytes.
				response.Body = &multiReadCloser{
					Reader: io.MultiReader(bytes.NewReader(bodyBytes), originalBody),
					Closer: originalBody,
				}
				return response, nil
			}
			_ = originalBody.Close()
			response.Body = io.NopCloser(bytes.NewReader(bodyBytes))
			response.ContentLength = int64(len(bodyBytes))

			payload := cachedHTTPResponse{
				StatusCode:   response.StatusCode,
				Status:       response.Status,
				Header:       response.Header.Clone(),
				ETag:         response.Header.Get("ETag"),
				LastModified: response.Header.Get("Last-Modified"),
				Body:         bodyBytes,
			}
			if encoded, marshalErr := json.Marshal(payload); marshalErr == nil {
				now := nowFunction()
				store.Set(cacheKey, cache.Entry{
					Value:     encoded,
					ETag:      payload.ETag,
					StoredAt:  now,
					ExpiresAt: now.Add(timeToLive),
				})
			}
			return response, nil
		})
	}
}

type multiReadCloser struct {
	io.Reader
	io.Closer
}

func isCacheableResponse(response *http.Response) bool {
	if response.Header.Get("ETag") == "" && response.Header.Get("Last-Modified") == "" {
		return false
	}
	if len(response.Header.Values("Set-Cookie")) > 0 {
		return false
	}
	cacheControl := strings.ToLower(response.Header.Get("Cache-Control"))
	return !strings.Contains(cacheControl, "no-store")
}

// RedirectPolicy controls redirect following, header stripping, and downgrade protection.
type RedirectPolicy struct {
	MaxRedirects   int
	AllowDowngrade bool
	TargetGuard    func(target *url.URL) error
}

// DefaultRedirectPolicy returns safe redirect defaults.
func DefaultRedirectPolicy() RedirectPolicy {
	return RedirectPolicy{
		MaxRedirects:   defaultMaxRedirects,
		AllowDowngrade: false,
	}
}

// WithRedirectPolicy follows redirects manually inside the middleware stack so
// cross-origin credential stripping and cookie handling apply per hop.
func WithRedirectPolicy(policy RedirectPolicy) Middleware {
	maxRedirects := policy.MaxRedirects
	if maxRedirects <= 0 {
		maxRedirects = defaultMaxRedirects
	}
	return func(next Doer) Doer {
		return DoerFunc(func(request *http.Request) (*http.Response, error) {
			if policy.TargetGuard != nil {
				if err := policy.TargetGuard(request.URL); err != nil {
					return nil, media.Wrap(media.ErrInvalidInput, "transport", request.URL.String(), "target blocked by redirect guard", err)
				}
			}

			current := request
			for hop := 0; ; hop++ {
				response, err := next.Do(current)
				if err != nil {
					return nil, err
				}
				if !isRedirectStatus(response.StatusCode) || redirectsDisabled(request.Context()) {
					return response, nil
				}
				location := response.Header.Get("Location")
				if location == "" {
					return response, nil
				}
				if hop >= maxRedirects {
					drainAndClose(response.Body)
					return nil, media.New(media.ErrProtocol, "transport", current.URL.String(), fmt.Sprintf("exceeded maximum redirects (%d)", maxRedirects))
				}

				nextURL, parseErr := current.URL.Parse(location)
				if parseErr != nil {
					drainAndClose(response.Body)
					return nil, media.Wrap(media.ErrProtocol, "transport", current.URL.String(), "invalid redirect location", parseErr)
				}
				if !policy.AllowDowngrade &&
					strings.EqualFold(current.URL.Scheme, "https") &&
					strings.EqualFold(nextURL.Scheme, "http") {
					drainAndClose(response.Body)
					return nil, media.New(media.ErrProtocol, "transport", nextURL.String(), "blocked HTTPS to HTTP redirect downgrade")
				}
				if policy.TargetGuard != nil {
					if guardErr := policy.TargetGuard(nextURL); guardErr != nil {
						drainAndClose(response.Body)
						return nil, media.Wrap(media.ErrInvalidInput, "transport", nextURL.String(), "redirect target blocked by guard", guardErr)
					}
				}

				drainAndClose(response.Body)
				nextMethod := redirectMethod(current.Method, response.StatusCode)
				nextRequest := current.Clone(current.Context())
				nextRequest.Method = nextMethod
				nextRequest.URL = nextURL
				nextRequest.Host = nextURL.Host
				if nextMethod == http.MethodGet || nextMethod == http.MethodHead {
					nextRequest.Body = nil
					nextRequest.GetBody = nil
					nextRequest.ContentLength = 0
					nextRequest.Header.Del("Content-Length")
					nextRequest.Header.Del("Content-Type")
				} else if nextRequest.GetBody != nil {
					body, bodyErr := nextRequest.GetBody()
					if bodyErr != nil {
						return nil, media.Wrap(media.ErrProtocol, "transport", nextURL.String(), "failed to replay body on redirect", bodyErr)
					}
					nextRequest.Body = body
				}
				if !sameOrigin(current.URL, nextURL) {
					nextRequest.Header.Del("Authorization")
					nextRequest.Header.Del("Proxy-Authorization")
					nextRequest.Header.Del("Cookie")
				}
				nextRequest.Header.Set("Referer", stripFragment(current.URL))
				current = nextRequest
			}
		})
	}
}

func isRedirectStatus(status int) bool {
	switch status {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		return true
	default:
		return false
	}
}

func redirectMethod(method string, status int) string {
	if status == http.StatusTemporaryRedirect || status == http.StatusPermanentRedirect {
		return method
	}
	if method == http.MethodHead {
		return http.MethodHead
	}
	return http.MethodGet
}

func sameOrigin(left, right *url.URL) bool {
	return strings.EqualFold(left.Scheme, right.Scheme) &&
		strings.EqualFold(left.Host, right.Host)
}

func stripFragment(target *url.URL) string {
	copied := *target
	copied.Fragment = ""
	return copied.String()
}

// WithClientProfile applies default headers from profile without overriding request headers.
func WithClientProfile(profile ClientProfile) Middleware {
	headersCopy := append([]media.Header(nil), profile.Headers...)
	return func(next Doer) Doer {
		return DoerFunc(func(request *http.Request) (*http.Response, error) {
			for _, header := range headersCopy {
				if request.Header.Get(header.Name) == "" {
					request.Header.Set(header.Name, header.Value)
				}
			}
			return next.Do(request)
		})
	}
}

// WithCookieJar attaches matching cookies on request and persists Set-Cookie headers.
func WithCookieJar(jar CookieJar) Middleware {
	return func(next Doer) Doer {
		return DoerFunc(func(request *http.Request) (*http.Response, error) {
			if jar != nil && request.URL != nil {
				for _, cookie := range jar.Cookies(request.URL) {
					request.AddCookie(cookie)
				}
			}
			response, err := next.Do(request)
			if err != nil {
				return nil, err
			}
			if jar != nil && request.URL != nil {
				if setCookies := response.Cookies(); len(setCookies) > 0 {
					jar.SetCookies(request.URL, setCookies)
				}
			}
			return response, nil
		})
	}
}

// CircuitBreakerPolicy configures per-host failure isolation.
type CircuitBreakerPolicy struct {
	FailureThreshold int
	OpenDuration     time.Duration
}

type breakerState struct {
	consecutiveFailures int
	openUntil           time.Time
	halfOpen            bool
}

// WithCircuitBreaker trips per host after consecutive 5xx or transport failures.
func WithCircuitBreaker(policy CircuitBreakerPolicy, nowFunction func() time.Time) Middleware {
	threshold := policy.FailureThreshold
	if threshold <= 0 {
		threshold = 5
	}
	openDuration := policy.OpenDuration
	if openDuration <= 0 {
		openDuration = 30 * time.Second
	}
	if nowFunction == nil {
		nowFunction = time.Now
	}

	var mutex sync.Mutex
	states := make(map[string]*breakerState)

	return func(next Doer) Doer {
		return DoerFunc(func(request *http.Request) (*http.Response, error) {
			host := strings.ToLower(request.URL.Hostname())
			now := nowFunction()

			mutex.Lock()
			state := states[host]
			if state == nil {
				state = &breakerState{}
				states[host] = state
			}
			if !state.openUntil.IsZero() && now.Before(state.openUntil) {
				mutex.Unlock()
				failure := media.New(media.ErrExhausted, "transport", request.URL.String(), "circuit breaker open for host "+host)
				failure.Retryable = true
				return nil, failure
			}
			if !state.openUntil.IsZero() && !now.Before(state.openUntil) {
				state.openUntil = time.Time{}
				state.halfOpen = true
			}
			mutex.Unlock()

			response, err := next.Do(request)
			failed := err != nil || response.StatusCode >= http.StatusInternalServerError

			mutex.Lock()
			defer mutex.Unlock()
			if failed {
				state.consecutiveFailures++
				if state.halfOpen || state.consecutiveFailures >= threshold {
					state.openUntil = nowFunction().Add(openDuration)
					state.halfOpen = false
				}
			} else {
				state.consecutiveFailures = 0
				state.openUntil = time.Time{}
				state.halfOpen = false
			}
			return response, err
		})
	}
}

// RateLimitPolicy configures a per-host token bucket.
type RateLimitPolicy struct {
	RequestsPerSecond float64
	Burst             int
}

type tokenBucket struct {
	tokens       float64
	lastRefill   time.Time
	blockedUntil time.Time
}

// WithRateLimiter enforces per-host request pacing, honors Retry-After backoffs,
// and respects context cancellation.
func WithRateLimiter(policy RateLimitPolicy, nowFunction func() time.Time) Middleware {
	rate := policy.RequestsPerSecond
	burst := policy.Burst
	if burst <= 0 {
		burst = 1
	}
	if nowFunction == nil {
		nowFunction = time.Now
	}

	var mutex sync.Mutex
	buckets := make(map[string]*tokenBucket)

	return func(next Doer) Doer {
		return DoerFunc(func(request *http.Request) (*http.Response, error) {
			if rate <= 0 {
				return next.Do(request)
			}
			host := strings.ToLower(request.URL.Hostname())
			for {
				mutex.Lock()
				now := nowFunction()
				bucket := buckets[host]
				if bucket == nil {
					bucket = &tokenBucket{tokens: float64(burst), lastRefill: now}
					buckets[host] = bucket
				}
				if !bucket.blockedUntil.IsZero() && now.Before(bucket.blockedUntil) {
					waitDuration := bucket.blockedUntil.Sub(now)
					mutex.Unlock()
					if err := sleepWithContext(request.Context(), waitDuration); err != nil {
						return nil, media.Wrap(media.ErrCanceled, "transport", request.URL.String(), "rate limit retry-after wait canceled", err)
					}
					continue
				}
				elapsed := now.Sub(bucket.lastRefill).Seconds()
				if elapsed > 0 {
					bucket.tokens = math.Min(float64(burst), bucket.tokens+elapsed*rate)
					bucket.lastRefill = now
				}
				if bucket.tokens >= 1.0 {
					bucket.tokens -= 1.0
					mutex.Unlock()
					break
				}
				waitSeconds := (1.0 - bucket.tokens) / rate
				waitDuration := time.Duration(waitSeconds * float64(time.Second))
				if waitDuration < time.Millisecond {
					waitDuration = time.Millisecond
				}
				mutex.Unlock()

				if err := sleepWithContext(request.Context(), waitDuration); err != nil {
					return nil, media.Wrap(media.ErrCanceled, "transport", request.URL.String(), "rate limit wait canceled", err)
				}
			}

			response, err := next.Do(request)
			if err == nil && response != nil {
				if retryAfter, ok := parseRetryAfter(response.Header.Get("Retry-After"), nowFunction()); ok && retryAfter > 0 {
					mutex.Lock()
					if bucket := buckets[host]; bucket != nil {
						target := nowFunction().Add(retryAfter)
						if target.After(bucket.blockedUntil) {
							bucket.blockedUntil = target
						}
						bucket.tokens = 0
					}
					mutex.Unlock()
				}
			}
			return response, err
		})
	}
}

// WithResponseSizeLimit guards response bodies against unbounded reads.
func WithResponseSizeLimit(maxBytes int64) Middleware {
	return func(next Doer) Doer {
		return DoerFunc(func(request *http.Request) (*http.Response, error) {
			response, err := next.Do(request)
			if err != nil {
				return nil, err
			}
			if response.ContentLength > maxBytes {
				drainAndClose(response.Body)
				return nil, media.New(media.ErrProtocol, "transport", request.URL.String(), fmt.Sprintf("response body size %d exceeds limit %d", response.ContentLength, maxBytes))
			}
			response.Body = &limitedReadCloser{
				reader: response.Body,
				limit:  maxBytes,
				rawURL: request.URL.String(),
			}
			return response, nil
		})
	}
}

type limitedReadCloser struct {
	reader io.ReadCloser
	read   int64
	limit  int64
	rawURL string
}

func (limited *limitedReadCloser) Read(target []byte) (int, error) {
	remaining := limited.limit - limited.read
	if remaining < 0 {
		remaining = 0
	}
	if int64(len(target)) > remaining+1 {
		target = target[:remaining+1]
	}
	count, err := limited.reader.Read(target)
	limited.read += int64(count)
	if limited.read > limited.limit {
		return int(int64(count) - (limited.read - limited.limit)), media.New(
			media.ErrProtocol,
			"transport",
			limited.rawURL,
			fmt.Sprintf("response body exceeded limit %d bytes", limited.limit),
		)
	}
	return count, err
}

func (limited *limitedReadCloser) Close() error {
	return limited.reader.Close()
}
