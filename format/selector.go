// Package format parses format selector expressions into an immutable AST
// and evaluates them against media.Media to produce a media.StreamPlan.
package format

import (
	"fmt"
	"strings"

	"github.com/TheSlopMachine/yt-dlu/media"
)

// Preset identifies a built-in format ranking selector.
type Preset string

const (
	PresetBest       Preset = "best"
	PresetWorst      Preset = "worst"
	PresetBestVideo  Preset = "bestvideo"
	PresetBestAudio  Preset = "bestaudio"
	PresetWorstVideo Preset = "worstvideo"
	PresetWorstAudio Preset = "worstaudio"
)

// Operator identifies a filter predicate comparison operator.
type Operator string

const (
	OperatorEqual        Operator = "="
	OperatorNotEqual     Operator = "!="
	OperatorLess         Operator = "<"
	OperatorLessEqual    Operator = "<="
	OperatorGreater      Operator = ">"
	OperatorGreaterEqual Operator = ">="
	OperatorStartsWith   Operator = "^="
	OperatorEndsWith     Operator = "$="
	OperatorContains     Operator = "*="
)

// Node is a node in the compiled format selector AST.
type Node interface {
	formatNode()
}

// FallbackNode tries alternative branches left-to-right.
type FallbackNode struct {
	Branches []Node
}

func (*FallbackNode) formatNode() {}

// MergeNode combines independent tracks (typically video + audio).
type MergeNode struct {
	Terms []Node
}

func (*MergeNode) formatNode() {}

// PresetNode selects the highest- or lowest-ranked format matching a preset.
type PresetNode struct {
	Preset Preset
}

func (*PresetNode) formatNode() {}

// IDNode selects one exact media.Format by ID.
type IDNode struct {
	ID string
}

func (*IDNode) formatNode() {}

// Predicate defines a single [field operator value] constraint.
type Predicate struct {
	Field    string
	Operator Operator
	Value    string
}

// FilterNode applies one or more Predicates to the inner expression.
type FilterNode struct {
	Inner      Node
	Predicates []Predicate
}

func (*FilterNode) formatNode() {}

// Selector is a compiled, immutable format selector expression.
type Selector struct {
	Raw  string
	Root Node
}

var allowedFields = map[string]struct{}{
	"id":            {},
	"container":     {},
	"protocol":      {},
	"vcodec":        {},
	"acodec":        {},
	"width":         {},
	"height":        {},
	"fps":           {},
	"bitrate":       {},
	"vbitrate":      {},
	"abitrate":      {},
	"size":          {},
	"lang":          {},
	"dynamic_range": {},
	"has_video":     {},
	"has_audio":     {},
	"drm":           {},
}

var numericFields = map[string]struct{}{
	"width":    {},
	"height":   {},
	"fps":      {},
	"bitrate":  {},
	"vbitrate": {},
	"abitrate": {},
	"size":     {},
}

var booleanFields = map[string]struct{}{
	"has_video": {},
	"has_audio": {},
	"drm":       {},
}

// Parse compiles a format selector expression into a Selector AST.
func Parse(expression string) (*Selector, error) {
	trimmed := strings.TrimSpace(expression)
	if trimmed == "" {
		return nil, &media.Error{
			Kind:    media.ErrInvalidInput,
			Message: "format selector is empty",
			Hint:    "use a selector such as best, bestaudio, or bestvideo[height<=1080]+bestaudio/best",
		}
	}
	parser := &selectorParser{input: trimmed}
	root, err := parser.parseFallback()
	if err != nil {
		return nil, err
	}
	parser.skipSpaces()
	if !parser.atEnd() {
		return nil, &media.Error{
			Kind:    media.ErrInvalidInput,
			Message: fmt.Sprintf("unexpected character %q at position %d in format selector", parser.input[parser.position], parser.position),
			Hint:    "check matching parentheses and brackets",
		}
	}
	return &Selector{
		Raw:  trimmed,
		Root: root,
	}, nil
}

type selectorParser struct {
	input    string
	position int
}

func (parser *selectorParser) atEnd() bool {
	return parser.position >= len(parser.input)
}

func (parser *selectorParser) peek() byte {
	return parser.input[parser.position]
}

