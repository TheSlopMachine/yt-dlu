package challenge_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TheSlopMachine/yt-dlu/challenge"
	"github.com/TheSlopMachine/yt-dlu/media"
)

func TestPlanCacheAndInvalidation(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	planCache := challenge.NewPlanCache(challenge.CacheOptions{
		ResultTTL:     time.Minute,
		PlanTTL:       time.Hour,
		ScriptTTL:     time.Hour,
		SolverVersion: "v1",
		Clock:         clock,
	})

	planCache.SetResult(challenge.KindThrottleN, "playerA", "abc", "xyz")
	planCache.SetResult(challenge.KindThrottleN, "playerB", "abc", "other")
	if err := planCache.SetPermutation("playerA", 4, []int{3, 2, 1, 0}); err != nil {
		t.Fatalf("SetPermutation: %v", err)
	}
	planCache.SetScript("playerA", "base", []byte("console.log(1)"), "")

	if got, ok := planCache.GetResult(challenge.KindThrottleN, "playerA", "abc"); !ok || got != "xyz" {
		t.Fatalf("GetResult = (%q, %v), want (xyz, true)", got, ok)
	}
	if perm, ok := planCache.GetPermutation("playerA", 4); !ok || len(perm) != 4 || perm[0] != 3 {
		t.Fatalf("GetPermutation = (%v, %v)", perm, ok)
	}
	if script, etag, ok := planCache.GetScript("playerA", "base"); !ok || string(script) != "console.log(1)" || !strings.HasPrefix(etag, "sha256:") {
		t.Fatalf("GetScript = (%q, %q, %v)", string(script), etag, ok)
	}

	// Version isolation.
	otherVersion := challenge.NewPlanCache(challenge.CacheOptions{
		Results:       nil,
		SolverVersion: "v2",
		Clock:         clock,
	})
	if _, ok := otherVersion.GetResult(challenge.KindThrottleN, "playerA", "abc"); ok {
		t.Fatal("expected separate cache to miss")
	}

	// Invalidate wipes only playerA across all three tiers.
	planCache.Invalidate("playerA")
	if _, ok := planCache.GetResult(challenge.KindThrottleN, "playerA", "abc"); ok {
		t.Fatal("expected playerA result to be invalidated")
	}
	if _, ok := planCache.GetPermutation("playerA", 4); ok {
		t.Fatal("expected playerA permutation to be invalidated")
	}
	if _, _, ok := planCache.GetScript("playerA", "base"); ok {
		t.Fatal("expected playerA script to be invalidated")
	}
	if got, ok := planCache.GetResult(challenge.KindThrottleN, "playerB", "abc"); !ok || got != "other" {
		t.Fatalf("expected playerB cache entry intact, got (%q, %v)", got, ok)
	}
}

func TestPlanCacheSingleflight(t *testing.T) {
	planCache := challenge.NewPlanCache(challenge.CacheOptions{})
	var executions atomic.Int32
	var waitGroup sync.WaitGroup
	for index := 0; index < 8; index++ {
		waitGroup.Add(1)
		go func() {
			defer waitGroup.Done()
			value, _, err := planCache.DoSingleflight(context.Background(), "player:1", func(ctx context.Context) (any, error) {
				executions.Add(1)
				time.Sleep(25 * time.Millisecond)
				return "shared", nil
			})
			if err != nil || value != "shared" {
				t.Errorf("singleflight unexpected result: (%v, %v)", value, err)
			}
		}()
	}
	waitGroup.Wait()
	if executions.Load() != 1 {
		t.Fatalf("expected 1 singleflight execution, got %d", executions.Load())
	}
}

func TestNativePlanAndPermutation(t *testing.T) {
	plan := challenge.Plan{
		PlayerID: "p1",
		Operations: []challenge.Operation{
			{Op: challenge.OpSwap, Value: 3},
			{Op: challenge.OpReverse},
			{Op: challenge.OpSplice, Value: 1},
		},
	}

	got, err := challenge.ApplyPlan("abcdef", plan)
	if err != nil {
		t.Fatalf("ApplyPlan: %v", err)
	}
	// swap(0,3): "dbcaef" -> reverse: "feacbd" -> splice(1): "eacbd"
	if got != "eacbd" {
		t.Fatalf("ApplyPlan = %q, want eacbd", got)
	}

	probe := challenge.ProbeInput(6)
	probeOut, err := challenge.ApplyPlan(probe, plan)
	if err != nil {
		t.Fatalf("ApplyPlan(probe): %v", err)
	}
	permutation, err := challenge.ExtractPermutation(probeOut, 6)
	if err != nil {
		t.Fatalf("ExtractPermutation: %v", err)
	}
	permuted, err := challenge.ApplyPermutation("abcdef", permutation)
	if err != nil || permuted != got {
		t.Fatalf("ApplyPermutation = (%q, %v), want %q", permuted, err, got)
	}

	// Invalid opcode and negative offset must fail closed.
	if _, err := challenge.ApplyPlan("abc", challenge.Plan{Operations: []challenge.Operation{{Op: 99}}}); err == nil {
		t.Fatal("expected error for unknown opcode")
	}
	if _, err := challenge.ApplyPlan("abc", challenge.Plan{Operations: []challenge.Operation{{Op: challenge.OpSplice, Value: -1}}}); err == nil {
		t.Fatal("expected error for negative splice offset")
	}
}

