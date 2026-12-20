// Package media defines the immutable domain model and structured error
// contracts shared by every layer of yt-dlu.
package media

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// Sentinel errors matched strictly with errors.Is.
var (
	ErrInvalidInput = errors.New("invalid input")
	ErrUnsupported  = errors.New("unsupported")
	ErrNotFound     = errors.New("not found")
	ErrAuthRequired = errors.New("authentication required")
	ErrGeoBlocked   = errors.New("geo-blocked")
	ErrDRMProtected = errors.New("DRM protected")
	ErrRateLimited  = errors.New("rate limited")
	ErrProtocol     = errors.New("protocol error")
	ErrExhausted    = errors.New("retries exhausted")
	ErrExternalTool = errors.New("external tool error")
	ErrCanceled     = errors.New("canceled")
	ErrConflict     = errors.New("conflict")
)

var secretQueryKeys = map[string]struct{}{
	"token":         {},
	"access_token":  {},
	"refresh_token": {},
	"id_token":      {},
	"sig":           {},
	"signature":     {},
	"key":           {},
	"apikey":        {},
	"api_key":       {},
	"auth":          {},
	"authorization": {},
	"expires":       {},
	"cookie":        {},
	"password":      {},
	"passwd":        {},
	"secret":        {},
	"po_token":      {},
	"pot":           {},
}

var sensitiveHeaders = map[string]struct{}{
	"authorization":       {},
	"proxy-authorization": {},
	"cookie":              {},
	"set-cookie":          {},
	"x-api-key":           {},
	"x-auth-token":        {},
}

// Error is the structured error returned across yt-dlu layers.
// Callers inspect it with errors.Is against sentinel errors and errors.As
// to read Retryable, HTTPStatus, RetryAfter, Extractor, and Hint.
type Error struct {
	Kind       error
	Retryable  bool
	Extractor  string
	URL        string
	HTTPStatus int
	RetryAfter time.Duration
	Message    string
	Hint       string
	Cause      error
}

// New constructs a redacted *Error for the given sentinel kind.
func New(kind error, extractor, rawURL, message string) *Error {
	return &Error{
		Kind:      kind,
		Extractor: extractor,
		URL:       RedactURL(rawURL),
		Message:   message,
	}
}

// Wrap constructs a redacted *Error preserving cause for errors.Is and errors.As.
func Wrap(kind error, extractor, rawURL, message string, cause error) *Error {
	return &Error{
		Kind:      kind,
		Extractor: extractor,
		URL:       RedactURL(rawURL),
		Message:   message,
		Cause:     cause,
	}
}

// Error returns a concise single-line summary without exposing secrets.
func (failure *Error) Error() string {
	if failure == nil {
		return "<nil>"
	}
	var builder strings.Builder
	if failure.Extractor != "" {
		builder.WriteString(failure.Extractor)
		builder.WriteString(": ")
	}
	if failure.Kind != nil {
		builder.WriteString(failure.Kind.Error())
	} else {
		builder.WriteString("error")
	}
	if failure.HTTPStatus > 0 {
		fmt.Fprintf(&builder, " (http %d)", failure.HTTPStatus)
	}
	if failure.Message != "" {
		builder.WriteString(": ")
		builder.WriteString(failure.Message)
	}
	if failure.Cause != nil {
		builder.WriteString(": ")
		builder.WriteString(failure.Cause.Error())
	}
	return builder.String()
}

// Unwrap returns the underlying cause for errors.Is and errors.As traversal.
func (failure *Error) Unwrap() error {
	if failure == nil {
		return nil
	}
	return failure.Cause
}

// Is matches against the sentinel Kind field.
func (failure *Error) Is(target error) bool {
	if failure == nil || target == nil {
		return false
	}
	return failure.Kind == target || errors.Is(failure.Kind, target)
}

type errorJSON struct {
	Kind                   string `json:"kind"`
	Retryable              bool   `json:"retryable"`
	Extractor              string `json:"extractor,omitempty"`
	URL                    string `json:"url,omitempty"`
	HTTPStatus             int    `json:"http_status,omitempty"`
	RetryAfterMilliseconds int64  `json:"retry_after_ms,omitempty"`
	Message                string `json:"message,omitempty"`
	Hint                   string `json:"hint,omitempty"`
}

// MarshalJSON serializes Error with canonical snake_case fields and redacted URL.
func (failure Error) MarshalJSON() ([]byte, error) {
	kindText := ""
	if failure.Kind != nil {
		kindText = failure.Kind.Error()
	}
	return json.Marshal(errorJSON{
		Kind:                   kindText,
		Retryable:              failure.Retryable,
		Extractor:              failure.Extractor,
		URL:                    RedactURL(failure.URL),
		HTTPStatus:             failure.HTTPStatus,
		RetryAfterMilliseconds: durationToMilliseconds(failure.RetryAfter),
		Message:                failure.Message,
		Hint:                   failure.Hint,
	})
}

// RedactURL removes userinfo credentials and known secret query parameter
// values before a URL crosses into logs, events, or errors.
func RedactURL(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "[invalid url]"
	}
	if parsed.User != nil {
		parsed.User = url.User("REDACTED")
	}
	if parsed.RawQuery != "" {
		query := parsed.Query()
		changed := false
		for key := range query {
			if _, sensitive := secretQueryKeys[strings.ToLower(key)]; sensitive {
				query.Set(key, "REDACTED")
				changed = true
			}
		}
		if changed {
			parsed.RawQuery = query.Encode()
		}
	}
	return parsed.String()
}

// RedactHeaders returns a cloned slice with sensitive header values replaced.
func RedactHeaders(headers []Header) []Header {
	if len(headers) == 0 {
		return nil
	}
	redacted := make([]Header, len(headers))
	for index, header := range headers {
		value := header.Value
		if IsSensitiveHeader(header.Name) {
			value = "REDACTED"
		}
		redacted[index] = Header{
			Name:  header.Name,
			Value: value,
		}
	}
	return redacted
}

// IsSensitiveHeader reports whether a header name typically carries secrets.
func IsSensitiveHeader(name string) bool {
	_, found := sensitiveHeaders[strings.ToLower(strings.TrimSpace(name))]
	return found
}

// CloneHeaders returns an independent copy of headers.
func CloneHeaders(headers []Header) []Header {
	if len(headers) == 0 {
		return nil
	}
	copied := make([]Header, len(headers))
	copy(copied, headers)
	return copied
}
