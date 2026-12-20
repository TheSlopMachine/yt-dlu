// Package challenge defines decoupled interfaces, caching, native fast-paths,
// and sandboxed external JavaScript runtime adapters for dynamic site challenges.
package challenge

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/TheSlopMachine/yt-dlu/media"
)

// ChallengeKind identifies the dynamic transform requested from a ChallengeSolver.
type ChallengeKind string

const (
	// KindSignature deciphers obfuscated stream signatures.
	KindSignature ChallengeKind = "sig"
	// KindThrottleN transforms throttling parameters such as YouTube's n parameter.
	KindThrottleN ChallengeKind = "n"
	// KindCustom evaluates a small, self-contained helper snippet such as a salt function.
	KindCustom ChallengeKind = "custom"
)

// ChallengeRequest describes a batch of challenges sharing one script source.
type ChallengeRequest struct {
	Kind        ChallengeKind
	PlayerURL   string
	PlayerID    string
	MediaID     string
	Inputs      []string
	Script      []byte
	BypassCache bool
}

// ChallengeResult maps each original input string to its solved output string.
type ChallengeResult struct {
	Kind    ChallengeKind
	Outputs map[string]string
	Backend string
	Cached  bool
}

// SolverCapabilities declares what a ChallengeSolver supports without executing it.
type SolverCapabilities struct {
	Kinds                    []ChallengeKind `json:"kinds"`
	RequiresExternalRuntime  bool            `json:"requires_external_runtime"`
	SupportsScriptEvaluation bool            `json:"supports_script_evaluation"`
	Sandboxed                bool            `json:"sandboxed"`
}

// ChallengeSolver resolves dynamic obfuscation challenges.
// Implementations must be safe for concurrent use and honor ctx cancellation.
type ChallengeSolver interface {
	Name() string
	Capabilities() SolverCapabilities
	Supports(kind ChallengeKind) bool
	Available() bool
	Solve(ctx context.Context, requests []ChallengeRequest) ([]ChallengeResult, error)
	Close() error
}

// TokenContext identifies the integrity scope of an origin attestation token.
type TokenContext string

const (
	// TokenContextStream scopes tokens for media stream requests (GVS).
	TokenContextStream TokenContext = "gvs"
	// TokenContextPlayer scopes tokens for player API requests.
	TokenContextPlayer TokenContext = "player"
	// TokenContextSubtitle scopes tokens for subtitle track requests.
	TokenContextSubtitle TokenContext = "subs"
)

// TokenRequest asks a TokenProvider for a short-lived origin attestation token.
type TokenRequest struct {
	Context        TokenContext
	ClientName     string
	ContentBinding string
	VisitorData    string
	DataSyncID     string
	MediaID        string
	PlayerURL      string
	Authenticated  bool
	BypassCache    bool
}

// TokenResult holds a fetched attestation token and optional expiry time.
type TokenResult struct {
	Token     string
	ExpiresAt time.Time
	Provider  string
}

// TokenProvider supplies origin attestation tokens separately from JS transforms.
type TokenProvider interface {
	Name() string
	Available() bool
	FetchToken(ctx context.Context, request TokenRequest) (TokenResult, error)
	Close() error
}

// WarningReporter receives non-fatal challenge warnings as structured media events.
type WarningReporter func(media.Event)

// EmitWarning sends a structured warning event when reporter is non-nil.
// It avoids attaching mutable warning state to media.Media.
func EmitWarning(reporter WarningReporter, extractorName, rawURL, message string) {
	if reporter == nil {
		return
	}
	summary := message
	if extractorName != "" {
		summary = extractorName + ": " + message
	}
	reporter(media.Event{
		SchemaVersion: media.SchemaVersion,
		Kind:          media.EventError,
		Timestamp:     time.Now().UTC(),
		URL:           media.RedactURL(rawURL),
		Message:       summary,
	})
}

// BackendAttempt records the diagnostic outcome of one solver in a fallback chain.
type BackendAttempt struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
}

// NewChallengeError builds a fail-closed *media.Error with actionable guidance.
func NewChallengeError(
	kind error,
	extractorName string,
	challengeKind ChallengeKind,
	playerID string,
	attempts []BackendAttempt,
	hint string,
	cause error,
) *media.Error {
	parts := make([]string, 0, len(attempts))
	for _, attempt := range attempts {
		if attempt.Reason != "" {
			parts = append(parts, fmt.Sprintf("%s=%s (%s)", attempt.Name, attempt.Status, attempt.Reason))
			continue
		}
		parts = append(parts, fmt.Sprintf("%s=%s", attempt.Name, attempt.Status))
	}
	summary := fmt.Sprintf("challenge %q failed for player %q", challengeKind, playerID)
	if len(parts) > 0 {
		summary += " [" + strings.Join(parts, ", ") + "]"
	}
	if hint == "" {
		hint = "Install deno (recommended), node >= 23.5, or quickjs, then run `yt-dlu doctor`."
	}
	return &media.Error{
		Kind:      kind,
		Extractor: extractorName,
		Message:   summary,
		Hint:      hint,
		Cause:     cause,
	}
}
