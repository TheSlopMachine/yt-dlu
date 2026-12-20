package transport

import (
	"bufio"
	"context"
	"encoding/base64"
	"io"
	"net/url"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/TheSlopMachine/yt-dlu/media"
)

// AuthRequest carries the target URL and context for credential lookup.
type AuthRequest struct {
	URL            *url.URL
	Extractor      string
	Realm          string
	IsRetryRefresh bool
}

// AuthResult supplies headers or cookies to attach for a request.
type AuthResult struct {
	Headers     []media.Header
	Cookies     []CookieEntry
	AllowedHost string
	ExpiresAt   time.Time
}

// AuthProvider resolves credentials for outbound HTTP requests.
type AuthProvider interface {
	Name() string
	Provide(ctx context.Context, request AuthRequest) (AuthResult, bool, error)
}

func hostAllowed(targetHost string, allowedHosts []string) bool {
	if len(allowedHosts) == 0 {
		return false
	}
	normalizedTarget := strings.ToLower(targetHost)
	for _, allowed := range allowedHosts {
		candidate := strings.ToLower(strings.TrimPrefix(allowed, "."))
		if normalizedTarget == candidate || (strings.HasPrefix(allowed, ".") && strings.HasSuffix(normalizedTarget, "."+candidate)) {
			return true
		}
	}
	return false
}

// BearerAuthProvider attaches a bearer token only to explicitly allowed hosts.
type BearerAuthProvider struct {
	name         string
	token        string
	allowedHosts []string
}

// NewBearerAuthProvider constructs a host-scoped bearer token provider.
func NewBearerAuthProvider(name, token string, allowedHosts ...string) *BearerAuthProvider {
	return &BearerAuthProvider{
		name:         name,
		token:        token,
		allowedHosts: append([]string(nil), allowedHosts...),
	}
}

// Name returns the provider identifier.
func (provider *BearerAuthProvider) Name() string { return provider.name }

// Provide returns the Authorization header when the target host matches the allowlist.
func (provider *BearerAuthProvider) Provide(_ context.Context, request AuthRequest) (AuthResult, bool, error) {
	if request.URL == nil || provider.token == "" || !hostAllowed(request.URL.Hostname(), provider.allowedHosts) {
		return AuthResult{}, false, nil
	}
	return AuthResult{
		Headers:     []media.Header{{Name: "Authorization", Value: "Bearer " + provider.token}},
		AllowedHost: strings.ToLower(request.URL.Hostname()),
	}, true, nil
}

// String prevents accidental token leakage through fmt formatting.
func (provider *BearerAuthProvider) String() string {
	return "BearerAuthProvider(" + provider.name + ", [redacted])"
}

// BasicAuthProvider attaches HTTP Basic credentials only to explicitly allowed hosts.
type BasicAuthProvider struct {
	name         string
	username     string
	password     string
	allowedHosts []string
}

// NewBasicAuthProvider constructs a host-scoped HTTP Basic auth provider.
func NewBasicAuthProvider(name, username, password string, allowedHosts ...string) *BasicAuthProvider {
	return &BasicAuthProvider{
		name:         name,
		username:     username,
		password:     password,
		allowedHosts: append([]string(nil), allowedHosts...),
	}
}

// Name returns the provider identifier.
func (provider *BasicAuthProvider) Name() string { return provider.name }

// Provide returns the Basic Authorization header for matching hosts.
func (provider *BasicAuthProvider) Provide(_ context.Context, request AuthRequest) (AuthResult, bool, error) {
	if request.URL == nil || !hostAllowed(request.URL.Hostname(), provider.allowedHosts) {
		return AuthResult{}, false, nil
	}
	encoded := base64.StdEncoding.EncodeToString([]byte(provider.username + ":" + provider.password))
	return AuthResult{
		Headers:     []media.Header{{Name: "Authorization", Value: "Basic " + encoded}},
		AllowedHost: strings.ToLower(request.URL.Hostname()),
	}, true, nil
}

// String prevents accidental password leakage through fmt formatting.
func (provider *BasicAuthProvider) String() string {
	return "BasicAuthProvider(" + provider.name + ", [redacted])"
}

// CallbackAuthProvider delegates credential lookup to a caller-supplied function.
type CallbackAuthProvider struct {
	name     string
	callback func(ctx context.Context, request AuthRequest) (AuthResult, bool, error)
}

// NewCallbackAuthProvider wraps a callback function as an AuthProvider.
func NewCallbackAuthProvider(name string, callback func(ctx context.Context, request AuthRequest) (AuthResult, bool, error)) *CallbackAuthProvider {
	return &CallbackAuthProvider{name: name, callback: callback}
}

// Name returns the provider identifier.
func (provider *CallbackAuthProvider) Name() string { return provider.name }

// Provide invokes the configured callback.
func (provider *CallbackAuthProvider) Provide(ctx context.Context, request AuthRequest) (AuthResult, bool, error) {
	if provider.callback == nil {
		return AuthResult{}, false, nil
	}
	return provider.callback(ctx, request)
}

type netrcEntry struct {
	login    string
	password string
}

