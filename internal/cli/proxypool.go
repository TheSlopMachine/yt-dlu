package cli

import (
	"bufio"
	"context"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	pool "github.com/TheSlopMachine/proxypool/v2"
	"github.com/TheSlopMachine/yt-dlu/media"
	pooladapter "github.com/TheSlopMachine/yt-dlu/transport/proxypool"
)

const maxProxyPoolFileBytes = 2 << 20

// loadProxyPoolFile reads newline-separated proxy URLs from filePath, ignoring
// blank lines and '#' comments. It fails closed on unreadable, empty, or
// malformed entries.
func loadProxyPoolFile(filePath string) ([]string, error) {
	file, err := os.Open(filePath)
	if err != nil {
		return nil, media.Wrap(media.ErrInvalidInput, "cli", "", fmt.Sprintf("open proxy pool file %s", filePath), err)
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return nil, media.Wrap(media.ErrInvalidInput, "cli", "", fmt.Sprintf("stat proxy pool file %s", filePath), err)
	}
	if info.IsDir() {
		return nil, media.New(media.ErrInvalidInput, "cli", "", fmt.Sprintf("proxy pool path %s is a directory", filePath))
	}
	if info.Size() > maxProxyPoolFileBytes {
		return nil, media.New(media.ErrInvalidInput, "cli", "", fmt.Sprintf("proxy pool file %s exceeds %d bytes", filePath, maxProxyPoolFileBytes))
	}

	var entries []string
	seen := make(map[string]struct{})
	scanner := bufio.NewScanner(file)
	lineNumber := 0
	for scanner.Scan() {
		lineNumber++
		trimmed := strings.TrimSpace(scanner.Text())
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		parsed, parseErr := url.Parse(trimmed)
		if parseErr != nil || parsed.Scheme == "" || parsed.Host == "" {
			return nil, media.New(media.ErrInvalidInput, "cli", "", fmt.Sprintf("invalid proxy URL at line %d in %s", lineNumber, filePath))
		}
		scheme := strings.ToLower(parsed.Scheme)
		switch scheme {
		case "http", "https", "socks5", "socks5h":
		default:
			return nil, media.New(media.ErrInvalidInput, "cli", "", fmt.Sprintf("unsupported proxy scheme %q at line %d in %s", parsed.Scheme, lineNumber, filePath))
		}
		if _, duplicate := seen[trimmed]; !duplicate {
			seen[trimmed] = struct{}{}
			entries = append(entries, trimmed)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, media.Wrap(media.ErrInvalidInput, "cli", "", fmt.Sprintf("read proxy pool file %s", filePath), err)
	}
	if len(entries) == 0 {
		err := media.New(media.ErrInvalidInput, "cli", "", fmt.Sprintf("proxy pool file %s contains no proxy URLs", filePath))
		err.Hint = "Add one http://, https://, socks5://, or socks5h:// URL per line"
		return nil, err
	}
	return entries, nil
}

// buildProxyPoolAdapter constructs a transport/proxypool.Adapter from a
// file of proxy URLs without spawning background discovery goroutines.
func buildProxyPoolAdapter(filePath string, stickyTTL time.Duration) (*pooladapter.Adapter, error) {
	urls, err := loadProxyPoolFile(filePath)
	if err != nil {
		return nil, err
	}
	backend := newStaticListBackend(urls)
	return pooladapter.New(pooladapter.Options{
		Backend:     backend,
		Fallback:    pool.FallbackFail,
		MaxAttempts: len(urls),
		StickyTTL:   stickyTTL,
	})
}

type staticListBackend struct {
	mutex   sync.Mutex
	proxies []pool.ProxyInfo
	next    int
	failed  map[string]int
}

func newStaticListBackend(urls []string) *staticListBackend {
	proxies := make([]pool.ProxyInfo, len(urls))
	for index, entry := range urls {
		proxies[index] = pool.ProxyInfo{URL: entry}
	}
	return &staticListBackend{
		proxies: proxies,
		failed:  make(map[string]int),
	}
}

func (backend *staticListBackend) Select(_ context.Context, request pool.SelectRequest) (pool.SelectResult, error) {
	excluded := make(map[string]struct{}, len(request.Exclude))
	for _, entry := range request.Exclude {
		excluded[entry] = struct{}{}
	}
	backend.mutex.Lock()
	defer backend.mutex.Unlock()

	total := len(backend.proxies)
	var selected []pool.ProxyInfo
	for offset := 0; offset < total; offset++ {
		candidate := backend.proxies[(backend.next+offset)%total]
		if _, skip := excluded[candidate.URL]; skip {
			continue
		}
		selected = append(selected, candidate)
		if request.Limit > 0 && len(selected) >= request.Limit {
			break
		}
	}
	if total > 0 {
		backend.next = (backend.next + 1) % total
	}
	return pool.SelectResult{Proxies: selected}, nil
}

func (backend *staticListBackend) ReportFailure(proxyURL string, _ pool.FailReason, _ bool) {
	backend.mutex.Lock()
	backend.failed[proxyURL]++
	backend.mutex.Unlock()
}

func (backend *staticListBackend) ReportSuccess(_ string, _ time.Duration) {}
