// Package template renders safe, cross-platform output file paths from
// named {{field}} expressions and provides atomic file commit helpers.
package template

import (
	"errors"
	"fmt"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ErrInvalidTemplate indicates malformed template syntax or unsafe path output.
var ErrInvalidTemplate = errors.New("invalid output template")

// Options controls path sanitization, length limits, and optional Unicode
// normalization (for example wiring golang.org/x/text/unicode/norm at a higher layer).
type Options struct {
	Normalizer          func(string) string
	MaxComponentBytes   int
	MaxPathBytes        int
	AllowSubdirectories bool
	FallbackName        string
}

const (
	defaultMaxComponentBytes = 200
	defaultMaxPathBytes      = 1024
	defaultFallbackName      = "media"
)

// DefaultOptions returns conservative cross-platform sanitization settings.
func DefaultOptions() Options {
	return Options{
		MaxComponentBytes:   defaultMaxComponentBytes,
		MaxPathBytes:        defaultMaxPathBytes,
		AllowSubdirectories: true,
		FallbackName:        defaultFallbackName,
	}
}

func (options Options) withDefaults() Options {
	resolved := options
	if resolved.MaxComponentBytes <= 0 {
		resolved.MaxComponentBytes = defaultMaxComponentBytes
	}
	if resolved.MaxPathBytes <= 0 {
		resolved.MaxPathBytes = defaultMaxPathBytes
	}
	if strings.TrimSpace(resolved.FallbackName) == "" {
		resolved.FallbackName = defaultFallbackName
	}
	return resolved
}

type token struct {
	isField bool
	text    string
}

// Template is a compiled, immutable {{field}} output path template.
type Template struct {
	raw    string
	tokens []token
}

// Parse compiles a template string containing literal text and {{field}} tokens.
func Parse(expression string) (*Template, error) {
	if strings.TrimSpace(expression) == "" {
		return nil, fmt.Errorf("%w: template expression is empty", ErrInvalidTemplate)
	}
	if hasDrivePrefix(expression) || strings.HasPrefix(expression, "/") || strings.HasPrefix(expression, `\`) {
		return nil, fmt.Errorf("%w: absolute paths are not allowed", ErrInvalidTemplate)
	}

	var tokens []token
	remaining := expression
	for len(remaining) > 0 {
		openIndex := strings.Index(remaining, "{{")
		if openIndex < 0 {
			if strings.Contains(remaining, "}}") {
				return nil, fmt.Errorf("%w: unmatched closing braces", ErrInvalidTemplate)
			}
			tokens = append(tokens, token{text: remaining})
			break
		}
		if openIndex > 0 {
			literal := remaining[:openIndex]
			if strings.Contains(literal, "}}") {
				return nil, fmt.Errorf("%w: unmatched closing braces", ErrInvalidTemplate)
			}
			tokens = append(tokens, token{text: literal})
		}
		remaining = remaining[openIndex+2:]
		closeIndex := strings.Index(remaining, "}}")
		if closeIndex < 0 {
			return nil, fmt.Errorf("%w: unmatched opening braces", ErrInvalidTemplate)
		}
		field := strings.TrimSpace(remaining[:closeIndex])
		if !isValidFieldName(field) {
			return nil, fmt.Errorf("%w: invalid field name %q", ErrInvalidTemplate, field)
		}
		tokens = append(tokens, token{isField: true, text: field})
		remaining = remaining[closeIndex+2:]
	}

	if len(tokens) == 0 {
		return nil, fmt.Errorf("%w: template produced no tokens", ErrInvalidTemplate)
	}
	return &Template{
		raw:    expression,
		tokens: tokens,
	}, nil
}

// Raw returns the original template expression.
func (compiled *Template) Raw() string {
	if compiled == nil {
		return ""
	}
	return compiled.raw
}

// Fields returns the unique field names referenced by the template in order.
func (compiled *Template) Fields() []string {
	if compiled == nil {
		return nil
	}
	seen := make(map[string]struct{})
	var fields []string
	for _, item := range compiled.tokens {
		if !item.isField {
			continue
		}
		if _, duplicate := seen[item.text]; duplicate {
			continue
		}
		seen[item.text] = struct{}{}
		fields = append(fields, item.text)
	}
	return fields
}

// Render evaluates the compiled template with fields and returns a safe,
// slash-normalized relative path guaranteed not to escape its root directory.
func (compiled *Template) Render(fields map[string]string, options Options) (string, error) {
	if compiled == nil {
		return "", fmt.Errorf("%w: nil template", ErrInvalidTemplate)
	}
	resolved := options.withDefaults()

	var builder strings.Builder
	for _, item := range compiled.tokens {
		if !item.isField {
			builder.WriteString(strings.ReplaceAll(item.text, `\`, "/"))
			continue
		}
		value := fields[item.text]
		// Field values can never introduce path separators or traversal.
		builder.WriteString(sanitizeFragment(value, resolved))
	}

	candidate := builder.String()
	if hasDrivePrefix(candidate) || strings.HasPrefix(candidate, "/") {
		return "", fmt.Errorf("%w: rendered path must be relative", ErrInvalidTemplate)
	}

	rawParts := strings.Split(candidate, "/")
	if !resolved.AllowSubdirectories && len(rawParts) > 1 {
		return "", fmt.Errorf("%w: subdirectories are disabled", ErrInvalidTemplate)
	}

	safeParts := make([]string, 0, len(rawParts))
	for _, part := range rawParts {
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			return "", fmt.Errorf("%w: path traversal segment %q is forbidden", ErrInvalidTemplate, part)
		}
		safeParts = append(safeParts, SanitizeComponent(part, resolved))
	}

	if len(safeParts) == 0 {
		safeParts = []string{SanitizeComponent(resolved.FallbackName, resolved)}
	}

	rendered := path.Join(safeParts...)
	if rendered == "." || rendered == ".." || strings.HasPrefix(rendered, "../") || strings.HasPrefix(rendered, "/") {
		return "", fmt.Errorf("%w: unsafe rendered path %q", ErrInvalidTemplate, rendered)
	}
	if len(rendered) > resolved.MaxPathBytes {
		last := safeParts[len(safeParts)-1]
		prefix := ""
		if len(safeParts) > 1 {
			prefix = path.Join(safeParts[:len(safeParts)-1]...) + "/"
		}
		budget := resolved.MaxPathBytes - len(prefix)
		if budget < 16 {
			return "", fmt.Errorf("%w: rendered path exceeds %d bytes", ErrInvalidTemplate, resolved.MaxPathBytes)
		}
		last = clampComponentBytes(last, budget)
		safeParts[len(safeParts)-1] = last
		rendered = path.Join(safeParts...)
	}
	return rendered, nil
}

// SanitizeComponent makes one path component safe across Linux, macOS,
// FreeBSD, and Windows filesystems.
func SanitizeComponent(name string, options Options) string {
	resolved := options.withDefaults()
	cleaned := sanitizeFragment(name, resolved)
	cleaned = strings.TrimRight(cleaned, ". ")
	cleaned = strings.TrimSpace(cleaned)
	if cleaned == "" || cleaned == "." || cleaned == ".." {
		cleaned = resolved.FallbackName
	}
	if isWindowsReserved(cleaned) {
		cleaned = "_" + cleaned
	}
	cleaned = clampComponentBytes(cleaned, resolved.MaxComponentBytes)
	cleaned = strings.TrimRight(cleaned, ". ")
	if cleaned == "" {
		cleaned = resolved.FallbackName
	}
	return cleaned
}

func sanitizeFragment(value string, options Options) string {
	if options.Normalizer != nil {
		value = options.Normalizer(value)
	}
	var builder strings.Builder
	builder.Grow(len(value))
	for _, character := range value {
		if unicode.IsControl(character) {
			continue
		}
		switch character {
		case '/', '\\', ':', '*', '?', '"', '<', '>', '|':
			builder.WriteByte('_')
		default:
			builder.WriteRune(character)
		}
	}
	return builder.String()
}

func clampComponentBytes(component string, maxBytes int) string {
	if len(component) <= maxBytes {
		return component
	}
	extension := path.Ext(component)
	if len(extension) > 0 && len(extension) < maxBytes/2 && !strings.Contains(extension, " ") {
		stem := component[:len(component)-len(extension)]
		return truncateUTF8(stem, maxBytes-len(extension)) + extension
	}
	return truncateUTF8(component, maxBytes)
}

func truncateUTF8(text string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(text) <= maxBytes {
		return text
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end]
}

func isValidFieldName(name string) bool {
	if name == "" {
		return false
	}
	for _, character := range name {
		isLetter := (character >= 'a' && character <= 'z') || (character >= 'A' && character <= 'Z')
		isDigit := character >= '0' && character <= '9'
		if !isLetter && !isDigit && character != '_' {
			return false
		}
	}
	return true
}

func hasDrivePrefix(value string) bool {
	if len(value) < 2 {
		return false
	}
	first := value[0]
	isLetter := (first >= 'a' && first <= 'z') || (first >= 'A' && first <= 'Z')
	return isLetter && value[1] == ':'
}

var windowsReservedNames = map[string]struct{}{
	"CON": {}, "PRN": {}, "AUX": {}, "NUL": {},
	"COM1": {}, "COM2": {}, "COM3": {}, "COM4": {}, "COM5": {},
	"COM6": {}, "COM7": {}, "COM8": {}, "COM9": {},
	"LPT1": {}, "LPT2": {}, "LPT3": {}, "LPT4": {}, "LPT5": {},
	"LPT6": {}, "LPT7": {}, "LPT8": {}, "LPT9": {},
}

func isWindowsReserved(component string) bool {
	base := component
	if dot := strings.IndexByte(component, '.'); dot >= 0 {
		base = component[:dot]
	}
	base = strings.ToUpper(strings.TrimSpace(base))
	_, reserved := windowsReservedNames[base]
	return reserved
}
