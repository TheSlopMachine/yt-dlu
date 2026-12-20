// Package html provides zero-dependency HTML scanning and text helpers.
// It avoids full DOM allocation and rejects unsafe URL schemes.
package html

import (
	"bytes"
	stdhtml "html"
	"net/url"
	"regexp"
	"strings"
	"unicode"
)

// Tag represents a single HTML opening or self-closing tag with normalized names.
type Tag struct {
	Name        string
	Attributes  map[string]string
	SelfClosing bool
}

// Attr returns the attribute value matching name case-insensitively.
func Attr(tag Tag, name string) (string, bool) {
	if len(tag.Attributes) == 0 {
		return "", false
	}
	value, ok := tag.Attributes[strings.ToLower(name)]
	return value, ok
}

// ScanTags returns all opening or self-closing tags matching name (case-insensitive).
// Comments and the interiors of script/style elements are skipped when scanning other tags.
func ScanTags(document []byte, name string) []Tag {
	target := strings.ToLower(name)
	var tags []Tag
	index := 0
	for index < len(document) {
		openIndex := bytes.IndexByte(document[index:], '<')
		if openIndex < 0 {
			break
		}
		index += openIndex
		if bytes.HasPrefix(document[index:], []byte("<!--")) {
			endComment := bytes.Index(document[index+4:], []byte("-->"))
			if endComment < 0 {
				break
			}
			index += 4 + endComment + 3
			continue
		}
		if index+1 >= len(document) {
			break
		}
		next := document[index+1]
		if next == '!' || next == '?' || next == '/' {
			closeIndex := skipTagEnd(document, index)
			if closeIndex < 0 {
				break
			}
			index = closeIndex + 1
			continue
		}
		tag, endIndex, ok := parseOpeningTag(document, index)
		if !ok {
			index++
			continue
		}
		index = endIndex
		if tag.Name == target {
			tags = append(tags, tag)
		}
		// Skip raw text bodies inside script and style unless the caller asked for them.
		if !tag.SelfClosing && (tag.Name == "script" || tag.Name == "style") && target != tag.Name {
			bodyEnd := findRawCloseTag(document, index, tag.Name)
			if bodyEnd < 0 {
				break
			}
			index = bodyEnd
		}
	}
	return tags
}

// Elements returns the inner raw content of all elements matching name (case-insensitive).
func Elements(document []byte, name string) []string {
	target := strings.ToLower(name)
	var results []string
	index := 0
	for index < len(document) {
		openIndex := bytes.IndexByte(document[index:], '<')
		if openIndex < 0 {
			break
		}
		index += openIndex
		if bytes.HasPrefix(document[index:], []byte("<!--")) {
			endComment := bytes.Index(document[index+4:], []byte("-->"))
			if endComment < 0 {
				break
			}
			index += 4 + endComment + 3
			continue
		}
		tag, contentStart, ok := parseOpeningTag(document, index)
		if !ok {
			index++
			continue
		}
		index = contentStart
		if tag.SelfClosing {
			continue
		}
		if tag.Name == target {
			closeStart, afterClose := findMatchingCloseTag(document, contentStart, target)
			if closeStart < 0 {
				break
			}
			results = append(results, string(document[contentStart:closeStart]))
			index = afterClose
			continue
		}
		if tag.Name == "script" || tag.Name == "style" {
			bodyEnd := findRawCloseTag(document, contentStart, tag.Name)
			if bodyEnd < 0 {
				break
			}
			index = bodyEnd
		}
	}
	return results
}

// Title returns the unescaped, whitespace-collapsed content of the first <title> element.
func Title(document []byte) string {
	titles := Elements(document, "title")
	if len(titles) == 0 {
		return ""
	}
	return Text(titles[0])
}

// ScriptJSON returns the trimmed body of the first <script> element with the given id.
func ScriptJSON(document []byte, scriptID string) ([]byte, bool) {
	index := 0
	for index < len(document) {
		openIndex := bytes.IndexByte(document[index:], '<')
		if openIndex < 0 {
			break
		}
		index += openIndex
		if bytes.HasPrefix(document[index:], []byte("<!--")) {
			endComment := bytes.Index(document[index+4:], []byte("-->"))
			if endComment < 0 {
				break
			}
			index += 4 + endComment + 3
			continue
		}
		tag, contentStart, ok := parseOpeningTag(document, index)
		if !ok {
			index++
			continue
		}
		index = contentStart
		if tag.Name != "script" || tag.SelfClosing {
			continue
		}
		closeStart, afterClose := findMatchingCloseTag(document, contentStart, "script")
		if closeStart < 0 {
			break
		}
		if id, exists := Attr(tag, "id"); exists && id == scriptID {
			return bytes.TrimSpace(document[contentStart:closeStart]), true
		}
		index = afterClose
	}
	return nil, false
}

