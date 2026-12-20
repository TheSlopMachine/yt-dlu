package transport

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/TheSlopMachine/yt-dlu/media"
)

const cookieSchemaVersion = 1

// CookieEntry represents a single serializable HTTP cookie.
type CookieEntry struct {
	Name     string    `json:"name"`
	Value    string    `json:"value"`
	Domain   string    `json:"domain"`
	Path     string    `json:"path"`
	Expires  time.Time `json:"expires,omitempty"`
	Secure   bool      `json:"secure,omitempty"`
	HTTPOnly bool      `json:"http_only,omitempty"`
	SameSite string    `json:"same_site,omitempty"`
}

// CookieJar stores and retrieves cookies for one isolated client session.
type CookieJar interface {
	http.CookieJar
	Entries() []CookieEntry
	SetEntries(entries []CookieEntry)
	ExportNetscape(writer io.Writer) error
	ExportJSON(writer io.Writer) error
}

// MemoryCookieJar is a concurrency-safe, session-isolated in-memory CookieJar.
type MemoryCookieJar struct {
	mutex   sync.RWMutex
	entries map[string]CookieEntry
	now     func() time.Time
}

// NewMemoryCookieJar creates an empty isolated CookieJar.
func NewMemoryCookieJar() *MemoryCookieJar {
	return &MemoryCookieJar{
		entries: make(map[string]CookieEntry),
		now:     time.Now,
	}
}

func cookieKey(domain, path, name string) string {
	return strings.ToLower(domain) + "\x00" + path + "\x00" + name
}

// SetCookies stores cookies returned by targetURL into the jar.
func (jar *MemoryCookieJar) SetCookies(targetURL *url.URL, cookies []*http.Cookie) {
	if targetURL == nil || len(cookies) == 0 {
		return
	}
	now := jar.now()
	jar.mutex.Lock()
	defer jar.mutex.Unlock()

	for _, cookie := range cookies {
		if cookie == nil || cookie.Name == "" {
			continue
		}
		domain := strings.ToLower(strings.TrimPrefix(cookie.Domain, "."))
		if domain == "" {
			domain = strings.ToLower(targetURL.Hostname())
		}
		// Reject cookies trying to widen scope outside the responding host.
		requestHost := strings.ToLower(targetURL.Hostname())
		if requestHost != domain && !strings.HasSuffix(requestHost, "."+domain) {
			continue
		}
		storedDomain := domain
		if cookie.Domain != "" {
			storedDomain = "." + domain
		}
		path := cookie.Path
		if path == "" || !strings.HasPrefix(path, "/") {
			path = defaultCookiePath(targetURL.Path)
		}
		key := cookieKey(storedDomain, path, cookie.Name)

		var expires time.Time
		if cookie.MaxAge < 0 {
			delete(jar.entries, key)
			continue
		} else if cookie.MaxAge > 0 {
			expires = now.Add(time.Duration(cookie.MaxAge) * time.Second)
		} else if !cookie.Expires.IsZero() {
			if !cookie.Expires.After(now) {
				delete(jar.entries, key)
				continue
			}
			expires = cookie.Expires.UTC()
		}

		jar.entries[key] = CookieEntry{
			Name:     cookie.Name,
			Value:    cookie.Value,
			Domain:   storedDomain,
			Path:     path,
			Expires:  expires,
			Secure:   cookie.Secure,
			HTTPOnly: cookie.HttpOnly,
			SameSite: sameSiteString(cookie.SameSite),
		}
	}
}

// Cookies returns non-expired cookies matching targetURL.
func (jar *MemoryCookieJar) Cookies(targetURL *url.URL) []*http.Cookie {
	if targetURL == nil {
		return nil
	}
	now := jar.now()
	host := strings.ToLower(targetURL.Hostname())
	path := targetURL.Path
	if path == "" {
		path = "/"
	}
	isHTTPS := strings.EqualFold(targetURL.Scheme, "https")

	jar.mutex.RLock()
	defer jar.mutex.RUnlock()

	var matched []*http.Cookie
	for _, entry := range jar.entries {
		if !entry.Expires.IsZero() && !entry.Expires.After(now) {
			continue
		}
		if entry.Secure && !isHTTPS {
			continue
		}
		if !domainMatches(host, entry.Domain) {
			continue
		}
		if !pathMatches(path, entry.Path) {
			continue
		}
		matched = append(matched, &http.Cookie{
			Name:     entry.Name,
			Value:    entry.Value,
			Domain:   entry.Domain,
			Path:     entry.Path,
			Expires:  entry.Expires,
			Secure:   entry.Secure,
			HttpOnly: entry.HTTPOnly,
			SameSite: parseSameSite(entry.SameSite),
		})
	}
	sort.Slice(matched, func(left, right int) bool {
		if len(matched[left].Path) != len(matched[right].Path) {
			return len(matched[left].Path) > len(matched[right].Path)
		}
		return matched[left].Name < matched[right].Name
	})
	return matched
}

