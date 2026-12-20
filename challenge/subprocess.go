package challenge

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/TheSlopMachine/yt-dlu/media"
)

const (
	defaultSubprocessTimeout = 10 * time.Second
	defaultMaxOutputBytes    = 4 << 20 // 4 MiB
)

// RuntimeKind identifies a supported external JavaScript runtime.
type RuntimeKind string

const (
	RuntimeDeno    RuntimeKind = "deno"
	RuntimeNode    RuntimeKind = "node"
	RuntimeQuickJS RuntimeKind = "quickjs"
	RuntimeBun     RuntimeKind = "bun"
)

// RuntimeInfo describes one detected local JavaScript runtime for diagnostics and `yt-dlu doctor`.
type RuntimeInfo struct {
	Kind      RuntimeKind `json:"kind"`
	Path      string      `json:"path"`
	Version   string      `json:"version,omitempty"`
	Major     int         `json:"major,omitempty"`
	Minor     int         `json:"minor,omitempty"`
	Patch     int         `json:"patch,omitempty"`
	Sandboxed bool        `json:"sandboxed"`
	Warning   string      `json:"warning,omitempty"`
}

var semverPattern = regexp.MustCompile(`(\d+)\.(\d+)\.(\d+)`)

// DetectRuntimes inspects PATH for supported JS runtimes without hitting the network.
func DetectRuntimes() []RuntimeInfo {
	candidates := []struct {
		kind     RuntimeKind
		binaries []string
	}{
		{RuntimeDeno, []string{"deno"}},
		{RuntimeNode, []string{"node"}},
		{RuntimeQuickJS, []string{"qjs", "quickjs"}},
		{RuntimeBun, []string{"bun"}},
	}

	var detected []RuntimeInfo
	for _, candidate := range candidates {
		for _, binary := range candidate.binaries {
			binaryPath, err := exec.LookPath(binary)
			if err != nil {
				continue
			}
			version := probeVersion(binaryPath)
			major, minor, patch := parseSemver(version)
			info := RuntimeInfo{
				Kind:    candidate.kind,
				Path:    binaryPath,
				Version: version,
				Major:   major,
				Minor:   minor,
				Patch:   patch,
			}
			switch candidate.kind {
			case RuntimeDeno:
				info.Sandboxed = true
			case RuntimeNode:
				info.Sandboxed = major >= 20
				if major > 0 && major < 20 {
					info.Warning = "node < 20 lacks permission sandboxing"
				}
			case RuntimeQuickJS:
				info.Sandboxed = true
			case RuntimeBun:
				info.Sandboxed = false
				info.Warning = "bun lacks sandboxing flags; opt-in only"
			}
			detected = append(detected, info)
			break
		}
	}
	return detected
}

// ScriptBuilder constructs the sandboxed JavaScript program written to a runtime.
// The program must print one JSON object matching subprocessEnvelope to stdout.
type ScriptBuilder func(requests []ChallengeRequest) (string, error)

type subprocessEnvelope struct {
	Type      string               `json:"type"`
	Error     string               `json:"error,omitempty"`
	Responses []subprocessResponse `json:"responses,omitempty"`
}

type subprocessResponse struct {
	Type    string            `json:"type"`
	Outputs map[string]string `json:"outputs,omitempty"`
	Error   string            `json:"error,omitempty"`
}

// SubprocessOptions configures a sandboxed external JS runtime solver.
type SubprocessOptions struct {
	Runtime        RuntimeInfo
	Timeout        time.Duration
	MaxOutputBytes int64
	AllowBun       bool
	PinnedSHA256   string
	Builder        ScriptBuilder
}

// SubprocessSolver executes verified challenge scripts inside a sandboxed JS process.
type SubprocessSolver struct {
	runtime        RuntimeInfo
	timeout        time.Duration
	maxOutputBytes int64
	allowBun       bool
	pinnedSHA256   string
	builder        ScriptBuilder
}

// NewSubprocessSolver creates a SubprocessSolver with hardened defaults.
func NewSubprocessSolver(options SubprocessOptions) *SubprocessSolver {
	timeout := options.Timeout
	if timeout <= 0 {
		timeout = defaultSubprocessTimeout
	}
	maxOutputBytes := options.MaxOutputBytes
	if maxOutputBytes <= 0 {
		maxOutputBytes = defaultMaxOutputBytes
	}
	return &SubprocessSolver{
		runtime:        options.Runtime,
		timeout:        timeout,
		maxOutputBytes: maxOutputBytes,
		allowBun:       options.AllowBun,
		pinnedSHA256:   strings.ToLower(strings.TrimSpace(options.PinnedSHA256)),
		builder:        options.Builder,
	}
}

