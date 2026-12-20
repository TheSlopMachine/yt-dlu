package challenge

import (
	"bytes"
	"context"
	"crypto/sha3"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/TheSlopMachine/yt-dlu/media"
)

const (
	// EJSScriptVersion is the pinned yt-dlp/ejs solver release version.
	EJSScriptVersion = "0.9.0"

	ejsReleaseBaseURL = "https://github.com/yt-dlp/ejs/releases/download/" + EJSScriptVersion + "/"
	ejsLibFilename    = "yt.solver.lib.min.js"
	ejsCoreFilename   = "yt.solver.core.min.js"

	ejsLibSHA3_512  = "598d95a352b2dbdd2717ae55345ecb3518a1477dcec6793146871981c499bafe2febc192374db02084c9be17b6f79be63d77ce5bf891ea05a621b7f4c8a7fbbb"
	ejsCoreSHA3_512 = "cd871f794977551e678f0a4ab4be2200210ebdc6a577778c66ffc93b890ed95ace74f4c861d308e8624fd53330bb658ef2a593b2c84a636bab2bfa945ceb9ac2"

	defaultEJSMaxScriptBytes = 8 << 20 // 8 MiB
	defaultEJSFetchTimeout   = 20 * time.Second
)

// EJSOptions configures the sandboxed yt-dlp/ejs challenge solver.
type EJSOptions struct {
	HTTPClient *http.Client
	CacheDir   string
	PlanCache  *PlanCache
	Timeout    time.Duration
	AllowBun   bool
	// PlayerFetcher optionally loads player scripts using the caller's transport.
	PlayerFetcher func(ctx context.Context, playerURL string) ([]byte, error)
}

// EJSSolver solves YouTube sig and n challenges using SHA3-512 verified
// yt-dlp/ejs scripts executed inside a sandboxed local JS runtime (deno/node/quickjs).
type EJSSolver struct {
	runtime    RuntimeInfo
	subprocess *SubprocessSolver
	httpClient *http.Client
	cacheDir   string
	planCache  *PlanCache
	fetcher    func(ctx context.Context, playerURL string) ([]byte, error)

	scriptMutex sync.Mutex
	libScript   string
	coreScript  string
}

// NewEJSSolver returns an EJSSolver using the first supported sandboxed JS runtime on PATH.
// Returns nil when no usable runtime is detected.
func NewEJSSolver(options EJSOptions) *EJSSolver {
	runtimes := DetectRuntimes()
	var selected RuntimeInfo
	for _, candidate := range runtimes {
		if candidate.Kind == RuntimeBun && !options.AllowBun {
			continue
		}
		if candidate.Kind == RuntimeDeno || candidate.Kind == RuntimeNode || candidate.Kind == RuntimeQuickJS || (candidate.Kind == RuntimeBun && options.AllowBun) {
			selected = candidate
			break
		}
	}
	if selected.Path == "" {
		return nil
	}
	httpClient := options.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: defaultEJSFetchTimeout}
	}
	timeout := options.Timeout
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	cacheDir := options.CacheDir
	if cacheDir == "" {
		if userCache, err := os.UserCacheDir(); err == nil && userCache != "" {
			cacheDir = filepath.Join(userCache, "yt-dlu", "ejs", EJSScriptVersion)
		}
	}
	return &EJSSolver{
		runtime: selected,
		subprocess: NewSubprocessSolver(SubprocessOptions{
			Runtime:  selected,
			Timeout:  timeout,
			AllowBun: options.AllowBun,
		}),
		httpClient: httpClient,
		cacheDir:   cacheDir,
		planCache:  options.PlanCache,
		fetcher:    options.PlayerFetcher,
	}
}

// Name returns the EJS solver backend identifier.
func (solver *EJSSolver) Name() string {
	return "ejs:" + string(solver.runtime.Kind)
}

// Capabilities describes EJS solver capabilities.
func (solver *EJSSolver) Capabilities() SolverCapabilities {
	return SolverCapabilities{
		Kinds:                    []ChallengeKind{KindSignature, KindThrottleN},
		RequiresExternalRuntime:  true,
		SupportsScriptEvaluation: true,
		Sandboxed:                solver.runtime.Sandboxed,
	}
}

// Supports reports support for YouTube signature and throttle n challenges.
func (solver *EJSSolver) Supports(kind ChallengeKind) bool {
	return kind == KindSignature || kind == KindThrottleN
}

// Available reports whether a sandboxed JS runtime is available for EJS execution.
func (solver *EJSSolver) Available() bool {
	return solver != nil && solver.subprocess != nil && solver.subprocess.Available()
}

