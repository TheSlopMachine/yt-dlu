package template

import (
	"path/filepath"
	"strings"
	"testing"
)

func FuzzRenderTemplate(fuzz *testing.F) {
	seeds := []struct {
		expression string
		title      string
		id         string
		uploader   string
		extension  string
	}{
		{"{{title}} [{{id}}].{{extension}}", "Hello World", "abc123", "Alice", "mkv"},
		{"{{uploader}}/{{title}}.{{extension}}", "../../etc/passwd", "CON", "NUL", "mp4"},
		{"{{title}}.{{extension}}", "bad\x00name:<>|?*", "id", "up", "webm"},
		{"{{title}}", strings.Repeat("a", 500), "1", "u", "mp4"},
	}
	for _, seed := range seeds {
		fuzz.Add(seed.expression, seed.title, seed.id, seed.uploader, seed.extension)
	}
	options := DefaultOptions()

	fuzz.Fuzz(func(test *testing.T, expression, title, id, uploader, extension string) {
		if len(expression) > 2048 || len(title) > 2048 {
			return
		}
		compiled, err := Parse(expression)
		if err != nil {
			return
		}
		rendered, err := compiled.Render(map[string]string{
			"title":     title,
			"id":        id,
			"uploader":  uploader,
			"extension": extension,
		}, options)
		if err != nil {
			return
		}
		if strings.ContainsRune(rendered, 0) {
			test.Fatalf("rendered path contains null byte: %q", rendered)
		}
		if filepath.IsAbs(rendered) {
			test.Fatalf("rendered path must be relative, got %q", rendered)
		}
		cleaned := filepath.Clean(rendered)
		if cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
			test.Fatalf("rendered path escaped root: %q (cleaned=%q)", rendered, cleaned)
		}
	})
}