// Name returns the runtime identifier.
func (solver *SubprocessSolver) Name() string {
	return string(solver.runtime.Kind)
}

// Capabilities describes subprocess backend support.
func (solver *SubprocessSolver) Capabilities() SolverCapabilities {
	return SolverCapabilities{
		Kinds:                    []ChallengeKind{KindSignature, KindThrottleN, KindCustom},
		RequiresExternalRuntime:  true,
		SupportsScriptEvaluation: true,
		Sandboxed:                solver.runtime.Sandboxed,
	}
}

// Supports reports support for all challenge kinds when a script builder is available.
func (solver *SubprocessSolver) Supports(kind ChallengeKind) bool {
	return kind == KindSignature || kind == KindThrottleN || kind == KindCustom
}

// Available reports whether the runtime binary exists and is permitted to run.
func (solver *SubprocessSolver) Available() bool {
	if solver.runtime.Path == "" {
		return false
	}
	if solver.runtime.Kind == RuntimeBun && !solver.allowBun {
		return false
	}
	return true
}

// Close is a no-op because each batch runs in an isolated short-lived process.
func (*SubprocessSolver) Close() error { return nil }

// Solve evaluates requests inside a sandboxed subprocess with a scrubbed environment,
// hard timeout, and bounded stdout/stderr buffers.
func (solver *SubprocessSolver) Solve(ctx context.Context, requests []ChallengeRequest) ([]ChallengeResult, error) {
	if !solver.Available() {
		return nil, media.New(media.ErrUnsupported, "challenge", "", fmt.Sprintf("runtime %s is not available", solver.Name()))
	}
	if solver.builder == nil {
		return nil, media.New(media.ErrUnsupported, "challenge", "", fmt.Sprintf("no solver script configured for %s", solver.Name()))
	}
	program, err := solver.builder(requests)
	if err != nil {
		return nil, media.Wrap(media.ErrProtocol, "challenge", "", "failed to build challenge script", err)
	}
	if solver.pinnedSHA256 != "" {
		sum := sha256.Sum256([]byte(program))
		digest := hex.EncodeToString(sum[:])
		if digest != solver.pinnedSHA256 {
			return nil, media.New(media.ErrProtocol, "challenge", "", "challenge script integrity digest mismatch")
		}
	}

	stdoutBytes, err := solver.EvalRaw(ctx, program)
	if err != nil {
		return nil, err
	}

	var envelope subprocessEnvelope
	if err := json.Unmarshal(bytes.TrimSpace(stdoutBytes), &envelope); err != nil {
		return nil, media.Wrap(media.ErrProtocol, "challenge", "", fmt.Sprintf("%s returned invalid JSON", solver.Name()), err)
	}
	if envelope.Type == "error" {
		return nil, media.New(media.ErrProtocol, "challenge", "", envelope.Error)
	}
	if len(envelope.Responses) != len(requests) {
		return nil, media.New(media.ErrProtocol, "challenge", "", fmt.Sprintf("%s returned %d responses for %d requests", solver.Name(), len(envelope.Responses), len(requests)))
	}

	results := make([]ChallengeResult, len(requests))
	for index, response := range envelope.Responses {
		if response.Type == "error" {
			return nil, media.New(media.ErrProtocol, "challenge", requests[index].PlayerURL, response.Error)
		}
		results[index] = ChallengeResult{
			Kind:    requests[index].Kind,
			Outputs: response.Outputs,
			Backend: solver.Name(),
			Cached:  false,
		}
	}
	return results, nil
}

