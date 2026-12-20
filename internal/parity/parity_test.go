package parity_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/extractor/builtin"
	"github.com/TheSlopMachine/yt-dlu/internal/parity"
)

func TestParseAndCompareSynthetic(t *testing.T) {
	fixture := strings.Join([]string{
		"# Supported sites",
		"",
		" - **youtube**: YouTube",
		" - **youtube:tab**: YouTube playlists",
		" - **abc.net.au:\u200biview**: ABC iView",
		" - **video.example.org**: Subdomain entry",
		" - **BrokenSite**: (**Currently broken**)",
		" - **MissingSite**: Some description",
		" - **generic**",
	}, "\n")

	entries, err := parity.Parse(strings.NewReader(fixture))
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if len(entries) != 7 {
		t.Fatalf("expected 7 entries, got %d", len(entries))
	}
	if entries[2].Name != "abc.net.au:iview" {
		t.Fatalf("expected zero-width space stripped, got %q", entries[2].Name)
	}
	if !entries[4].Broken {
		t.Fatal("expected BrokenSite flagged as broken")
	}

	sites := []extractor.SiteInfo{
		{Name: "youtube", Domains: []string{"youtube.com", "youtu.be"}},
		{Name: "example", Domains: []string{"example.org"}},
		{Name: "generic"},
	}

	report := parity.Compare(entries, sites, 2)
	if report.TotalReference != 7 {
		t.Fatalf("expected TotalReference=7, got %d", report.TotalReference)
	}
	if report.BrokenReference != 1 {
		t.Fatalf("expected BrokenReference=1, got %d", report.BrokenReference)
	}
	if report.MatchedCount != 4 {
		t.Fatalf("expected MatchedCount=4, got %d (matched=%+v)", report.MatchedCount, report.Matched)
	}
	if report.UnmatchedCount != 3 {
		t.Fatalf("expected UnmatchedCount=3, got %d", report.UnmatchedCount)
	}
	if len(report.TopGaps) != 2 {
		t.Fatalf("expected TopGaps capped to 2, got %d", len(report.TopGaps))
	}

	encoded, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("Marshal JSON failed: %v", err)
	}
	if !strings.Contains(string(encoded), `"coverage_percent"`) {
		t.Fatalf("expected coverage_percent in JSON output: %s", string(encoded))
	}

	markdown := report.FormatMarkdown()
	if !strings.Contains(markdown, "# yt-dlu Parity Summary") || !strings.Contains(markdown, "youtube:tab") {
		t.Fatalf("unexpected markdown output:\n%s", markdown)
	}
}

func TestCompareWithBuiltinRegistry(t *testing.T) {
	registry := extractor.NewRegistry()
	if err := builtin.RegisterAll(registry); err != nil {
		t.Fatalf("RegisterAll failed: %v", err)
	}
	sites := registry.Sites()
	entries, err := parity.Parse(strings.NewReader(" - **youtube**\n - **vimeo**\n - **twitch:vod**\n - **archive.org**\n - **unknownsite**\n"))
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	report := parity.Compare(entries, sites, 10)
	if report.MatchedCount < 3 {
		t.Fatalf("expected built-in registry to match core sites, got %+v", report.Matched)
	}
	if report.UnmatchedCount < 1 {
		t.Fatal("expected unknownsite unmatched")
	}
}
