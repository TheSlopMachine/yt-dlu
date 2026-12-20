package template_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TheSlopMachine/yt-dlu/template"
)

func TestParseAndRender(t *testing.T) {
	compiled, err := template.Parse("{{uploader}}/{{title}} [{{id}}].{{extension}}")
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if fields := compiled.Fields(); strings.Join(fields, ",") != "uploader,title,id,extension" {
		t.Fatalf("unexpected fields: %v", fields)
	}

	rendered, err := compiled.Render(map[string]string{
		"uploader":  "Alice/Bob",
		"title":     "What: A? Great* Video",
		"id":        "abc123",
		"extension": "mkv",
	}, template.DefaultOptions())
	if err != nil {
		t.Fatalf("Render failed: %v", err)
	}
	want := "Alice_Bob/What_ A_ Great_ Video [abc123].mkv"
	if rendered != want {
		t.Fatalf("got %q, want %q", rendered, want)
	}
}

func TestSecurityAndCrossPlatformSanitization(t *testing.T) {
	invalidExpressions := []string{
		"",
		"/etc/passwd",
		`C:\Windows\System32\{{id}}`,
		"{{unclosed",
		"bad}}",
		"{{}}",
		"{{bad-name}}",
	}
	for _, expression := range invalidExpressions {
		if _, err := template.Parse(expression); !errors.Is(err, template.ErrInvalidTemplate) {
			t.Errorf("Parse(%q): expected ErrInvalidTemplate, got %v", expression, err)
		}
	}

	traversal, err := template.Parse("../escape/{{id}}.mp4")
	if err != nil {
		t.Fatalf("Parse traversal literal: %v", err)
	}
	if _, err := traversal.Render(map[string]string{"id": "1"}, template.DefaultOptions()); !errors.Is(err, template.ErrInvalidTemplate) {
		t.Fatalf("expected ErrInvalidTemplate for traversal literal, got %v", err)
	}

	if got := template.SanitizeComponent("CON.mp4", template.DefaultOptions()); got != "_CON.mp4" {
		t.Fatalf("expected _CON.mp4 for Windows reserved name, got %q", got)
	}
	if got := template.SanitizeComponent("trail...  ", template.DefaultOptions()); got != "trail" {
		t.Fatalf("expected trimmed trailing dots/spaces, got %q", got)
	}
	normalized := template.SanitizeComponent("raw", template.Options{
		Normalizer: strings.ToUpper,
	})
	if normalized != "RAW" {
		t.Fatalf("expected Normalizer hook applied, got %q", normalized)
	}

	longName := strings.Repeat("a", 250) + ".mp4"
	clamped := template.SanitizeComponent(longName, template.Options{MaxComponentBytes: 40})
	if len(clamped) > 40 || !strings.HasSuffix(clamped, ".mp4") {
		t.Fatalf("expected clamped name <=40 bytes preserving .mp4, got %q (len=%d)", clamped, len(clamped))
	}
}

func TestWriteFileAtomic(t *testing.T) {
	directory := t.TempDir()
	destination := filepath.Join(directory, "nested", "output.txt")
	if err := template.WriteFileAtomic(destination, []byte("hello"), 0o644); err != nil {
		t.Fatalf("WriteFileAtomic failed: %v", err)
	}
	content, err := os.ReadFile(destination)
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	if string(content) != "hello" {
		t.Fatalf("got %q, want %q", string(content), "hello")
	}
}