// EvalRaw runs scriptSource inside the sandboxed runtime and returns bounded stdout bytes.
func (solver *SubprocessSolver) EvalRaw(ctx context.Context, scriptSource string) ([]byte, error) {
	if !solver.Available() {
		return nil, media.New(media.ErrUnsupported, "challenge", "", fmt.Sprintf("runtime %s is not available", solver.Name()))
	}

	runContext, cancel := context.WithTimeout(ctx, solver.timeout)
	defer cancel()

	arguments, stdinPayload, cleanup, err := solver.buildCommand(scriptSource)
	if err != nil {
		return nil, err
	}
	defer cleanup()

	command := exec.CommandContext(runContext, solver.runtime.Path, arguments...)
	command.Env = scrubbedEnvironment()
	command.Cancel = func() error {
		if command.Process != nil {
			return command.Process.Kill()
		}
		return nil
	}
	if stdinPayload != "" {
		command.Stdin = strings.NewReader(stdinPayload)
	}

	stdoutPipe, err := command.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderrPipe, err := command.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := command.Start(); err != nil {
		return nil, media.Wrap(media.ErrExternalTool, "challenge", "", fmt.Sprintf("failed to start %s", solver.Name()), err)
	}

	stdoutBytes, stdoutErr := io.ReadAll(io.LimitReader(stdoutPipe, solver.maxOutputBytes+1))
	stderrBytes, _ := io.ReadAll(io.LimitReader(stderrPipe, 64<<10))
	waitErr := command.Wait()

	if errors.Is(runContext.Err(), context.Canceled) {
		return nil, media.Wrap(media.ErrCanceled, "challenge", "", fmt.Sprintf("%s execution canceled", solver.Name()), ctx.Err())
	}
	if errors.Is(runContext.Err(), context.DeadlineExceeded) {
		return nil, media.Wrap(media.ErrExhausted, "challenge", "", fmt.Sprintf("%s execution timed out after %s", solver.Name(), solver.timeout), runContext.Err())
	}
	if stdoutErr != nil {
		return nil, media.Wrap(media.ErrProtocol, "challenge", "", fmt.Sprintf("failed reading %s output", solver.Name()), stdoutErr)
	}
	if int64(len(stdoutBytes)) > solver.maxOutputBytes {
		return nil, media.New(media.ErrProtocol, "challenge", "", fmt.Sprintf("%s stdout exceeded %d bytes", solver.Name(), solver.maxOutputBytes))
	}
	if waitErr != nil {
		message := strings.TrimSpace(string(stderrBytes))
		if message == "" {
			message = waitErr.Error()
		}
		return nil, &media.Error{
			Kind:      media.ErrExternalTool,
			Retryable: true,
			Extractor: "challenge",
			Message:   fmt.Sprintf("%s exited with error: %s", solver.Name(), message),
			Cause:     waitErr,
		}
	}
	return stdoutBytes, nil
}

func (solver *SubprocessSolver) buildCommand(scriptSource string) ([]string, string, func(), error) {
	noop := func() {}
	switch solver.runtime.Kind {
	case RuntimeDeno:
		return []string{
			"run",
			"--ext=js",
			"--no-code-cache",
			"--no-prompt",
			"--no-remote",
			"--no-lock",
			"--node-modules-dir=none",
			"--no-config",
			"--no-npm",
			"--cached-only",
			"-",
		}, scriptSource, noop, nil
	case RuntimeNode:
		permissionFlag := "--permission"
		if solver.runtime.Major > 0 && (solver.runtime.Major < 23 || (solver.runtime.Major == 23 && solver.runtime.Minor < 5)) {
			permissionFlag = "--experimental-permission"
		}
		return []string{permissionFlag, "-"}, scriptSource, noop, nil
	case RuntimeQuickJS:
		tempDir, err := os.MkdirTemp("", "yt-dlu-qjs-*")
		if err != nil {
			return nil, "", noop, err
		}
		scriptPath := filepath.Join(tempDir, "solver.js")
		if err := os.WriteFile(scriptPath, []byte(scriptSource), 0o600); err != nil {
			_ = os.RemoveAll(tempDir)
			return nil, "", noop, err
		}
		cleanup := func() { _ = os.RemoveAll(tempDir) }
		return []string{"--script", scriptPath}, "", cleanup, nil
	case RuntimeBun:
		if !solver.allowBun {
			return nil, "", noop, media.New(media.ErrUnsupported, "challenge", "", "bun is disabled by default due to missing sandboxing")
		}
		return []string{"run", "-"}, scriptSource, noop, nil
	default:
		return nil, "", noop, media.New(media.ErrUnsupported, "challenge", "", fmt.Sprintf("unsupported runtime %q", solver.runtime.Kind))
	}
}

// scrubbedEnvironment returns a minimal environment containing no user secrets,
// API keys, proxies, or credentials.
func scrubbedEnvironment() []string {
	if runtime.GOOS == "windows" {
		systemRoot := os.Getenv("SystemRoot")
		if systemRoot == "" {
			systemRoot = `C:\Windows`
		}
		return []string{
			"SystemRoot=" + systemRoot,
			"NO_COLOR=1",
		}
	}
	return []string{
		"PATH=/usr/bin:/bin",
		"LC_ALL=C",
		"NO_COLOR=1",
	}
}

func probeVersion(binaryPath string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, binaryPath, "--version")
	command.Env = scrubbedEnvironment()
	output, err := command.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(output))
}

func parseSemver(version string) (int, int, int) {
	matches := semverPattern.FindStringSubmatch(version)
	if len(matches) < 4 {
		return 0, 0, 0
	}
	major, _ := strconv.Atoi(matches[1])
	minor, _ := strconv.Atoi(matches[2])
	patch, _ := strconv.Atoi(matches[3])
	return major, minor, patch
}