// Entries returns a sorted copy of all stored cookie entries.
func (jar *MemoryCookieJar) Entries() []CookieEntry {
	jar.mutex.RLock()
	defer jar.mutex.RUnlock()

	entries := make([]CookieEntry, 0, len(jar.entries))
	for _, entry := range jar.entries {
		entries = append(entries, entry)
	}
	sort.Slice(entries, func(left, right int) bool {
		if entries[left].Domain != entries[right].Domain {
			return entries[left].Domain < entries[right].Domain
		}
		if entries[left].Path != entries[right].Path {
			return entries[left].Path < entries[right].Path
		}
		return entries[left].Name < entries[right].Name
	})
	return entries
}

// SetEntries replaces all stored entries with the provided list.
func (jar *MemoryCookieJar) SetEntries(entries []CookieEntry) {
	jar.mutex.Lock()
	defer jar.mutex.Unlock()

	next := make(map[string]CookieEntry, len(entries))
	for _, entry := range entries {
		if entry.Name == "" || entry.Domain == "" {
			continue
		}
		if entry.Path == "" {
			entry.Path = "/"
		}
		next[cookieKey(entry.Domain, entry.Path, entry.Name)] = entry
	}
	jar.entries = next
}

// ExportNetscape writes cookies in Netscape cookies.txt format.
func (jar *MemoryCookieJar) ExportNetscape(writer io.Writer) error {
	if _, err := io.WriteString(writer, "# Netscape HTTP Cookie File\n"); err != nil {
		return err
	}
	for _, entry := range jar.Entries() {
		domain := entry.Domain
		if entry.HTTPOnly {
			domain = "#HttpOnly_" + domain
		}
		includeSubdomains := "FALSE"
		if strings.HasPrefix(entry.Domain, ".") {
			includeSubdomains = "TRUE"
		}
		secureFlag := "FALSE"
		if entry.Secure {
			secureFlag = "TRUE"
		}
		var expires int64
		if !entry.Expires.IsZero() {
			expires = entry.Expires.Unix()
		}
		line := fmt.Sprintf("%s\t%s\t%s\t%s\t%d\t%s\t%s\n",
			domain, includeSubdomains, entry.Path, secureFlag, expires, entry.Name, entry.Value)
		if _, err := io.WriteString(writer, line); err != nil {
			return err
		}
	}
	return nil
}

// ImportNetscape parses Netscape cookies.txt records into the jar.
func ImportNetscape(reader io.Reader) ([]CookieEntry, error) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	var entries []CookieEntry

	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r\n")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		httpOnly := false
		if strings.HasPrefix(trimmed, "#HttpOnly_") {
			httpOnly = true
			line = strings.TrimPrefix(trimmed, "#HttpOnly_")
		} else if strings.HasPrefix(trimmed, "#") {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) < 7 {
			return nil, media.New(media.ErrInvalidInput, "transport", "", "invalid Netscape cookie line: expected 7 tab-separated fields")
		}
		var expires time.Time
		if seconds, err := strconv.ParseInt(fields[4], 10, 64); err == nil && seconds > 0 {
			expires = time.Unix(seconds, 0).UTC()
		}
		entries = append(entries, CookieEntry{
			Domain:   strings.ToLower(fields[0]),
			Path:     fields[2],
			Secure:   strings.EqualFold(fields[3], "TRUE"),
			Expires:  expires,
			Name:     fields[5],
			Value:    strings.Join(fields[6:], "\t"),
			HTTPOnly: httpOnly,
		})
	}
	if err := scanner.Err(); err != nil {
		return nil, media.Wrap(media.ErrInvalidInput, "transport", "", "failed to read Netscape cookie file", err)
	}
	return entries, nil
}

