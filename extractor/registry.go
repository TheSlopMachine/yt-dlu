package extractor

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"

	"github.com/TheSlopMachine/yt-dlu/media"
)

// GenericName is the canonical name of the fallback generic extractor.
const GenericName = "generic"

type entry struct {
	metadata SiteInfo
	factory  Factory
	priority int
	instance func() Extractor
}

// Registry routes URLs to registered extractors using a two-stage reverse-label
// host trie followed by priority-ordered Match calls.
// Zero global state is used; callers construct and pass Registry explicitly.
type Registry struct {
	mutex    sync.RWMutex
	byName   map[string]*entry
	trie     *hostTrieNode
	fallback []*entry
	generic  *entry
}

// NewRegistry returns an empty Registry ready for explicit registration.
func NewRegistry() *Registry {
	return &Registry{
		byName: make(map[string]*entry),
		trie:   newHostTrieNode(),
	}
}

// Register adds factory and metadata to the registry with default priority 0.
// The generic extractor (Name == "generic") is always placed last.
func (registry *Registry) Register(factory Factory, metadata SiteInfo) error {
	priority := 0
	if strings.EqualFold(metadata.Name, GenericName) {
		priority = math.MinInt
	}
	return registry.RegisterWithPriority(factory, metadata, priority)
}

// RegisterWithPriority adds factory with an explicit routing priority.
// Higher priority runs first on host-trie ties.
func (registry *Registry) RegisterWithPriority(factory Factory, metadata SiteInfo, priority int) error {
	if factory == nil {
		return media.New(media.ErrInvalidInput, metadata.Name, "", "extractor factory is nil")
	}
	name := strings.TrimSpace(metadata.Name)
	if name == "" {
		return media.New(media.ErrInvalidInput, "", "", "extractor name is empty")
	}
	metadata.Name = name
	if len(metadata.Domains) > 0 {
		copied := make([]string, len(metadata.Domains))
		copy(copied, metadata.Domains)
		metadata.Domains = copied
	}

	registry.mutex.Lock()
	defer registry.mutex.Unlock()
	if _, exists := registry.byName[name]; exists {
		return media.New(media.ErrConflict, name, "", fmt.Sprintf("extractor %q already registered", name))
	}

	registered := &entry{
		metadata: metadata,
		factory:  factory,
		priority: priority,
		instance: sync.OnceValue(factory),
	}
	registry.byName[name] = registered

	if strings.EqualFold(name, GenericName) {
		registry.generic = registered
		return nil
	}

	if len(metadata.Domains) == 0 {
		registry.fallback = append(registry.fallback, registered)
		sortEntries(registry.fallback)
		return nil
	}

	for _, domain := range metadata.Domains {
		registry.trie.insert(domain, registered)
	}
	return nil
}

// Match selects the highest-priority extractor matching rawURL.
// Stage 1 checks the reverse-label host trie; Stage 2 checks domainless fallback
// extractors; finally the generic extractor runs if registered.
func (registry *Registry) Match(rawURL string) (Extractor, Match, bool) {
	registry.mutex.RLock()
	hostname := parseHostname(rawURL)
	var hostCandidates []*entry
	if hostname != "" {
		hostCandidates = registry.trie.lookup(hostname)
	}
	fallbackCandidates := make([]*entry, len(registry.fallback))
	copy(fallbackCandidates, registry.fallback)
	genericCandidate := registry.generic
	registry.mutex.RUnlock()

	for _, candidate := range hostCandidates {
		instance := candidate.instance()
		if matched, ok := instance.Match(rawURL); ok {
			return instance, matched, true
		}
	}
	for _, candidate := range fallbackCandidates {
		instance := candidate.instance()
		if matched, ok := instance.Match(rawURL); ok {
			return instance, matched, true
		}
	}
	if genericCandidate != nil {
		instance := genericCandidate.instance()
		if matched, ok := instance.Match(rawURL); ok {
			return instance, matched, true
		}
	}
	return nil, Match{}, false
}

// Lookup returns the lazily constructed extractor with the given name.
func (registry *Registry) Lookup(name string) (Extractor, bool) {
	registry.mutex.RLock()
	registered, exists := registry.byName[strings.TrimSpace(name)]
	registry.mutex.RUnlock()
	if !exists {
		return nil, false
	}
	return registered.instance(), true
}

// Sites returns metadata for all registered extractors sorted by name.
func (registry *Registry) Sites() []SiteInfo {
	registry.mutex.RLock()
	sites := make([]SiteInfo, 0, len(registry.byName))
	for _, registered := range registry.byName {
		info := registered.metadata
		if len(info.Domains) > 0 {
			copied := make([]string, len(info.Domains))
			copy(copied, info.Domains)
			info.Domains = copied
		}
		sites = append(sites, info)
	}
	registry.mutex.RUnlock()

	sort.Slice(sites, func(left, right int) bool {
		return sites[left].Name < sites[right].Name
	})
	return sites
}
