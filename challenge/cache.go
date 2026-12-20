package challenge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/TheSlopMachine/yt-dlu/cache"
)

// CacheSchemaVersion bumps whenever cached plan or permutation layouts change.
const CacheSchemaVersion = 1

const (
	defaultResultTTL = 6 * time.Hour
	defaultPlanTTL   = 7 * 24 * time.Hour
	defaultScriptTTL = 24 * time.Hour
)

// CacheOptions configures a three-tier PlanCache.
type CacheOptions struct {
	Results       cache.Store
	Plans         cache.Store
	Scripts       cache.Store
	ResultTTL     time.Duration
	PlanTTL       time.Duration
	ScriptTTL     time.Duration
	SolverVersion string
	Clock         func() time.Time
}

// PlanCache manages versioned challenge results, compiled plans/permutations,
// and raw player scripts with singleflight coalescing and player invalidation.
type PlanCache struct {
	results       cache.Store
	plans         cache.Store
	scripts       cache.Store
	resultTTL     time.Duration
	planTTL       time.Duration
	scriptTTL     time.Duration
	solverVersion string
	clock         func() time.Time
	group         cache.Group

	mutex      sync.Mutex
	playerKeys map[string]map[string]struct{}
	planKeys   map[string]map[string]struct{}
	scriptKeys map[string]map[string]struct{}
}

// NewPlanCache constructs a bounded PlanCache with safe defaults.
func NewPlanCache(options CacheOptions) *PlanCache {
	results := options.Results
	if results == nil {
		results = cache.NewMemoryStore(cache.Options{
			MaxEntries: 4096,
			MaxBytes:   8 << 20,
			DefaultTTL: defaultResultTTL,
			Clock:      options.Clock,
		})
	}
	plans := options.Plans
	if plans == nil {
		plans = cache.NewMemoryStore(cache.Options{
			MaxEntries: 256,
			MaxBytes:   32 << 20,
			DefaultTTL: defaultPlanTTL,
			Clock:      options.Clock,
		})
	}
	scripts := options.Scripts
	if scripts == nil {
		scripts = cache.NewMemoryStore(cache.Options{
			MaxEntries: 8,
			MaxBytes:   64 << 20,
			DefaultTTL: defaultScriptTTL,
			Clock:      options.Clock,
		})
	}
	resultTTL := options.ResultTTL
	if resultTTL <= 0 {
		resultTTL = defaultResultTTL
	}
	planTTL := options.PlanTTL
	if planTTL <= 0 {
		planTTL = defaultPlanTTL
	}
	scriptTTL := options.ScriptTTL
	if scriptTTL <= 0 {
		scriptTTL = defaultScriptTTL
	}
	solverVersion := options.SolverVersion
	if solverVersion == "" {
		solverVersion = "1"
	}
	clock := options.Clock
	if clock == nil {
		clock = time.Now
	}
	return &PlanCache{
		results:       results,
		plans:         plans,
		scripts:       scripts,
		resultTTL:     resultTTL,
		planTTL:       planTTL,
		scriptTTL:     scriptTTL,
		solverVersion: solverVersion,
		clock:         clock,
		playerKeys:    make(map[string]map[string]struct{}),
		planKeys:      make(map[string]map[string]struct{}),
		scriptKeys:    make(map[string]map[string]struct{}),
	}
}

// GetResult looks up a cached transform output for (kind, playerID, input).
func (planCache *PlanCache) GetResult(kind ChallengeKind, playerID, input string) (string, bool) {
	key := planCache.resultKey(kind, playerID, input)
	entry, found := planCache.results.Get(key)
	if !found {
		return "", false
	}
	return string(entry.Value), true
}

// SetResult stores a transform output under the current schema and solver version.
func (planCache *PlanCache) SetResult(kind ChallengeKind, playerID, input, output string) {
	key := planCache.resultKey(kind, playerID, input)
	now := planCache.clock()
	planCache.results.Set(key, cache.Entry{
		Value:     []byte(output),
		StoredAt:  now,
		ExpiresAt: now.Add(planCache.resultTTL),
	})
	planCache.trackKey(planCache.playerKeys, playerID, key)
}

