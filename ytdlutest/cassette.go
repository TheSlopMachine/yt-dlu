// Package ytdlutest provides deterministic HTTP cassette replay and recording
// with automatic secret redaction for extractor and transport tests.
package ytdlutest

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"
)

// SchemaVersion is the current cassette JSON schema version.
const SchemaVersion = 1

const redactedValue = "[REDACTED]"
const redactedQueryValue = "REDACTED"

var (
	// ErrUnmatchedRequest reports that replay found no matching recorded interaction.
	ErrUnmatchedRequest = errors.New("ytdlutest: unmatched request in cassette")
	// ErrCorruptCassette reports an unreadable or incompatible cassette file.
	ErrCorruptCassette = errors.New("ytdlutest: corrupt or unsupported cassette")
	// ErrRecordDisabled reports that recording was requested with no Base transport.
	ErrRecordDisabled = errors.New("ytdlutest: recording requires a base RoundTripper")
)

// Mode controls whether RoundTripper replays saved interactions or records live ones.
type Mode uint8

const (
	// ModeReplay serves only recorded interactions and fails closed on misses.
	ModeReplay Mode = iota
	// ModeRecord records every request through Base, replacing previous entries.
	ModeRecord
	// ModeRecordOrReplay replays matching entries and records misses through Base.
	ModeRecordOrReplay
)

// Interaction stores one sanitized HTTP request/response exchange.
type Interaction struct {
	Method             string              `json:"method"`
	URL                string              `json:"url"`
	RequestHeaders     map[string][]string `json:"request_headers,omitempty"`
	RequestBodySHA256  string              `json:"request_body_sha256,omitempty"`
	StatusCode         int                 `json:"status_code"`
	ResponseHeaders    map[string][]string `json:"response_headers,omitempty"`
	ResponseBody       string              `json:"response_body,omitempty"`
	ResponseBodyBase64 string              `json:"response_body_base64,omitempty"`
}

// Cassette is the on-disk representation of recorded HTTP interactions.
type Cassette struct {
	SchemaVersion int           `json:"schema_version"`
	Name          string        `json:"name,omitempty"`
	Interactions  []Interaction `json:"interactions"`
}

// Options configures a cassette RoundTripper.
type Options struct {
	Mode            Mode
	Base            http.RoundTripper
	Name            string
	RedactHeaders   []string
	RedactQueryKeys []string
	MatchHeaders    bool
}

// RoundTripper replays or records HTTP interactions backed by a JSON cassette file.
// All methods are safe for concurrent use.
type RoundTripper struct {
	mu              sync.Mutex
	path            string
	mode            Mode
	base            http.RoundTripper
	matchHeaders    bool
	redactHeaders   map[string]struct{}
	redactQueryKeys map[string]struct{}
	cassette        Cassette
	used            []bool
	dirty           bool
}

// DefaultRedactedHeaders returns the header names always scrubbed from cassettes.
func DefaultRedactedHeaders() []string {
	return []string{
		"Authorization",
		"Proxy-Authorization",
		"Cookie",
		"Set-Cookie",
		"X-Api-Key",
		"X-Goog-Api-Key",
		"X-Auth-Token",
	}
}

// DefaultRedactedQueryKeys returns the query parameter keys always scrubbed from URLs.
func DefaultRedactedQueryKeys() []string {
	return []string{
		"key",
		"token",
		"access_token",
		"auth",
		"sig",
		"signature",
		"pot",
		"po_token",
		"api_key",
		"password",
	}
}

// NewCassette loads an existing cassette from path or initializes a new one when
// recording. In ModeReplay, a missing or invalid file returns an error immediately.
func NewCassette(path string, options Options) (*RoundTripper, error) {
	redactHeaders := make(map[string]struct{})
	for _, header := range append(DefaultRedactedHeaders(), options.RedactHeaders...) {
		redactHeaders[strings.ToLower(header)] = struct{}{}
	}
	redactQueryKeys := make(map[string]struct{})
	for _, key := range append(DefaultRedactedQueryKeys(), options.RedactQueryKeys...) {
		redactQueryKeys[strings.ToLower(key)] = struct{}{}
	}

	transport := &RoundTripper{
		path:            path,
		mode:            options.Mode,
		base:            options.Base,
		matchHeaders:    options.MatchHeaders,
		redactHeaders:   redactHeaders,
		redactQueryKeys: redactQueryKeys,
		cassette: Cassette{
			SchemaVersion: SchemaVersion,
			Name:          options.Name,
		},
	}

	if options.Mode == ModeRecord {
		if options.Base == nil {
			transport.base = http.DefaultTransport
		}
		return transport, nil
	}

	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && options.Mode == ModeRecordOrReplay {
			if options.Base == nil {
				transport.base = http.DefaultTransport
			}
			return transport, nil
		}
		return nil, fmt.Errorf("%w: %v", ErrCorruptCassette, err)
	}

	var loaded Cassette
	if err := json.Unmarshal(data, &loaded); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCorruptCassette, err)
	}
	if loaded.SchemaVersion != SchemaVersion {
		return nil, fmt.Errorf("%w: unsupported schema_version %d", ErrCorruptCassette, loaded.SchemaVersion)
	}
	transport.cassette = loaded
	transport.used = make([]bool, len(loaded.Interactions))
	if options.Mode == ModeRecordOrReplay && options.Base == nil {
		transport.base = http.DefaultTransport
	}
	return transport, nil
}

