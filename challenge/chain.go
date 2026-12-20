package challenge

import (
	"context"
	"errors"

	"github.com/TheSlopMachine/yt-dlu/media"
)

// ChainOptions configures the default challenge fallback chain.
type ChainOptions struct {
	ExtractorName string
	Cache         *PlanCache
	AllowBun      bool
	Builder       ScriptBuilder
	PinnedSHA256  string
	ExtraSolvers  []ChallengeSolver
	Warnings      WarningReporter
}

// Chain executes ChallengeSolvers in deterministic priority order:
// native cache/plan fast-path -> extra/embedded solvers -> sandboxed external runtimes.
// If every backend declines or fails, it fails closed with a structured *media.Error.
type Chain struct {
	extractorName string
	cache         *PlanCache
	solvers       []ChallengeSolver
	warnings      WarningReporter
}

// NewChain constructs a Chain from an explicit ordered slice of solvers.
func NewChain(extractorName string, planCache *PlanCache, warnings WarningReporter, solvers ...ChallengeSolver) *Chain {
	filtered := make([]ChallengeSolver, 0, len(solvers))
	for _, solver := range solvers {
		if solver != nil {
			filtered = append(filtered, solver)
		}
	}
	return &Chain{
		extractorName: extractorName,
		cache:         planCache,
		solvers:       filtered,
		warnings:      warnings,
	}
}

// NewDefaultChain wires the native fast-path plus all detected sandboxed external runtimes.
// Bun is excluded unless options.AllowBun is explicitly true.
func NewDefaultChain(options ChainOptions) *Chain {
	solvers := make([]ChallengeSolver, 0, 5+len(options.ExtraSolvers))
	solvers = append(solvers, NewNativeSolver(options.Cache))
	solvers = append(solvers, options.ExtraSolvers...)

	if options.Builder == nil {
		if ejsSolver := NewEJSSolver(EJSOptions{
			PlanCache: options.Cache,
			AllowBun:  options.AllowBun,
		}); ejsSolver != nil {
			solvers = append(solvers, ejsSolver)
		}
	}

	for _, runtimeInfo := range DetectRuntimes() {
		if runtimeInfo.Kind == RuntimeBun && !options.AllowBun {
			continue
		}
		if options.Builder == nil {
			continue
		}
		solvers = append(solvers, NewSubprocessSolver(SubprocessOptions{
			Runtime:      runtimeInfo,
			AllowBun:     options.AllowBun,
			PinnedSHA256: options.PinnedSHA256,
			Builder:      options.Builder,
		}))
	}
	return NewChain(options.ExtractorName, options.Cache, options.Warnings, solvers...)
}

// Name returns the chain identifier.
func (*Chain) Name() string { return "challenge-chain" }

// Capabilities aggregates capabilities across registered available solvers.
func (chain *Chain) Capabilities() SolverCapabilities {
	capabilities := SolverCapabilities{
		Kinds:     []ChallengeKind{KindSignature, KindThrottleN, KindCustom},
		Sandboxed: true,
	}
	for _, solver := range chain.solvers {
		if !solver.Available() {
			continue
		}
		solverCaps := solver.Capabilities()
		if solverCaps.SupportsScriptEvaluation {
			capabilities.SupportsScriptEvaluation = true
		}
		if solverCaps.RequiresExternalRuntime {
			capabilities.RequiresExternalRuntime = true
		}
		if !solverCaps.Sandboxed {
			capabilities.Sandboxed = false
		}
	}
	return capabilities
}

// Supports reports whether any available solver handles kind.
func (chain *Chain) Supports(kind ChallengeKind) bool {
	for _, solver := range chain.solvers {
		if solver.Available() && solver.Supports(kind) {
			return true
		}
	}
	return false
}

// Available reports whether at least one solver is available.
func (chain *Chain) Available() bool {
	for _, solver := range chain.solvers {
		if solver.Available() {
			return true
		}
	}
	return false
}

// Close closes every solver in the chain and joins any errors.
func (chain *Chain) Close() error {
	var joined error
	for _, solver := range chain.solvers {
		if err := solver.Close(); err != nil {
			joined = errors.Join(joined, err)
		}
	}
	return joined
}

// Solve walks solvers in priority order, caching successful outputs into PlanCache.
// Context cancellation stops immediately with media.ErrCanceled.
func (chain *Chain) Solve(ctx context.Context, requests []ChallengeRequest) ([]ChallengeResult, error) {
	if len(requests) == 0 {
		return nil, nil
	}
	var attempts []BackendAttempt
	var lastErr error

	for _, solver := range chain.solvers {
		if err := ctx.Err(); err != nil {
			return nil, media.Wrap(media.ErrCanceled, chain.extractorName, requests[0].PlayerURL, "challenge solving canceled", err)
		}
		if !solver.Available() {
			attempts = append(attempts, BackendAttempt{Name: solver.Name(), Status: "unavailable"})
			continue
		}
		if !solverSupportsAll(solver, requests) {
			attempts = append(attempts, BackendAttempt{Name: solver.Name(), Status: "unsupported"})
			continue
		}

		results, err := solver.Solve(ctx, requests)
		if err == nil {
			chain.storeResults(requests, results)
			return results, nil
		}
		if errors.Is(err, media.ErrCanceled) || errors.Is(err, context.Canceled) {
			return nil, err
		}
		status := "failed"
		if errors.Is(err, media.ErrUnsupported) {
			status = "miss"
		}
		attempts = append(attempts, BackendAttempt{
			Name:   solver.Name(),
			Status: status,
			Reason: err.Error(),
		})
		lastErr = err
		if status == "failed" {
			EmitWarning(chain.warnings, chain.extractorName, requests[0].PlayerURL, solver.Name()+" failed: "+err.Error())
		}
	}

	return nil, NewChallengeError(
		media.ErrUnsupported,
		chain.extractorName,
		requests[0].Kind,
		requests[0].PlayerID,
		attempts,
		"",
		lastErr,
	)
}

func (chain *Chain) storeResults(requests []ChallengeRequest, results []ChallengeResult) {
	if chain.cache == nil || len(requests) != len(results) {
		return
	}
	for index, result := range results {
		if result.Cached {
			continue
		}
		request := requests[index]
		for input, output := range result.Outputs {
			chain.cache.SetResult(request.Kind, request.PlayerID, input, output)
		}
	}
}

func solverSupportsAll(solver ChallengeSolver, requests []ChallengeRequest) bool {
	for _, request := range requests {
		if !solver.Supports(request.Kind) {
			return false
		}
	}
	return true
}