// Close is a no-op because each solve executes in a short-lived sandboxed subprocess.
func (*EJSSolver) Close() error { return nil }

type ejsPayloadRequest struct {
	Type       string   `json:"type"`
	Challenges []string `json:"challenges"`
}

type ejsPayload struct {
	Type               string              `json:"type"`
	Player             string              `json:"player"`
	Requests           []ejsPayloadRequest `json:"requests"`
	OutputPreprocessed bool                `json:"output_preprocessed"`
}

type ejsResponse struct {
	Type      string `json:"type"`
	Error     string `json:"error,omitempty"`
	Responses []struct {
		Type  string            `json:"type"`
		Data  map[string]string `json:"data,omitempty"`
		Error string            `json:"error,omitempty"`
	} `json:"responses,omitempty"`
}

// Solve evaluates all sig and n challenge requests grouped by player URL.
func (solver *EJSSolver) Solve(ctx context.Context, requests []ChallengeRequest) ([]ChallengeResult, error) {
	if !solver.Available() {
		return nil, media.New(media.ErrUnsupported, "challenge", "", "no sandboxed JavaScript runtime available")
	}
	if len(requests) == 0 {
		return nil, nil
	}

	libScript, coreScript, err := solver.loadScripts(ctx)
	if err != nil {
		return nil, err
	}

	results := make([]ChallengeResult, len(requests))
	grouped := make(map[string][]int)
	var order []string
	for index, request := range requests {
		if !solver.Supports(request.Kind) {
			return nil, media.New(media.ErrUnsupported, "challenge", request.PlayerURL, fmt.Sprintf("unsupported challenge kind %q", request.Kind))
		}
		key := request.PlayerURL
		if _, exists := grouped[key]; !exists {
			order = append(order, key)
		}
		grouped[key] = append(grouped[key], index)
	}

	for _, playerURL := range order {
		indices := grouped[playerURL]
		first := requests[indices[0]]
		playerSource, err := solver.loadPlayerScript(ctx, first.PlayerID, playerURL)
		if err != nil {
			return nil, err
		}

		payloadRequests := make([]ejsPayloadRequest, len(indices))
		for position, reqIndex := range indices {
			payloadRequests[position] = ejsPayloadRequest{
				Type:       string(requests[reqIndex].Kind),
				Challenges: requests[reqIndex].Inputs,
			}
		}

		payloadBytes, err := json.Marshal(ejsPayload{
			Type:               "player",
			Player:             string(playerSource),
			Requests:           payloadRequests,
			OutputPreprocessed: false,
		})
		if err != nil {
			return nil, media.Wrap(media.ErrProtocol, "challenge", playerURL, "failed to encode EJS payload", err)
		}

		program := buildEJSProgram(libScript, coreScript, string(payloadBytes))
		stdoutBytes, err := solver.subprocess.EvalRaw(ctx, program)
		if err != nil {
			return nil, err
		}

		var envelope ejsResponse
		if err := json.Unmarshal(bytes.TrimSpace(stdoutBytes), &envelope); err != nil {
			return nil, media.Wrap(media.ErrProtocol, "challenge", playerURL, fmt.Sprintf("%s returned invalid EJS JSON", solver.Name()), err)
		}
		if envelope.Type == "error" {
			return nil, media.New(media.ErrProtocol, "challenge", playerURL, envelope.Error)
		}
		if len(envelope.Responses) != len(indices) {
			return nil, media.New(media.ErrProtocol, "challenge", playerURL, fmt.Sprintf("%s returned %d responses for %d requests", solver.Name(), len(envelope.Responses), len(indices)))
		}
		for position, reqIndex := range indices {
			item := envelope.Responses[position]
			if item.Type == "error" {
				return nil, media.New(media.ErrProtocol, "challenge", playerURL, item.Error)
			}
			results[reqIndex] = ChallengeResult{
				Kind:    requests[reqIndex].Kind,
				Outputs: item.Data,
				Backend: solver.Name(),
				Cached:  false,
			}
		}
	}
	return results, nil
}

func buildEJSProgram(libScript, coreScript, payloadJSON string) string {
	var builder strings.Builder
	builder.Grow(len(libScript) + len(coreScript) + len(payloadJSON) + 512)
	builder.WriteString(libScript)
	builder.WriteString("\nfunction require(name) {\n")
	builder.WriteString("  const result = (lib?.lib ?? lib)[name];\n")
	builder.WriteString("  if (!result) { throw new Error('Missing library: ' + name); }\n")
	builder.WriteString("  return result;\n")
	builder.WriteString("}\n")
	builder.WriteString("if (typeof structuredClone !== 'function') {\n")
	builder.WriteString("  function structuredClone(x) { return JSON.parse(JSON.stringify(x)); }\n")
	builder.WriteString("}\n")
	builder.WriteString(coreScript)
	builder.WriteString("\nconsole.log(JSON.stringify(jsc.default(")
	builder.WriteString(payloadJSON)
	builder.WriteString(")));\n")
	return builder.String()
}