// RoundTrip satisfies http.RoundTripper. It never mutates the caller's request headers.
func (transport *RoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	if request == nil || request.URL == nil {
		return nil, fmt.Errorf("%w: nil request or URL", ErrUnmatchedRequest)
	}
	bodyBytes, err := readAndRestoreBody(request)
	if err != nil {
		return nil, err
	}
	sanitizedURL := transport.redactURL(request.URL)
	sanitizedHeaders := transport.redactHeaderMap(request.Header)
	bodyHash := sha256Hex(bodyBytes)

	transport.mu.Lock()
	if transport.mode != ModeRecord {
		if index := transport.findMatchLocked(request.Method, sanitizedURL, bodyHash, sanitizedHeaders); index >= 0 {
			transport.used[index] = true
			interaction := transport.cassette.Interactions[index]
			transport.mu.Unlock()
			return buildResponse(request, interaction)
		}
		if transport.mode == ModeReplay {
			transport.mu.Unlock()
			return nil, fmt.Errorf("%w: %s %s", ErrUnmatchedRequest, request.Method, sanitizedURL)
		}
	}
	base := transport.base
	transport.mu.Unlock()

	if base == nil {
		return nil, ErrRecordDisabled
	}

	response, err := base.RoundTrip(request)
	if err != nil {
		return nil, err
	}
	responseBody, readErr := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if readErr != nil {
		return nil, readErr
	}

	interaction := Interaction{
		Method:          request.Method,
		URL:             sanitizedURL,
		RequestHeaders:  sanitizedHeaders,
		StatusCode:      response.StatusCode,
		ResponseHeaders: transport.redactHeaderMap(response.Header),
	}
	if len(bodyBytes) > 0 {
		interaction.RequestBodySHA256 = bodyHash
	}
	if utf8.Valid(responseBody) {
		interaction.ResponseBody = string(responseBody)
	} else {
		interaction.ResponseBodyBase64 = base64.StdEncoding.EncodeToString(responseBody)
	}

	transport.mu.Lock()
	transport.cassette.Interactions = append(transport.cassette.Interactions, interaction)
	transport.used = append(transport.used, true)
	transport.dirty = true
	transport.mu.Unlock()

	response.Body = io.NopCloser(bytes.NewReader(responseBody))
	response.ContentLength = int64(len(responseBody))
	return response, nil
}

// Save atomically persists recorded interactions to disk. It is a no-op in ModeReplay
// or when nothing new was recorded.
func (transport *RoundTripper) Save() error {
	transport.mu.Lock()
	if transport.mode == ModeReplay || !transport.dirty {
		transport.mu.Unlock()
		return nil
	}
	snapshot := Cassette{
		SchemaVersion: transport.cassette.SchemaVersion,
		Name:          transport.cassette.Name,
		Interactions:  append([]Interaction(nil), transport.cassette.Interactions...),
	}
	path := transport.path
	transport.mu.Unlock()

	encoded, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')

	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return err
	}
	tempFile, err := os.CreateTemp(directory, ".cassette-*.tmp")
	if err != nil {
		return err
	}
	tempPath := tempFile.Name()
	if _, err := tempFile.Write(encoded); err != nil {
		_ = tempFile.Close()
		_ = os.Remove(tempPath)
		return err
	}
	if err := tempFile.Close(); err != nil {
		_ = os.Remove(tempPath)
		return err
	}
	if err := os.Rename(tempPath, path); err != nil {
		_ = os.Remove(tempPath)
		return err
	}

	transport.mu.Lock()
	transport.dirty = false
	transport.mu.Unlock()
	return nil
}