func (parser *selectorParser) skipSpaces() {
	for !parser.atEnd() {
		character := parser.peek()
		if character == ' ' || character == '\t' || character == '\r' || character == '\n' {
			parser.position++
			continue
		}
		break
	}
}

func (parser *selectorParser) parseFallback() (Node, error) {
	first, err := parser.parseMerge()
	if err != nil {
		return nil, err
	}
	branches := []Node{first}
	for {
		parser.skipSpaces()
		if parser.atEnd() || parser.peek() != '/' {
			break
		}
		parser.position++
		next, err := parser.parseMerge()
		if err != nil {
			return nil, err
		}
		branches = append(branches, next)
	}
	if len(branches) == 1 {
		return branches[0], nil
	}
	return &FallbackNode{Branches: branches}, nil
}

func (parser *selectorParser) parseMerge() (Node, error) {
	first, err := parser.parseTerm()
	if err != nil {
		return nil, err
	}
	terms := []Node{first}
	for {
		parser.skipSpaces()
		if parser.atEnd() || parser.peek() != '+' {
			break
		}
		parser.position++
		next, err := parser.parseTerm()
		if err != nil {
			return nil, err
		}
		terms = append(terms, next)
	}
	if len(terms) == 1 {
		return terms[0], nil
	}
	return &MergeNode{Terms: terms}, nil
}

func (parser *selectorParser) parseTerm() (Node, error) {
	parser.skipSpaces()
	if parser.atEnd() {
		return nil, &media.Error{
			Kind:    media.ErrInvalidInput,
			Message: fmt.Sprintf("expected format term at position %d", parser.position),
		}
	}

	var inner Node
	if parser.peek() == '(' {
		parser.position++
		nested, err := parser.parseFallback()
		if err != nil {
			return nil, err
		}
		parser.skipSpaces()
		if parser.atEnd() || parser.peek() != ')' {
			return nil, &media.Error{
				Kind:    media.ErrInvalidInput,
				Message: "unclosed '(' in format selector",
			}
		}
		parser.position++
		inner = nested
	} else {
		identifier := parser.parseIdentifier()
		if identifier == "" {
			return nil, &media.Error{
				Kind:    media.ErrInvalidInput,
				Message: fmt.Sprintf("expected preset or format id at position %d", parser.position),
			}
		}
		switch Preset(strings.ToLower(identifier)) {
		case PresetBest, PresetWorst, PresetBestVideo, PresetBestAudio, PresetWorstVideo, PresetWorstAudio:
			inner = &PresetNode{Preset: Preset(strings.ToLower(identifier))}
		default:
			inner = &IDNode{ID: identifier}
		}
	}

	var predicates []Predicate
	for {
		parser.skipSpaces()
		if parser.atEnd() || parser.peek() != '[' {
			break
		}
		predicate, err := parser.parsePredicate()
		if err != nil {
			return nil, err
		}
		predicates = append(predicates, predicate)
	}

	if len(predicates) == 0 {
		return inner, nil
	}
	return &FilterNode{
		Inner:      inner,
		Predicates: predicates,
	}, nil
}

func (parser *selectorParser) parseIdentifier() string {
	start := parser.position
	for !parser.atEnd() {
		character := parser.peek()
		if isIdentifierCharacter(character) {
			parser.position++
			continue
		}
		break
	}
	return parser.input[start:parser.position]
}

func (parser *selectorParser) parsePredicate() (Predicate, error) {
	// Consume '['.
	parser.position++
	parser.skipSpaces()

	field := strings.ToLower(parser.parseIdentifier())
	if field == "" {
		return Predicate{}, &media.Error{
			Kind:    media.ErrInvalidInput,
			Message: "empty filter field name",
		}
	}
	if _, valid := allowedFields[field]; !valid {
		return Predicate{}, &media.Error{
			Kind:    media.ErrInvalidInput,
			Message: fmt.Sprintf("unknown format filter field %q", field),
			Hint:    "supported fields: id, container, protocol, vcodec, acodec, width, height, fps, bitrate, vbitrate, abitrate, size, lang, dynamic_range, has_video, has_audio, drm",
		}
	}

	parser.skipSpaces()
	operator, err := parser.parseOperator()
	if err != nil {
		return Predicate{}, err
	}

	parser.skipSpaces()
	value, err := parser.parsePredicateValue()
	if err != nil {
		return Predicate{}, err
	}

	parser.skipSpaces()
	if parser.atEnd() || parser.peek() != ']' {
		return Predicate{}, &media.Error{
			Kind:    media.ErrInvalidInput,
			Message: fmt.Sprintf("unclosed '[' in filter for field %q", field),
		}
	}
	parser.position++

	if err := validatePredicate(field, operator, value); err != nil {
		return Predicate{}, err
	}
	return Predicate{
		Field:    field,
		Operator: operator,
		Value:    value,
	}, nil
}