type fakeSolver struct {
	name      string
	available bool
	solve     func(ctx context.Context, requests []challenge.ChallengeRequest) ([]challenge.ChallengeResult, error)
}

func (solver fakeSolver) Name() string { return solver.name }
func (solver fakeSolver) Capabilities() challenge.SolverCapabilities {
	return challenge.SolverCapabilities{Kinds: []challenge.ChallengeKind{challenge.KindThrottleN, challenge.KindSignature}, Sandboxed: true}
}
func (solver fakeSolver) Supports(kind challenge.ChallengeKind) bool { return true }
func (solver fakeSolver) Available() bool                            { return solver.available }
func (solver fakeSolver) Solve(ctx context.Context, requests []challenge.ChallengeRequest) ([]challenge.ChallengeResult, error) {
	return solver.solve(ctx, requests)
}
func (solver fakeSolver) Close() error { return nil }

func TestChainFallbackCachingAndFailClosed(t *testing.T) {
	planCache := challenge.NewPlanCache(challenge.CacheOptions{})
	native := challenge.NewNativeSolver(planCache)

	var fallbackCalls atomic.Int32
	var warnings []media.Event
	fallback := fakeSolver{
		name:      "stub-js",
		available: true,
		solve: func(ctx context.Context, requests []challenge.ChallengeRequest) ([]challenge.ChallengeResult, error) {
			fallbackCalls.Add(1)
			return []challenge.ChallengeResult{{
				Kind:    requests[0].Kind,
				Outputs: map[string]string{"raw-n": "solved-n"},
				Backend: "stub-js",
			}}, nil
		},
	}

	chain := challenge.NewChain("youtube", planCache, func(event media.Event) {
		warnings = append(warnings, event)
	}, native, fallback)

	request := []challenge.ChallengeRequest{{
		Kind:      challenge.KindThrottleN,
		PlayerID:  "pl1",
		PlayerURL: "https://www.youtube.com/s/player/pl1/base.js",
		Inputs:    []string{"raw-n"},
	}}

	results, err := chain.Solve(context.Background(), request)
	if err != nil {
		t.Fatalf("first Solve: %v", err)
	}
	if results[0].Outputs["raw-n"] != "solved-n" || results[0].Backend != "stub-js" {
		t.Fatalf("unexpected first result: %+v", results[0])
	}

	// Second call must hit native cache without calling fallback again.
	results, err = chain.Solve(context.Background(), request)
	if err != nil {
		t.Fatalf("second Solve: %v", err)
	}
	if !results[0].Cached || results[0].Backend != "native-cache" || fallbackCalls.Load() != 1 {
		t.Fatalf("expected cache hit with 1 fallback call, got cached=%v backend=%s calls=%d", results[0].Cached, results[0].Backend, fallbackCalls.Load())
	}

	// All backends failing returns fail-closed *media.Error with Hint and warning event.
	failingChain := challenge.NewChain("youtube", nil, func(event media.Event) {
		warnings = append(warnings, event)
	}, fakeSolver{
		name:      "broken",
		available: true,
		solve: func(ctx context.Context, requests []challenge.ChallengeRequest) ([]challenge.ChallengeResult, error) {
			return nil, media.New(media.ErrProtocol, "challenge", "", "unknown AST shape")
		},
	})
	_, err = failingChain.Solve(context.Background(), request)
	var mediaErr *media.Error
	if !errors.Is(err, media.ErrUnsupported) || !errors.As(err, &mediaErr) || mediaErr.Hint == "" {
		t.Fatalf("expected fail-closed *media.Error with Hint, got %v", err)
	}
	if len(warnings) == 0 {
		t.Fatal("expected warning event to be emitted on backend failure")
	}

	// Context cancellation stops immediately.
	canceledContext, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := chain.Solve(canceledContext, request); !errors.Is(err, media.ErrCanceled) {
		t.Fatalf("expected ErrCanceled, got %v", err)
	}
}