type cookieJSONEnvelope struct {
	SchemaVersion int           `json:"schema_version"`
	Cookies       []CookieEntry `json:"cookies"`
}

// ExportJSON writes cookies in a schema-versioned JSON envelope.
func (jar *MemoryCookieJar) ExportJSON(writer io.Writer) error {
	envelope := cookieJSONEnvelope{
		SchemaVersion: cookieSchemaVersion,
		Cookies:       jar.Entries(),
	}
	encoder := json.NewEncoder(writer)
	encoder.SetIndent("", "  ")
	return encoder.Encode(envelope)
}

// ImportJSON parses a schema-versioned JSON cookie envelope.
func ImportJSON(reader io.Reader) ([]CookieEntry, error) {
	var envelope cookieJSONEnvelope
	if err := json.NewDecoder(reader).Decode(&envelope); err != nil {
		return nil, media.Wrap(media.ErrInvalidInput, "transport", "", "invalid JSON cookie file", err)
	}
	if envelope.SchemaVersion != 0 && envelope.SchemaVersion != cookieSchemaVersion {
		return nil, media.New(media.ErrInvalidInput, "transport", "", fmt.Sprintf("unsupported cookie schema version %d", envelope.SchemaVersion))
	}
	return envelope.Cookies, nil
}

// WriteFileAtomic writes cookie output atomically with restrictive 0600 permissions.
func WriteFileAtomic(destination string, writeFunc func(writer io.Writer) error) error {
	directory := filepath.Dir(destination)
	tempFile, err := os.CreateTemp(directory, ".cookies-*.tmp")
	if err != nil {
		return media.Wrap(media.ErrProtocol, "transport", "", "failed to create temporary cookie file", err)
	}
	tempPath := tempFile.Name()
	cleanup := func() {
		_ = tempFile.Close()
		_ = os.Remove(tempPath)
	}
	if err := tempFile.Chmod(0o600); err != nil {
		cleanup()
		return media.Wrap(media.ErrProtocol, "transport", "", "failed to secure temporary cookie file permissions", err)
	}
	if err := writeFunc(tempFile); err != nil {
		cleanup()
		return err
	}
	if err := tempFile.Sync(); err != nil {
		cleanup()
		return media.Wrap(media.ErrProtocol, "transport", "", "failed to sync temporary cookie file", err)
	}
	if err := tempFile.Close(); err != nil {
		_ = os.Remove(tempPath)
		return media.Wrap(media.ErrProtocol, "transport", "", "failed to close temporary cookie file", err)
	}
	if err := os.Rename(tempPath, destination); err != nil {
		_ = os.Remove(tempPath)
		return media.Wrap(media.ErrProtocol, "transport", "", "failed to finalize cookie file", err)
	}
	return nil
}

func domainMatches(host, cookieDomain string) bool {
	if cookieDomain == "" {
		return false
	}
	if strings.HasPrefix(cookieDomain, ".") {
		trimmed := strings.TrimPrefix(cookieDomain, ".")
		return host == trimmed || strings.HasSuffix(host, cookieDomain)
	}
	return host == cookieDomain
}

func pathMatches(requestPath, cookiePath string) bool {
	if cookiePath == "" || cookiePath == "/" {
		return true
	}
	if requestPath == cookiePath {
		return true
	}
	if strings.HasPrefix(requestPath, cookiePath) {
		return strings.HasSuffix(cookiePath, "/") || requestPath[len(cookiePath)] == '/'
	}
	return false
}

func defaultCookiePath(urlPath string) string {
	if urlPath == "" || !strings.HasPrefix(urlPath, "/") {
		return "/"
	}
	lastSlash := strings.LastIndexByte(urlPath, '/')
	if lastSlash <= 0 {
		return "/"
	}
	return urlPath[:lastSlash]
}

func sameSiteString(sameSite http.SameSite) string {
	switch sameSite {
	case http.SameSiteLaxMode:
		return "lax"
	case http.SameSiteStrictMode:
		return "strict"
	case http.SameSiteNoneMode:
		return "none"
	default:
		return ""
	}
}

func parseSameSite(value string) http.SameSite {
	switch strings.ToLower(value) {
	case "lax":
		return http.SameSiteLaxMode
	case "strict":
		return http.SameSiteStrictMode
	case "none":
		return http.SameSiteNoneMode
	default:
		return http.SameSiteDefaultMode
	}
}