// GetPermutation loads a cached signature permutation vector for (playerID, specLength).
func (planCache *PlanCache) GetPermutation(playerID string, specLength int) ([]int, bool) {
	key := planCache.permutationKey(playerID, specLength)
	entry, found := planCache.plans.Get(key)
	if !found {
		return nil, false
	}
	var permutation []int
	if err := json.Unmarshal(entry.Value, &permutation); err != nil || len(permutation) != specLength {
		planCache.plans.Delete(key)
		return nil, false
	}
	return permutation, true
}

// SetPermutation stores a signature permutation vector for (playerID, specLength).
func (planCache *PlanCache) SetPermutation(playerID string, specLength int, permutation []int) error {
	if len(permutation) != specLength {
		return fmt.Errorf("challenge: permutation length %d does not match spec length %d", len(permutation), specLength)
	}
	encoded, err := json.Marshal(permutation)
	if err != nil {
		return err
	}
	key := planCache.permutationKey(playerID, specLength)
	now := planCache.clock()
	planCache.plans.Set(key, cache.Entry{
		Value:     encoded,
		StoredAt:  now,
		ExpiresAt: now.Add(planCache.planTTL),
	})
	planCache.trackKey(planCache.planKeys, playerID, key)
	return nil
}

// GetScript returns cached player script bytes for (playerID, variant).
func (planCache *PlanCache) GetScript(playerID, variant string) ([]byte, string, bool) {
	key := planCache.scriptKey(playerID, variant)
	entry, found := planCache.scripts.Get(key)
	if !found {
		return nil, "", false
	}
	return entry.Value, entry.ETag, true
}

// SetScript stores raw player script bytes and verifies/stores its SHA-256 digest.
func (planCache *PlanCache) SetScript(playerID, variant string, script []byte, etag string) {
	key := planCache.scriptKey(playerID, variant)
	now := planCache.clock()
	if etag == "" {
		sum := sha256.Sum256(script)
		etag = "sha256:" + hex.EncodeToString(sum[:])
	}
	planCache.scripts.Set(key, cache.Entry{
		Value:     script,
		ETag:      etag,
		StoredAt:  now,
		ExpiresAt: now.Add(planCache.scriptTTL),
	})
	planCache.trackKey(planCache.scriptKeys, playerID, key)
}

// Invalidate drops all cached results, permutations, and scripts for playerID.
// Call this on HTTP 403 or sustained CDN throttle detection before retrying.
func (planCache *PlanCache) Invalidate(playerID string) {
	planCache.mutex.Lock()
	resultKeys := planCache.playerKeys[playerID]
	delete(planCache.playerKeys, playerID)
	permKeys := planCache.planKeys[playerID]
	delete(planCache.planKeys, playerID)
	scriptKeys := planCache.scriptKeys[playerID]
	delete(planCache.scriptKeys, playerID)
	planCache.mutex.Unlock()

	for key := range resultKeys {
		planCache.results.Delete(key)
	}
	for key := range permKeys {
		planCache.plans.Delete(key)
	}
	for key := range scriptKeys {
		planCache.scripts.Delete(key)
	}
}

// DoSingleflight coalesces concurrent solve or player-fetch calls sharing key.
func (planCache *PlanCache) DoSingleflight(
	ctx context.Context,
	key string,
	function func(context.Context) (any, error),
) (any, bool, error) {
	return planCache.group.Do(ctx, key, function)
}

func (planCache *PlanCache) resultKey(kind ChallengeKind, playerID, input string) string {
	sum := sha256.Sum256([]byte(input))
	return fmt.Sprintf("v%d:%s:%s:%s:%s", CacheSchemaVersion, planCache.solverVersion, kind, playerID, hex.EncodeToString(sum[:]))
}

func (planCache *PlanCache) permutationKey(playerID string, specLength int) string {
	return fmt.Sprintf("perm:v%d:%s:%s:%d", CacheSchemaVersion, planCache.solverVersion, playerID, specLength)
}

func (planCache *PlanCache) scriptKey(playerID, variant string) string {
	return fmt.Sprintf("script:v%d:%s:%s", CacheSchemaVersion, playerID, variant)
}

func (planCache *PlanCache) trackKey(index map[string]map[string]struct{}, playerID, key string) {
	if playerID == "" {
		return
	}
	planCache.mutex.Lock()
	defer planCache.mutex.Unlock()
	bucket := index[playerID]
	if bucket == nil {
		bucket = make(map[string]struct{})
		index[playerID] = bucket
	}
	bucket[key] = struct{}{}
}