func TestSubprocessGuardsAndBunPolicy(t *testing.T) {
	bunSolver := challenge.NewSubprocessSolver(challenge.SubprocessOptions{
		Runtime:  challenge.RuntimeInfo{Kind: challenge.RuntimeBun, Path: "bun"},
		AllowBun: false,
	})
	if bunSolver.Available() {
		t.Fatal("expected bun to be disabled by default")
	}

	program := `console.log(JSON.stringify({type:"ok",responses:[]}));`
	wrongSum := sha256.Sum256([]byte("other"))
	pinnedSolver := challenge.NewSubprocessSolver(challenge.SubprocessOptions{
		Runtime:      challenge.RuntimeInfo{Kind: challenge.RuntimeDeno, Path: "deno"},
		PinnedSHA256: hex.EncodeToString(wrongSum[:]),
		Builder:      func(requests []challenge.ChallengeRequest) (string, error) { return program, nil },
	})
	if _, err := pinnedSolver.Solve(context.Background(), []challenge.ChallengeRequest{{Kind: challenge.KindCustom}}); !errors.Is(err, media.ErrProtocol) {
		t.Fatalf("expected ErrProtocol on digest mismatch, got %v", err)
	}
}

func TestRealRuntimesSmokeAndEnvScrub(t *testing.T) {
	t.Setenv("YT_DLU_TEST_SECRET", "must-not-leak")

	runtimes := challenge.DetectRuntimes()
	if len(runtimes) == 0 {
		t.Skip("no external JS runtime installed")
	}

	tested := 0
	for _, info := range runtimes {
		if info.Kind != challenge.RuntimeDeno && info.Kind != challenge.RuntimeNode {
			continue
		}
		tested++
		t.Run(string(info.Kind), func(t *testing.T) {
			builder := func(requests []challenge.ChallengeRequest) (string, error) {
				if info.Kind == challenge.RuntimeDeno {
					// Deno throws PermissionDenied if reading env without --allow-env; catch cleanly.
					return `
						let leaked = "none";
						try { leaked = Deno.env.get("YT_DLU_TEST_SECRET") || "none"; } catch (_) { leaked = "denied"; }
						console.log(JSON.stringify({
							type: "ok",
							responses: [{ type: "ok", outputs: { "abc": "cba", "env": leaked } }]
						}));
					`, nil
				}
				return `
					const leaked = (typeof process !== "undefined" && process.env && process.env.YT_DLU_TEST_SECRET) || "none";
					console.log(JSON.stringify({
						type: "ok",
						responses: [{ type: "ok", outputs: { "abc": "cba", "env": leaked } }]
					}));
				`, nil
			}
			solver := challenge.NewSubprocessSolver(challenge.SubprocessOptions{
				Runtime: info,
				Timeout: 5 * time.Second,
				Builder: builder,
			})
			results, err := solver.Solve(context.Background(), []challenge.ChallengeRequest{{
				Kind:     challenge.KindThrottleN,
				PlayerID: "smoke",
				Inputs:   []string{"abc"},
			}})
			if err != nil {
				t.Fatalf("%s Solve() failed: %v", info.Kind, err)
			}
			if results[0].Outputs["abc"] != "cba" {
				t.Fatalf("unexpected output: %+v", results[0].Outputs)
			}
			if results[0].Outputs["env"] == "must-not-leak" {
				t.Fatalf("%s leaked YT_DLU_TEST_SECRET into sandbox", info.Kind)
			}
		})
	}
	if tested == 0 {
		t.Skip("neither deno nor node installed")
	}
}

func TestSubprocessTimeout(t *testing.T) {
	var chosen *challenge.RuntimeInfo
	for _, info := range challenge.DetectRuntimes() {
		if info.Kind == challenge.RuntimeDeno || info.Kind == challenge.RuntimeNode {
			candidate := info
			chosen = &candidate
			break
		}
	}
	if chosen == nil {
		t.Skip("no deno/node runtime installed")
	}
	solver := challenge.NewSubprocessSolver(challenge.SubprocessOptions{
		Runtime: *chosen,
		Timeout: 200 * time.Millisecond,
	})
	_, err := solver.EvalRaw(context.Background(), fmt.Sprintf("const start = Date.now(); while (Date.now() - start < 5000) {}"))
	if !errors.Is(err, media.ErrExhausted) {
		t.Fatalf("expected ErrExhausted on timeout, got %v", err)
	}
}