// ScriptsByType returns trimmed bodies of all <script> elements matching scriptType.
// Media type parameters such as "; charset=utf-8" are ignored.
func ScriptsByType(document []byte, scriptType string) [][]byte {
	target := normalizeMediaType(scriptType)
	var scripts [][]byte
	index := 0
	for index < len(document) {
		openIndex := bytes.IndexByte(document[index:], '<')
		if openIndex < 0 {
			break
		}
		index += openIndex
		if bytes.HasPrefix(document[index:], []byte("<!--")) {
			endComment := bytes.Index(document[index+4:], []byte("-->"))
			if endComment < 0 {
				break
			}
			index += 4 + endComment + 3
			continue
		}
		tag, contentStart, ok := parseOpeningTag(document, index)
		if !ok {
			index++
			continue
		}
		index = contentStart
		if tag.Name != "script" || tag.SelfClosing {
			continue
		}
		closeStart, afterClose := findMatchingCloseTag(document, contentStart, "script")
		if closeStart < 0 {
			break
		}
		if rawType, exists := Attr(tag, "type"); exists && normalizeMediaType(rawType) == target {
			trimmed := bytes.TrimSpace(document[contentStart:closeStart])
			if len(trimmed) > 0 {
				scripts = append(scripts, trimmed)
			}
		}
		index = afterClose
	}
	return scripts
}

// Text strips HTML tags, unescapes entities, and collapses runs of whitespace.
func Text(fragment string) string {
	var builder strings.Builder
	builder.Grow(len(fragment))
	inTag := false
	inQuote := byte(0)
	for index := 0; index < len(fragment); index++ {
		current := fragment[index]
		if !inTag {
			if current == '<' {
				if strings.HasPrefix(fragment[index:], "<!--") {
					endComment := strings.Index(fragment[index+4:], "-->")
					if endComment < 0 {
						break
					}
					index += 4 + endComment + 2
					continue
				}
				inTag = true
				continue
			}
			builder.WriteByte(current)
			continue
		}
		if inQuote != 0 {
			if current == inQuote {
				inQuote = 0
			}
			continue
		}
		if current == '"' || current == '\'' {
			inQuote = current
			continue
		}
		if current == '>' {
			inTag = false
			builder.WriteByte(' ')
		}
	}
	return collapseWhitespace(stdhtml.UnescapeString(builder.String()))
}

// Unescape decodes HTML character entities.
func Unescape(input string) string {
	return stdhtml.UnescapeString(input)
}

// ResolveURL resolves reference against base and permits only http and https schemes.
func ResolveURL(base *url.URL, reference string) (string, bool) {
	trimmed := strings.TrimSpace(reference)
	if trimmed == "" {
		return "", false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", false
	}
	if base != nil {
		parsed = base.ResolveReference(parsed)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", false
	}
	if parsed.Host == "" {
		return "", false
	}
	return parsed.String(), true
}

// BaseURL returns the resolved <base href="..."> URL if present and valid, or pageURL.
func BaseURL(document []byte, pageURL *url.URL) *url.URL {
	for _, tag := range ScanTags(document, "base") {
		href, ok := Attr(tag, "href")
		if !ok {
			continue
		}
		resolved, ok := ResolveURL(pageURL, href)
		if !ok {
			continue
		}
		parsed, err := url.Parse(resolved)
		if err == nil {
			return parsed
		}
	}
	return pageURL
}

// FirstSubmatch returns the first capture group from pattern, or group 0 when none exist.
func FirstSubmatch(pattern *regexp.Regexp, document []byte) (string, bool) {
	if pattern == nil {
		return "", false
	}
	matches := pattern.FindSubmatch(document)
	if len(matches) == 0 {
		return "", false
	}
	if len(matches) > 1 {
		return string(matches[1]), true
	}
	return string(matches[0]), true
}