// NetrcAuthProvider supplies exact-host Basic credentials from a .netrc file.
type NetrcAuthProvider struct {
	entries map[string]netrcEntry
}

// LoadNetrcFile reads a .netrc file and rejects world-readable files on Unix.
func LoadNetrcFile(filePath string) (*NetrcAuthProvider, error) {
	info, err := os.Stat(filePath)
	if err != nil {
		return nil, media.Wrap(media.ErrAuthRequired, "transport", "", "failed to stat netrc file", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		failure := media.New(media.ErrAuthRequired, "transport", "", "netrc file permissions are too open")
		failure.Hint = "Run chmod 600 on the netrc file before using it."
		return nil, failure
	}
	file, err := os.Open(filePath)
	if err != nil {
		return nil, media.Wrap(media.ErrAuthRequired, "transport", "", "failed to open netrc file", err)
	}
	defer func() { _ = file.Close() }()
	return ParseNetrc(file)
}

// ParseNetrc parses machine/login/password entries from reader.
func ParseNetrc(reader io.Reader) (*NetrcAuthProvider, error) {
	entries := make(map[string]netrcEntry)
	scanner := bufio.NewScanner(reader)
	var currentMachine string
	var currentEntry netrcEntry

	flush := func() {
		if currentMachine != "" && currentEntry.login != "" {
			entries[strings.ToLower(currentMachine)] = currentEntry
		}
		currentMachine = ""
		currentEntry = netrcEntry{}
	}

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		tokens := strings.Fields(line)
		for index := 0; index < len(tokens); index++ {
			switch tokens[index] {
			case "machine":
				flush()
				if index+1 < len(tokens) {
					currentMachine = tokens[index+1]
					index++
				}
			case "login":
				if index+1 < len(tokens) {
					currentEntry.login = tokens[index+1]
					index++
				}
			case "password":
				if index+1 < len(tokens) {
					currentEntry.password = tokens[index+1]
					index++
				}
			case "default":
				// Ignore wildcard default entries to keep credentials host-scoped.
				flush()
			}
		}
	}
	flush()
	if err := scanner.Err(); err != nil {
		return nil, media.Wrap(media.ErrInvalidInput, "transport", "", "failed to parse netrc", err)
	}
	return &NetrcAuthProvider{entries: entries}, nil
}

// Name returns the provider identifier.
func (provider *NetrcAuthProvider) Name() string { return "netrc" }

// Provide returns Basic credentials for exact host matches only.
func (provider *NetrcAuthProvider) Provide(_ context.Context, request AuthRequest) (AuthResult, bool, error) {
	if request.URL == nil {
		return AuthResult{}, false, nil
	}
	host := strings.ToLower(request.URL.Hostname())
	entry, ok := provider.entries[host]
	if !ok {
		return AuthResult{}, false, nil
	}
	encoded := base64.StdEncoding.EncodeToString([]byte(entry.login + ":" + entry.password))
	return AuthResult{
		Headers:     []media.Header{{Name: "Authorization", Value: "Basic " + encoded}},
		AllowedHost: host,
	}, true, nil
}

// String prevents credential leakage through fmt formatting.
func (provider *NetrcAuthProvider) String() string { return "NetrcAuthProvider([redacted])" }

// RefreshingAuthProvider wraps a token refresh function with a mutex so concurrent
// 401 responses trigger only one refresh operation.
type RefreshingAuthProvider struct {
	name         string
	allowedHosts []string
	refresh      func(ctx context.Context) (AuthResult, error)
	now          func() time.Time

	mutex  sync.Mutex
	cached AuthResult
	valid  bool
}

// NewRefreshingAuthProvider creates a single-flight refreshing credential provider.
func NewRefreshingAuthProvider(
	name string,
	allowedHosts []string,
	refresh func(ctx context.Context) (AuthResult, error),
) *RefreshingAuthProvider {
	return &RefreshingAuthProvider{
		name:         name,
		allowedHosts: append([]string(nil), allowedHosts...),
		refresh:      refresh,
		now:          time.Now,
	}
}

// Name returns the provider identifier.
func (provider *RefreshingAuthProvider) Name() string { return provider.name }

// Provide supplies cached credentials or refreshes under lock when expired or requested.
func (provider *RefreshingAuthProvider) Provide(ctx context.Context, request AuthRequest) (AuthResult, bool, error) {
	if request.URL == nil || !hostAllowed(request.URL.Hostname(), provider.allowedHosts) {
		return AuthResult{}, false, nil
	}
	provider.mutex.Lock()
	defer provider.mutex.Unlock()

	expired := !provider.cached.ExpiresAt.IsZero() && !provider.cached.ExpiresAt.After(provider.now())
	if !provider.valid || expired || request.IsRetryRefresh {
		if provider.refresh == nil {
			return AuthResult{}, false, nil
		}
		refreshed, err := provider.refresh(ctx)
		if err != nil {
			return AuthResult{}, false, media.Wrap(media.ErrAuthRequired, "transport", request.URL.String(), "credential refresh failed", err)
		}
		provider.cached = refreshed
		provider.valid = true
	}
	result := provider.cached
	result.AllowedHost = strings.ToLower(request.URL.Hostname())
	return result, true, nil
}
