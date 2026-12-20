package challenge

import (
	"context"
	"fmt"
	"sync"

	"github.com/TheSlopMachine/yt-dlu/media"
)

// MaxPlanOperations bounds native opcode execution to guarantee fast termination.
const MaxPlanOperations = 1024

// Opcode identifies a safe, pure byte/rune transform operation.
type Opcode uint8

const (
	// OpReverse reverses the rune slice in place.
	OpReverse Opcode = iota + 1
	// OpSwap swaps element 0 with element (Value % len).
	OpSwap
	// OpSplice removes the first Value elements (clamped when Value >= len).
	OpSplice
	// OpSlice keeps elements starting at Value (clamped to empty when Value >= len).
	OpSlice
)

// Operation is one bounded transform step in a native signature Plan.
type Operation struct {
	Op    Opcode
	Value int
}

// Plan stores a declarative sequence of safe signature transform operations.
type Plan struct {
	PlayerID   string
	Operations []Operation
}

// ApplyPlan executes a bounded native transform plan with zero dynamic eval.
func ApplyPlan(input string, plan Plan) (string, error) {
	if len(plan.Operations) > MaxPlanOperations {
		return "", fmt.Errorf("challenge: plan exceeds max operations (%d)", MaxPlanOperations)
	}
	runes := []rune(input)
	for index, step := range plan.Operations {
		switch step.Op {
		case OpReverse:
			for left, right := 0, len(runes)-1; left < right; left, right = left+1, right-1 {
				runes[left], runes[right] = runes[right], runes[left]
			}
		case OpSwap:
			if len(runes) == 0 {
				continue
			}
			target := step.Value % len(runes)
			if target < 0 {
				target += len(runes)
			}
			runes[0], runes[target] = runes[target], runes[0]
		case OpSplice, OpSlice:
			if step.Value < 0 {
				return "", fmt.Errorf("challenge: negative slice offset at op %d", index)
			}
			if step.Value >= len(runes) {
				runes = runes[:0]
				continue
			}
			runes = runes[step.Value:]
		default:
			return "", fmt.Errorf("challenge: unknown opcode %d at op %d", step.Op, index)
		}
	}
	return string(runes), nil
}

// ProbeInput constructs a distinct-rune probe string of the requested length
// so a single challenge evaluation yields a reusable index permutation.
func ProbeInput(length int) string {
	runes := make([]rune, length)
	for index := 0; index < length; index++ {
		runes[index] = rune(index)
	}
	return string(runes)
}

// ExtractPermutation decodes the index map returned for a ProbeInput call.
func ExtractPermutation(probeOutput string, expectedLength int) ([]int, error) {
	runes := []rune(probeOutput)
	permutation := make([]int, len(runes))
	for index, value := range runes {
		position := int(value)
		if position < 0 || position >= expectedLength {
			return nil, fmt.Errorf("challenge: permutation index %d out of range [0,%d)", position, expectedLength)
		}
		permutation[index] = position
	}
	return permutation, nil
}

// ApplyPermutation applies a cached index permutation to input in nanoseconds.
func ApplyPermutation(input string, permutation []int) (string, error) {
	source := []rune(input)
	output := make([]rune, len(permutation))
	for index, sourceIndex := range permutation {
		if sourceIndex < 0 || sourceIndex >= len(source) {
			return "", fmt.Errorf("challenge: permutation index %d out of bounds for input length %d", sourceIndex, len(source))
		}
		output[index] = source[sourceIndex]
	}
	return string(output), nil
}

// NativeSolver answers challenges purely in Go using cached results, cached
// signature permutations, and explicitly registered native Plans.
type NativeSolver struct {
	cache *PlanCache
	mutex sync.RWMutex
	plans map[string]Plan
}

// NewNativeSolver constructs a fast-path native solver backed by cache.
func NewNativeSolver(planCache *PlanCache) *NativeSolver {
	return &NativeSolver{
		cache: planCache,
		plans: make(map[string]Plan),
	}
}

// RegisterPlan registers a declarative opcode plan for a known player version.
func (solver *NativeSolver) RegisterPlan(plan Plan) {
	solver.mutex.Lock()
	defer solver.mutex.Unlock()
	copied := Plan{
		PlayerID:   plan.PlayerID,
		Operations: append([]Operation(nil), plan.Operations...),
	}
	solver.plans[plan.PlayerID] = copied
}

// Name returns the solver diagnostic identifier.
func (*NativeSolver) Name() string { return "native-cache" }

// Capabilities reports that the native solver requires no external runtime.
func (*NativeSolver) Capabilities() SolverCapabilities {
	return SolverCapabilities{
		Kinds:                    []ChallengeKind{KindSignature, KindThrottleN, KindCustom},
		RequiresExternalRuntime:  false,
		SupportsScriptEvaluation: false,
		Sandboxed:                true,
	}
}

// Supports reports support for all challenge kinds when cached or registered.
func (*NativeSolver) Supports(kind ChallengeKind) bool {
	return kind == KindSignature || kind == KindThrottleN || kind == KindCustom
}

// Available is always true because the native solver uses only Go stdlib.
func (*NativeSolver) Available() bool { return true }

// Close is a no-op for the native solver.
func (*NativeSolver) Close() error { return nil }

// Solve answers requests only when every input can be resolved from cache,
// permutation vector, or a registered native Plan. Otherwise it returns
// media.ErrUnsupported so the fallback chain advances to the next backend.
func (solver *NativeSolver) Solve(ctx context.Context, requests []ChallengeRequest) ([]ChallengeResult, error) {
	results := make([]ChallengeResult, 0, len(requests))
	for _, request := range requests {
		if err := ctx.Err(); err != nil {
			return nil, media.Wrap(media.ErrCanceled, "challenge", request.PlayerURL, "context canceled", err)
		}
		outputs := make(map[string]string, len(request.Inputs))
		allCached := true
		for _, input := range request.Inputs {
			if solver.cache != nil && !request.BypassCache {
				if cached, ok := solver.cache.GetResult(request.Kind, request.PlayerID, input); ok {
					outputs[input] = cached
					continue
				}
			}
			allCached = false
			if request.Kind == KindSignature {
				if solver.cache != nil && !request.BypassCache {
					inputLength := len([]rune(input))
					if permutation, ok := solver.cache.GetPermutation(request.PlayerID, inputLength); ok {
						solved, err := ApplyPermutation(input, permutation)
						if err == nil {
							outputs[input] = solved
							solver.cache.SetResult(request.Kind, request.PlayerID, input, solved)
							continue
						}
					}
				}
				if plan, ok := solver.lookupPlan(request.PlayerID); ok {
					solved, err := ApplyPlan(input, plan)
					if err != nil {
						return nil, media.Wrap(media.ErrProtocol, "challenge", request.PlayerURL, "native plan execution failed", err)
					}
					outputs[input] = solved
					if solver.cache != nil {
						solver.cache.SetResult(request.Kind, request.PlayerID, input, solved)
					}
					continue
				}
			}
			return nil, media.New(media.ErrUnsupported, "challenge", request.PlayerURL, "cache miss in native fast-path")
		}
		results = append(results, ChallengeResult{
			Kind:    request.Kind,
			Outputs: outputs,
			Backend: solver.Name(),
			Cached:  allCached,
		})
	}
	return results, nil
}

func (solver *NativeSolver) lookupPlan(playerID string) (Plan, bool) {
	solver.mutex.RLock()
	defer solver.mutex.RUnlock()
	plan, ok := solver.plans[playerID]
	return plan, ok
}