// Remaining returns the number of recorded interactions that have not been replayed.
func (transport *RoundTripper) Remaining() int {
	transport.mu.Lock()
	defer transport.mu.Unlock()
	count := 0
	for _, consumed := range transport.used {
		if !consumed {
			count++
		}
	}
	return count
}

// AssertAllUsed reports a test error if any recorded interaction went unused.
func (transport *RoundTripper) AssertAllUsed(testingHelper interface {
	Helper()
	Errorf(format string, arguments ...any)
}) {
	testingHelper.Helper()
	remaining := transport.Remaining()
	if remaining > 0 {
		testingHelper.Errorf("ytdlutest: %d unused cassette interaction(s) in %s", remaining, transport.path)
	}
}

func (transport *RoundTripper) findMatchLocked(method, sanitizedURL, bodyHash string, sanitizedHeaders map[string][]string) int {
	for index, interaction := range transport.cassette.Interactions {
		if transport.used[index] {
			continue
		}
		if !strings.EqualFold(interaction.Method, method) {
			continue
		}
		if interaction.URL != sanitizedURL {
			continue
		}
		if interaction.RequestBodySHA256 != "" && interaction.RequestBodySHA256 != bodyHash {
			continue
		}
		if transport.matchHeaders && !headersEqual(interaction.RequestHeaders, sanitizedHeaders) {
			continue
		}
		return index
	}
	return -1
}

func (transport *RoundTripper) redactURL(parsed *url.URL) string {
	cloned := *parsed
	if cloned.User != nil {
		cloned.User = url.User(redactedQueryValue)
	}
	query := cloned.Query()
	if len(query) > 0 {
		keys := make([]string, 0, len(query))
		for key := range query {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			if _, sensitive := transport.redactQueryKeys[strings.ToLower(key)]; sensitive {
				for index := range query[key] {
					query[key][index] = redactedQueryValue
				}
			}
		}
		cloned.RawQuery = query.Encode()
	}
	return cloned.String()
}

func (transport *RoundTripper) redactHeaderMap(headers http.Header) map[string][]string {
	if len(headers) == 0 {
		return nil
	}
	sanitized := make(map[string][]string, len(headers))
	for name, values := range headers {
		canonical := http.CanonicalHeaderKey(name)
		if _, sensitive := transport.redactHeaders[strings.ToLower(name)]; sensitive {
			sanitized[canonical] = []string{redactedValue}
			continue
		}
		copied := make([]string, len(values))
		copy(copied, values)
		sanitized[canonical] = copied
	}
	return sanitized
}

func buildResponse(request *http.Request, interaction Interaction) (*http.Response, error) {
	var bodyBytes []byte
	if interaction.ResponseBodyBase64 != "" {
		decoded, err := base64.StdEncoding.DecodeString(interaction.ResponseBodyBase64)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid base64 body: %v", ErrCorruptCassette, err)
		}
		bodyBytes = decoded
	} else {
		bodyBytes = []byte(interaction.ResponseBody)
	}
	headers := make(http.Header, len(interaction.ResponseHeaders))
	for name, values := range interaction.ResponseHeaders {
		copied := make([]string, len(values))
		copy(copied, values)
		headers[name] = copied
	}
	statusCode := interaction.StatusCode
	if statusCode == 0 {
		statusCode = http.StatusOK
	}
	return &http.Response{
		StatusCode:    statusCode,
		Status:        fmt.Sprintf("%d %s", statusCode, http.StatusText(statusCode)),
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        headers,
		Body:          io.NopCloser(bytes.NewReader(bodyBytes)),
		ContentLength: int64(len(bodyBytes)),
		Request:       request,
	}, nil
}

func readAndRestoreBody(request *http.Request) ([]byte, error) {
	if request.Body == nil {
		return nil, nil
	}
	bodyBytes, err := io.ReadAll(request.Body)
	_ = request.Body.Close()
	if err != nil {
		return nil, err
	}
	request.Body = io.NopCloser(bytes.NewReader(bodyBytes))
	return bodyBytes, nil
}

func sha256Hex(data []byte) string {
	if len(data) == 0 {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func headersEqual(left, right map[string][]string) bool {
	if len(left) != len(right) {
		return false
	}
	for key, leftValues := range left {
		rightValues, exists := right[key]
		if !exists || len(leftValues) != len(rightValues) {
			return false
		}
		for index := range leftValues {
			if leftValues[index] != rightValues[index] {
				return false
			}
		}
	}
	return true
}
