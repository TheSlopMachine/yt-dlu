// Package parity parses a reference supportedsites.md file and compares it
// against registered yt-dlu extractors to generate deterministic JSON or
// Markdown coverage reports.
package parity

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"unicode"

	"github.com/TheSlopMachine/yt-dlu/extractor"
)

// ReferenceEntry represents one extractor bullet parsed from supportedsites.md.
type ReferenceEntry struct {
	Name        string `json:"name"`
	Family      string `json:"family"`
	Description string `json:"description,omitempty"`
	Broken      bool   `json:"broken,omitempty"`
}

// MatchRecord ties one reference entry to the yt-dlu extractor that covers it.
type MatchRecord struct {
	Reference ReferenceEntry `json:"reference"`
	Extractor string         `json:"extractor"`
	Reason    string         `json:"reason"`
}

// Report is the deterministic parity comparison result.
type Report struct {
	TotalReference  int              `json:"total_reference"`
	BrokenReference int              `json:"broken_reference"`
	MatchedCount    int              `json:"matched_count"`
	UnmatchedCount  int              `json:"unmatched_count"`
	CoveragePercent float64          `json:"coverage_percent"`
	RegisteredSites int              `json:"registered_sites"`
	Matched         []MatchRecord    `json:"matched"`
	TopGaps         []ReferenceEntry `json:"top_gaps"`
}

// ParseFile reads and parses a supportedsites.md file strictly read-only.
func ParseFile(path string) ([]ReferenceEntry, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open reference sites file: %w", err)
	}
	defer func() { _ = file.Close() }()
	return Parse(file)
}

// Parse extracts bullet entries of the form "- **Name**" or "- **Name**: Description".
func Parse(reader io.Reader) ([]ReferenceEntry, error) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 0, 64<<10), 1<<20)

	var entries []ReferenceEntry
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "- **") {
			continue
		}
		rest := strings.TrimPrefix(line, "- **")
		endBold := strings.Index(rest, "**")
		if endBold <= 0 {
			continue
		}
		name := cleanInvisible(strings.TrimSpace(rest[:endBold]))
		if name == "" {
			continue
		}
		description := strings.TrimSpace(strings.TrimPrefix(rest[endBold+2:], ":"))
		family, _, _ := strings.Cut(name, ":")
		family = cleanInvisible(strings.TrimSpace(family))
		broken := strings.Contains(strings.ToLower(description), "currently broken")

		entries = append(entries, ReferenceEntry{
			Name:        name,
			Family:      family,
			Description: description,
			Broken:      broken,
		})
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("scan reference sites: %w", err)
	}
	return entries, nil
}

// Compare computes coverage between reference entries and registered SiteInfo values.
// topGapLimit bounds TopGaps (0 or negative includes all unmatched entries).
func Compare(reference []ReferenceEntry, sites []extractor.SiteInfo, topGapLimit int) Report {
	byName := make(map[string]string, len(sites)*2)
	domains := make([]domainBinding, 0, len(sites)*2)

	for _, site := range sites {
		canonicalName := normalizeToken(site.Name)
		if canonicalName != "" && site.Name != "generic" {
			byName[canonicalName] = site.Name
		}
		for _, domain := range site.Domains {
			normalizedDomain := normalizeDomain(domain)
			if normalizedDomain == "" {
				continue
			}
			domains = append(domains, domainBinding{
				domain:    normalizedDomain,
				extractor: site.Name,
			})
			label, _, _ := strings.Cut(normalizedDomain, ".")
			if len(label) >= 3 {
				if _, exists := byName[normalizeToken(label)]; !exists {
					byName[normalizeToken(label)] = site.Name
				}
			}
		}
	}
	slices.SortFunc(domains, func(left, right domainBinding) int {
		if len(left.domain) != len(right.domain) {
			return len(right.domain) - len(left.domain)
		}
		return strings.Compare(left.domain, right.domain)
	})

	matched := make([]MatchRecord, 0)
	unmatched := make([]ReferenceEntry, 0)
	brokenCount := 0

	for _, entry := range reference {
		if entry.Broken {
			brokenCount++
		}
		if entry.Name == "generic" {
			matched = append(matched, MatchRecord{
				Reference: entry,
				Extractor: "generic",
				Reason:    "exact_name",
			})
			continue
		}
		extractorName, reason := matchEntry(entry, byName, domains)
		if extractorName != "" {
			matched = append(matched, MatchRecord{
				Reference: entry,
				Extractor: extractorName,
				Reason:    reason,
			})
		} else {
			unmatched = append(unmatched, entry)
		}
	}

	slices.SortFunc(matched, func(left, right MatchRecord) int {
		return strings.Compare(strings.ToLower(left.Reference.Name), strings.ToLower(right.Reference.Name))
	})
	slices.SortFunc(unmatched, func(left, right ReferenceEntry) int {
		return strings.Compare(strings.ToLower(left.Name), strings.ToLower(right.Name))
	})

	coverage := 0.0
	if len(reference) > 0 {
		coverage = float64(len(matched)) * 100.0 / float64(len(reference))
	}

	topGaps := unmatched
	if topGapLimit > 0 && len(topGaps) > topGapLimit {
		topGaps = topGaps[:topGapLimit]
	}

	return Report{
		TotalReference:  len(reference),
		BrokenReference: brokenCount,
		MatchedCount:    len(matched),
		UnmatchedCount:  len(unmatched),
		CoveragePercent: coverage,
		RegisteredSites: len(sites),
		Matched:         matched,
		TopGaps:         topGaps,
	}
}