func parseOpeningTag(document []byte, start int) (Tag, int, bool) {
	if start >= len(document) || document[start] != '<' {
		return Tag{}, start, false
	}
	index := start + 1
	if index >= len(document) || !isASCIILetter(document[index]) {
		return Tag{}, start, false
	}
	nameStart := index
	for index < len(document) && isTagNameChar(document[index]) {
		index++
	}
	tag := Tag{
		Name: strings.ToLower(string(document[nameStart:index])),
	}
	for index < len(document) {
		index = skipSpaces(document, index)
		if index >= len(document) {
			return Tag{}, start, false
		}
		if document[index] == '>' {
			return tag, index + 1, true
		}
		if document[index] == '/' {
			if index+1 < len(document) && document[index+1] == '>' {
				tag.SelfClosing = true
				return tag, index + 2, true
			}
			index++
			continue
		}
		attrNameStart := index
		for index < len(document) && isAttrNameChar(document[index]) {
			index++
		}
		if index == attrNameStart {
			index++
			continue
		}
		attrName := strings.ToLower(string(document[attrNameStart:index]))
		index = skipSpaces(document, index)
		attrValue := ""
		if index < len(document) && document[index] == '=' {
			index++
			index = skipSpaces(document, index)
			if index < len(document) && (document[index] == '"' || document[index] == '\'') {
				quote := document[index]
				index++
				valueStart := index
				for index < len(document) && document[index] != quote {
					index++
				}
				attrValue = stdhtml.UnescapeString(string(document[valueStart:index]))
				if index < len(document) {
					index++
				}
			} else {
				valueStart := index
				for index < len(document) && !isSpace(document[index]) && document[index] != '>' {
					index++
				}
				attrValue = stdhtml.UnescapeString(string(document[valueStart:index]))
			}
		}
		if tag.Attributes == nil {
			tag.Attributes = make(map[string]string)
		}
		if _, exists := tag.Attributes[attrName]; !exists {
			tag.Attributes[attrName] = attrValue
		}
	}
	return Tag{}, start, false
}

func skipTagEnd(document []byte, start int) int {
	inQuote := byte(0)
	for index := start + 1; index < len(document); index++ {
		current := document[index]
		if inQuote != 0 {
			if current == inQuote {
				inQuote = 0
			}
			continue
		}
		if current == '"' || current == '\'' {
			inQuote = current
			continue
		}
		if current == '>' {
			return index
		}
	}
	return -1
}

func findRawCloseTag(document []byte, start int, tagName string) int {
	_, afterClose := findMatchingCloseTag(document, start, tagName)
	return afterClose
}

func findMatchingCloseTag(document []byte, start int, tagName string) (int, int) {
	prefix := "</" + strings.ToLower(tagName)
	prefixLen := len(prefix)
	index := start
	for index < len(document) {
		openIndex := bytes.IndexByte(document[index:], '<')
		if openIndex < 0 {
			return -1, -1
		}
		candidate := index + openIndex
		if candidate+prefixLen <= len(document) &&
			strings.EqualFold(string(document[candidate:candidate+prefixLen]), prefix) {
			afterName := candidate + prefixLen
			if afterName < len(document) && (document[afterName] == '>' || isSpace(document[afterName]) || document[afterName] == '/') {
				endIndex := bytes.IndexByte(document[afterName:], '>')
				if endIndex < 0 {
					return -1, -1
				}
				return candidate, afterName + endIndex + 1
			}
		}
		index = candidate + 1
	}
	return -1, -1
}

func normalizeMediaType(raw string) string {
	mediaType := strings.ToLower(strings.TrimSpace(raw))
	if semicolon := strings.IndexByte(mediaType, ';'); semicolon >= 0 {
		mediaType = strings.TrimSpace(mediaType[:semicolon])
	}
	return mediaType
}

func collapseWhitespace(input string) string {
	var builder strings.Builder
	builder.Grow(len(input))
	needSpace := false
	for _, r := range input {
		if unicode.IsSpace(r) {
			if builder.Len() > 0 {
				needSpace = true
			}
			continue
		}
		if needSpace {
			builder.WriteByte(' ')
			needSpace = false
		}
		builder.WriteRune(r)
	}
	return builder.String()
}

func skipSpaces(document []byte, index int) int {
	for index < len(document) && isSpace(document[index]) {
		index++
	}
	return index
}

func isSpace(value byte) bool {
	return value == ' ' || value == '\t' || value == '\n' || value == '\r' || value == '\f'
}

func isASCIILetter(value byte) bool {
	return (value >= 'a' && value <= 'z') || (value >= 'A' && value <= 'Z')
}

func isTagNameChar(value byte) bool {
	return isASCIILetter(value) || (value >= '0' && value <= '9') || value == '-' || value == ':' || value == '_'
}

func isAttrNameChar(value byte) bool {
	return !isSpace(value) && value != '=' && value != '>' && value != '/' && value != '"' && value != '\''
}