func (solver *EJSSolver) loadScripts(ctx context.Context) (string, string, error) {
	solver.scriptMutex.Lock()
	defer solver.scriptMutex.Unlock()

	if solver.libScript != "" && solver.coreScript != "" {
		return solver.libScript, solver.coreScript, nil
	}
	lib, err := solver.loadVerifiedScript(ctx, ejsLibFilename, ejsLibSHA3_512)
	if err != nil {
		return "", "", err
	}
	core, err := solver.loadVerifiedScript(ctx, ejsCoreFilename, ejsCoreSHA3_512)
	if err != nil {
		return "", "", err
	}
	solver.libScript = lib
	solver.coreScript = core
	return lib, core, nil
}

func (solver *EJSSolver) loadVerifiedScript(ctx context.Context, filename, expectedSHA3 string) (string, error) {
	if solver.cacheDir != "" {
		cachePath := filepath.Join(solver.cacheDir, filename)
		if cachedBytes, err := os.ReadFile(cachePath); err == nil {
			if verifySHA3_512(cachedBytes, expectedSHA3) {
				return string(cachedBytes), nil
			}
			_ = os.Remove(cachePath)
		}
	}

	scriptURL := ejsReleaseBaseURL + filename
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, scriptURL, nil)
	if err != nil {
		return "", media.Wrap(media.ErrInvalidInput, "challenge", scriptURL, "invalid EJS script URL", err)
	}
	request.Header.Set("User-Agent", "yt-dlu/0.1 (https://github.com/TheSlopMachine/yt-dlu)")

	response, err := solver.httpClient.Do(request)
	if err != nil {
		return "", media.Wrap(media.ErrProtocol, "challenge", scriptURL, "failed to download EJS solver script", err)
	}
	defer response.Body.Close()

	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return "", media.New(media.ErrProtocol, "challenge", scriptURL, fmt.Sprintf("EJS script download returned HTTP %d", response.StatusCode))
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, defaultEJSMaxScriptBytes))
	if err != nil {
		return "", media.Wrap(media.ErrProtocol, "challenge", scriptURL, "failed to read EJS solver script", err)
	}
	if !verifySHA3_512(body, expectedSHA3) {
		return "", media.New(media.ErrProtocol, "challenge", scriptURL, fmt.Sprintf("SHA3-512 verification failed for %s", filename))
	}

	if solver.cacheDir != "" {
		if err := os.MkdirAll(solver.cacheDir, 0o700); err == nil {
			_ = os.WriteFile(filepath.Join(solver.cacheDir, filename), body, 0o600)
		}
	}
	return string(body), nil
}

func (solver *EJSSolver) loadPlayerScript(ctx context.Context, playerID, playerURL string) ([]byte, error) {
	if playerURL == "" {
		return nil, media.New(media.ErrInvalidInput, "challenge", "", "missing YouTube player script URL")
	}
	if solver.planCache != nil && playerID != "" {
		if cached, _, ok := solver.planCache.GetScript(playerID, "base"); ok {
			return cached, nil
		}
	}
	var body []byte
	var err error
	if solver.fetcher != nil {
		body, err = solver.fetcher(ctx, playerURL)
	} else {
		request, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, playerURL, nil)
		if reqErr != nil {
			return nil, media.Wrap(media.ErrInvalidInput, "challenge", playerURL, "invalid player URL", reqErr)
		}
		request.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
		response, doErr := solver.httpClient.Do(request)
		if doErr != nil {
			return nil, media.Wrap(media.ErrProtocol, "challenge", playerURL, "failed to fetch player script", doErr)
		}
		defer response.Body.Close()
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			return nil, media.New(media.ErrProtocol, "challenge", playerURL, fmt.Sprintf("player script returned HTTP %d", response.StatusCode))
		}
		body, err = io.ReadAll(io.LimitReader(response.Body, defaultEJSMaxScriptBytes))
	}
	if err != nil {
		return nil, media.Wrap(media.ErrProtocol, "challenge", playerURL, "failed to read player script", err)
	}
	if solver.planCache != nil && playerID != "" {
		solver.planCache.SetScript(playerID, "base", body, "")
	}
	return body, nil
}

func verifySHA3_512(data []byte, expectedHex string) bool {
	sum := sha3.Sum512(data)
	return hex.EncodeToString(sum[:]) == strings.ToLower(strings.TrimSpace(expectedHex))
}