func (parser *selectorParser) parseOperator() (Operator, error) {
	if parser.atEnd() {
		return "", &media.Error{
			Kind:    media.ErrInvalidInput,
			Message: "expected comparison operator in filter",
		}
	}
	remaining := parser.input[parser.position:]
	for _, candidate := range []Operator{
		OperatorNotEqual,
		OperatorLessEqual,
		OperatorGreaterEqual,
		OperatorStartsWith,
		OperatorEndsWith,
		OperatorContains,
		OperatorEqual,
		OperatorLess,
		OperatorGreater,
	} {
		if strings.HasPrefix(remaining, string(candidate)) {
			parser.position += len(candidate)
			return candidate, nil
		}
	}
	return "", &media.Error{
		Kind:    media.ErrInvalidInput,
		Message: fmt.Sprintf("invalid comparison operator at position %d", parser.position),
		Hint:    "supported operators: =, !=, <, <=, >, >=, ^=, $=, *=",
	}
}

func (parser *selectorParser) parsePredicateValue() (string, error) {
	if parser.atEnd() {
		return "", &media.Error{
			Kind:    media.ErrInvalidInput,
			Message: "expected value in filter predicate",
		}
	}
	if parser.peek() == '\'' || parser.peek() == '"' {
		quote := parser.peek()
		parser.position++
		start := parser.position
		for !parser.atEnd() && parser.peek() != quote {
			parser.position++
		}
		if parser.atEnd() {
			return "", &media.Error{
				Kind:    media.ErrInvalidInput,
				Message: "unterminated quoted string in filter predicate",
			}
		}
		value := parser.input[start:parser.position]
		parser.position++
		return value, nil
	}
	start := parser.position
	for !parser.atEnd() && parser.peek() != ']' {
		parser.position++
	}
	value := strings.TrimSpace(parser.input[start:parser.position])
	if value == "" {
		return "", &media.Error{
			Kind:    media.ErrInvalidInput,
			Message: "empty filter value",
		}
	}
	return value, nil
}

func validatePredicate(field string, operator Operator, value string) error {
	if _, isNumeric := numericFields[field]; isNumeric {
		switch operator {
		case OperatorStartsWith, OperatorEndsWith, OperatorContains:
			return &media.Error{
				Kind:    media.ErrInvalidInput,
				Message: fmt.Sprintf("operator %q is not valid for numeric field %q", operator, field),
			}
		}
		if _, err := parseNumber(value); err != nil {
			return &media.Error{
				Kind:    media.ErrInvalidInput,
				Message: fmt.Sprintf("expected numeric value for field %q, got %q", field, value),
			}
		}
		return nil
	}
	if _, isBoolean := booleanFields[field]; isBoolean {
		if operator != OperatorEqual && operator != OperatorNotEqual {
			return &media.Error{
				Kind:    media.ErrInvalidInput,
				Message: fmt.Sprintf("operator %q is not valid for boolean field %q", operator, field),
			}
		}
		switch strings.ToLower(value) {
		case "true", "false", "1", "0":
			return nil
		default:
			return &media.Error{
				Kind:    media.ErrInvalidInput,
				Message: fmt.Sprintf("expected boolean value for field %q, got %q", field, value),
			}
		}
	}
	return nil
}

func isIdentifierCharacter(character byte) bool {
	return (character >= 'a' && character <= 'z') ||
		(character >= 'A' && character <= 'Z') ||
		(character >= '0' && character <= '9') ||
		character == '_' || character == '-' || character == '.'
}
