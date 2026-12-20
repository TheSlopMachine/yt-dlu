package extractor

import (
	"net/url"
	"sort"
	"strings"
)

type hostTrieNode struct {
	children map[string]*hostTrieNode
	exact    []*entry
	wildcard []*entry
}

func newHostTrieNode() *hostTrieNode {
	return &hostTrieNode{}
}

func (node *hostTrieNode) insert(pattern string, registered *entry) {
	normalized := strings.ToLower(strings.TrimSpace(pattern))
	normalized = strings.TrimSuffix(normalized, ".")
	if normalized == "" {
		return
	}
	isWildcard := false
	if strings.HasPrefix(normalized, "*.") {
		isWildcard = true
		normalized = normalized[2:]
	}
	if normalized == "" {
		return
	}
	labels := splitReversedLabels(normalized)
	current := node
	for _, label := range labels {
		if current.children == nil {
			current.children = make(map[string]*hostTrieNode)
		}
		child, exists := current.children[label]
		if !exists {
			child = newHostTrieNode()
			current.children[label] = child
		}
		current = child
	}
	if isWildcard {
		current.wildcard = append(current.wildcard, registered)
		return
	}
	current.exact = append(current.exact, registered)
}

func (node *hostTrieNode) lookup(hostname string) []*entry {
	normalized := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(hostname), "."))
	if normalized == "" {
		return nil
	}
	labels := splitReversedLabels(normalized)
	current := node
	var candidates []*entry
	for index, label := range labels {
		child, exists := current.children[label]
		if !exists {
			break
		}
		current = child
		// Wildcard matches subdomains strictly (or the apex itself if desired).
		if len(current.wildcard) > 0 && index < len(labels)-1 {
			candidates = append(candidates, current.wildcard...)
		}
		if index == len(labels)-1 && len(current.exact) > 0 {
			candidates = append(candidates, current.exact...)
		}
	}
	if len(candidates) <= 1 {
		return candidates
	}
	return deduplicateAndSort(candidates)
}

func deduplicateAndSort(entries []*entry) []*entry {
	seen := make(map[string]struct{}, len(entries))
	unique := make([]*entry, 0, len(entries))
	for _, candidate := range entries {
		if _, exists := seen[candidate.metadata.Name]; exists {
			continue
		}
		seen[candidate.metadata.Name] = struct{}{}
		unique = append(unique, candidate)
	}
	sortEntries(unique)
	return unique
}

func sortEntries(entries []*entry) {
	sort.SliceStable(entries, func(left, right int) bool {
		if entries[left].priority != entries[right].priority {
			return entries[left].priority > entries[right].priority
		}
		return entries[left].metadata.Name < entries[right].metadata.Name
	})
}

func splitReversedLabels(hostname string) []string {
	parts := strings.Split(hostname, ".")
	for left, right := 0, len(parts)-1; left < right; left, right = left+1, right-1 {
		parts[left], parts[right] = parts[right], parts[left]
	}
	return parts
}

func parseHostname(rawURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	return strings.ToLower(parsed.Hostname())
}
