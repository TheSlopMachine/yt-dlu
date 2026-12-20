// Package jsonpath provides typed traversal over decoded JSON values and
// balanced-brace extraction for embedded JavaScript object assignments.
package jsonpath

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"strconv"
)

// ErrNotFound reports that a requested embedded JSON assignment was not present.
var ErrNotFound = errors.New("jsonpath: assignment not found")

// Decode parses JSON while preserving numeric precision via json.Number.
func Decode(data []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return value, nil
}

// Get walks root along path segments. String segments index map[string]any and
// int segments index []any (non-negative bounds only).
func Get(root any, path ...any) (any, bool) {
	current := root
	for _, segment := range path {
		if current == nil {
			return nil, false
		}
		switch key := segment.(type) {
		case string:
			object, ok := current.(map[string]any)
			if !ok {
				return nil, false
			}
			next, exists := object[key]
			if !exists {
				return nil, false
			}
			current = next
		case int:
			items, ok := current.([]any)
			if !ok || key < 0 || key >= len(items) {
				return nil, false
			}
			current = items[key]
		default:
			return nil, false
		}
	}
	return current, true
}

// String returns the string stored at path.
func String(root any, path ...any) (string, bool) {
	raw, ok := Get(root, path...)
	if !ok {
		return "", false
	}
	value, ok := raw.(string)
	return value, ok
}

// Int64 returns the exact integer value stored at path.
func Int64(root any, path ...any) (int64, bool) {
	raw, ok := Get(root, path...)
	if !ok {
		return 0, false
	}
	switch value := raw.(type) {
	case int64:
		return value, true
	case int:
		return int64(value), true
	case json.Number:
		parsed, err := value.Int64()
		if err != nil {
			return 0, false
		}
		return parsed, true
	case float64:
		if math.IsNaN(value) || math.IsInf(value, 0) || math.Trunc(value) != value {
			return 0, false
		}
		if value < math.MinInt64 || value >= 9223372036854775808.0 {
			return 0, false
		}
		return int64(value), true
	case string:
		parsed, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return 0, false
		}
		return parsed, true
	default:
		return 0, false
	}
}

// Float64 returns the numeric value stored at path.
func Float64(root any, path ...any) (float64, bool) {
	raw, ok := Get(root, path...)
	if !ok {
		return 0, false
	}
	switch value := raw.(type) {
	case float64:
		return value, true
	case int64:
		return float64(value), true
	case int:
		return float64(value), true
	case json.Number:
		parsed, err := value.Float64()
		if err != nil {
			return 0, false
		}
		return parsed, true
	default:
		return 0, false
	}
}

// Bool returns the boolean stored at path.
func Bool(root any, path ...any) (bool, bool) {
	raw, ok := Get(root, path...)
	if !ok {
		return false, false
	}
	value, ok := raw.(bool)
	return value, ok
}

// Slice returns the slice stored at path.
func Slice(root any, path ...any) ([]any, bool) {
	raw, ok := Get(root, path...)
	if !ok {
		return nil, false
	}
	value, ok := raw.([]any)
	return value, ok
}

// Map returns the JSON object stored at path.
func Map(root any, path ...any) (map[string]any, bool) {
	raw, ok := Get(root, path...)
	if !ok {
		return nil, false
	}
	value, ok := raw.(map[string]any)
	return value, ok
}

// First returns the first non-nil value matching any candidate path.
func First(root any, paths ...[]any) (any, bool) {
	for _, path := range paths {
		if value, ok := Get(root, path...); ok && value != nil {
			return value, true
		}
	}
	return nil, false
}

// FirstString returns the first non-empty string matching any candidate path.
func FirstString(root any, paths ...[]any) (string, bool) {
	for _, path := range paths {
		if value, ok := String(root, path...); ok && value != "" {
			return value, true
		}
	}
	return "", false
}

// ExtractObject extracts a balanced {...} or [...] literal starting at startIndex.
// It skips string literals, backslash escapes, and JavaScript comments.
// Returned endIndex is the byte offset immediately after the closing brace or bracket.
func ExtractObject(source []byte, startIndex int) ([]byte, int, bool) {
	index := startIndex
	for index < len(source) && isWhitespace(source[index]) {
		index++
	}
	if index >= len(source) {
		return nil, startIndex, false
	}
	opener := source[index]
	var closer byte
	switch opener {
	case '{':
		closer = '}'
	case '[':
		closer = ']'
	default:
		return nil, startIndex, false
	}

	begin := index
	depth := 0
	for index < len(source) {
		current := source[index]
		if current == '"' || current == '\'' {
			endQuote := skipQuotedString(source, index)
			if endQuote < 0 {
				return nil, startIndex, false
			}
			index = endQuote
			continue
		}
		if current == '/' && index+1 < len(source) {
			if source[index+1] == '/' {
				endLine := bytes.IndexByte(source[index+2:], '\n')
				if endLine < 0 {
					return nil, startIndex, false
				}
				index += 2 + endLine + 1
				continue
			}
			if source[index+1] == '*' {
				endBlock := bytes.Index(source[index+2:], []byte("*/"))
				if endBlock < 0 {
					return nil, startIndex, false
				}
				index += 2 + endBlock + 2
				continue
			}
		}
		if current == opener || current == '{' || current == '[' {
			depth++
		} else if current == closer || current == '}' || current == ']' {
			depth--
			if depth == 0 {
				if current != closer {
					return nil, startIndex, false
				}
				return source[begin : index+1], index + 1, true
			}
			if depth < 0 {
				return nil, startIndex, false
			}
		}
		index++
	}
	return nil, startIndex, false
}

// FindAssignment locates a JavaScript assignment to identifier (such as
// "var ytInitialPlayerResponse = {...};" or "window.__STATE__ = {...};") and
// returns the balanced JSON/array literal bytes.
func FindAssignment(source []byte, identifier string) ([]byte, bool) {
	if identifier == "" {
		return nil, false
	}
	escaped := regexp.QuoteMeta(identifier)
	pattern := regexp.MustCompile(
		`(?:^|[\s;,({>])(?:(?:var|let|const)\s+)?(?:window\s*(?:\.\s*` + escaped + `|\[\s*["']` + escaped + `["']\s*\])|` + escaped + `)\s*=\s*`,
	)
	offset := 0
	for offset < len(source) {
		location := pattern.FindIndex(source[offset:])
		if location == nil {
			return nil, false
		}
		valueStart := offset + location[1]
		literal, _, ok := ExtractObject(source, valueStart)
		if ok {
			return literal, true
		}
		offset = valueStart
	}
	return nil, false
}

// FindAssignedJSON locates an embedded JavaScript assignment to identifier and
// decodes its JSON value. Returns ErrNotFound when no matching literal exists.
func FindAssignedJSON(source []byte, identifier string) (any, error) {
	literal, ok := FindAssignment(source, identifier)
	if !ok {
		return nil, ErrNotFound
	}
	return Decode(literal)
}

func skipQuotedString(source []byte, start int) int {
	quote := source[start]
	index := start + 1
	for index < len(source) {
		if source[index] == '\\' {
			index += 2
			continue
		}
		if source[index] == quote {
			return index + 1
		}
		index++
	}
	return -1
}

func isWhitespace(value byte) bool {
	return value == ' ' || value == '\t' || value == '\n' || value == '\r'
}