type domainBinding struct {
	domain    string
	extractor string
}

func matchEntry(entry ReferenceEntry, byName map[string]string, domains []domainBinding) (string, string) {
	exactToken := normalizeToken(entry.Name)
	if found, ok := byName[exactToken]; ok {
		return found, "exact_name"
	}

	familyToken := normalizeToken(entry.Family)
	if found, ok := byName[familyToken]; ok {
		return found, "family_name"
	}

	candidateDomains := []string{
		normalizeDomain(entry.Name),
		normalizeDomain(entry.Family),
	}
	for _, candidate := range candidateDomains {
		if candidate == "" || !strings.Contains(candidate, ".") {
			continue
		}
		for _, binding := range domains {
			if candidate == binding.domain {
				return binding.extractor, "exact_domain"
			}
			if strings.HasSuffix(candidate, "."+binding.domain) {
				return binding.extractor, "subdomain"
			}
		}
	}

	lowerDescription := strings.ToLower(entry.Description)
	if lowerDescription != "" {
		for _, binding := range domains {
			if len(binding.domain) >= 4 && strings.Contains(lowerDescription, binding.domain) {
				return binding.extractor, "description_domain"
			}
		}
	}
	return "", ""
}

// MarshalJSON formats Report deterministically with indentation.
func (report Report) MarshalJSON() ([]byte, error) {
	type alias Report
	copied := alias(report)
	if copied.Matched == nil {
		copied.Matched = []MatchRecord{}
	}
	if copied.TopGaps == nil {
		copied.TopGaps = []ReferenceEntry{}
	}
	return json.Marshal(copied)
}

// FormatMarkdown renders a crisp, deterministic Markdown parity summary.
func (report Report) FormatMarkdown() string {
	var builder strings.Builder
	builder.WriteString("# yt-dlu Parity Summary\n\n")
	fmt.Fprintf(&builder, "- Reference entries: %d (%d marked broken upstream)\n", report.TotalReference, report.BrokenReference)
	fmt.Fprintf(&builder, "- Registered extractors: %d\n", report.RegisteredSites)
	fmt.Fprintf(&builder, "- Matched: %d (%.2f%%)\n", report.MatchedCount, report.CoveragePercent)
	fmt.Fprintf(&builder, "- Unmatched: %d\n\n", report.UnmatchedCount)

	builder.WriteString("## Matched\n\n")
	if len(report.Matched) == 0 {
		builder.WriteString("None.\n\n")
	} else {
		builder.WriteString("| Reference | Extractor | Match |\n")
		builder.WriteString("|---|---|---|\n")
		for _, record := range report.Matched {
			fmt.Fprintf(&builder, "| `%s` | `%s` | `%s` |\n", record.Reference.Name, record.Extractor, record.Reason)
		}
		builder.WriteString("\n")
	}

	builder.WriteString("## Top Gaps\n\n")
	if len(report.TopGaps) == 0 {
		builder.WriteString("None.\n")
	} else {
		builder.WriteString("| Reference | Family | Broken |\n")
		builder.WriteString("|---|---|---|\n")
		for _, gap := range report.TopGaps {
			broken := "no"
			if gap.Broken {
				broken = "yes"
			}
			fmt.Fprintf(&builder, "| `%s` | `%s` | %s |\n", gap.Name, gap.Family, broken)
		}
	}
	return builder.String()
}

func cleanInvisible(text string) string {
	var builder strings.Builder
	builder.Grow(len(text))
	for _, character := range text {
		if unicode.Is(unicode.Cf, character) {
			continue
		}
		builder.WriteRune(character)
	}
	return builder.String()
}

func normalizeToken(text string) string {
	cleaned := cleanInvisible(strings.ToLower(strings.TrimSpace(text)))
	var builder strings.Builder
	builder.Grow(len(cleaned))
	for _, character := range cleaned {
		if (character >= 'a' && character <= 'z') || (character >= '0' && character <= '9') {
			builder.WriteRune(character)
		}
	}
	return builder.String()
}

func normalizeDomain(text string) string {
	cleaned := cleanInvisible(strings.ToLower(strings.TrimSpace(text)))
	cleaned = strings.TrimPrefix(cleaned, "*.")
	cleaned = strings.TrimPrefix(cleaned, "www.")
	cleaned = strings.Trim(cleaned, ".")
	return cleaned
}
