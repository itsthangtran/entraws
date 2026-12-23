// Package awsconfig reads the AWS config file and edits it line by line.
package awsconfig

import (
	"strings"
	"unicode"
)

// Line is a section header or a "key = value" line.
type Line struct {
	Header   string
	IsHeader bool
	Key      string
	Value    string
}

// isSpace matches what JavaScript calls white space, so that the Go version
// reads a config file exactly as entraws 1.1.0 did.
func isSpace(r rune) bool {
	return r == '\uFEFF' || r != '\u0085' && unicode.IsSpace(r)
}

// Trim removes the same characters as trim in JavaScript.
func Trim(s string) string { return strings.TrimFunc(s, isSpace) }

// ParseLine reports false for blank lines, comments and indented lines.
func ParseLine(line string) (Line, bool) {
	if line == "" || line[0] == '#' || line[0] == ';' || strings.IndexFunc(line, isSpace) == 0 {
		return Line{}, false
	}
	if line[0] == '[' {
		return Line{IsHeader: true, Header: parseHeader(line)}, true
	}
	key, value, found := strings.Cut(line, "=")
	if !found {
		return Line{}, false
	}
	return Line{Key: Trim(key), Value: Trim(value)}, true
}

// parseHeader reduces only the first run of spaces to one space.
func parseHeader(line string) string {
	inner, _, found := strings.Cut(line[1:], "]")
	inner = Trim(inner)
	if !found || strings.ContainsAny(inner, "\r\n\u2028\u2029") {
		return ""
	}
	start := strings.IndexFunc(inner, isSpace)
	if start < 0 {
		return inner
	}
	return inner[:start] + " " + strings.TrimLeftFunc(inner[start:], isSpace)
}

// Section holds a header line and the lines below it, with their line endings.
type Section struct {
	Header string
	Lines  []string
}

// SplitSections puts the lines before the first header in a section without a name.
func SplitSections(text string) []*Section {
	sections := []*Section{{}}
	for line := range strings.Lines(text) {
		if parsed, ok := ParseLine(line); ok && parsed.IsHeader {
			sections = append(sections, &Section{Header: parsed.Header})
		}
		last := sections[len(sections)-1]
		last.Lines = append(last.Lines, line)
	}
	return sections
}

func JoinSections(sections []*Section) string {
	var text strings.Builder
	for _, section := range sections {
		for _, line := range section.Lines {
			text.WriteString(line)
		}
	}
	return text.String()
}

// KeyOf reports false for a line that is not "key = value".
func KeyOf(line string) (string, bool) {
	parsed, ok := ParseLine(line)
	return parsed.Key, ok && !parsed.IsHeader
}

// Find returns the first value of key.
func (s *Section) Find(key string) (string, bool) {
	for _, line := range s.Lines {
		if parsed, ok := ParseLine(line); ok && !parsed.IsHeader && parsed.Key == key {
			return parsed.Value, true
		}
	}
	return "", false
}

// EndOfKeys is the index after the last key and the indented lines that belong to it.
func (s *Section) EndOfKeys() int {
	for i := len(s.Lines) - 1; i >= 0; i-- {
		line := s.Lines[i]
		if _, ok := ParseLine(line); ok {
			return i + 1
		}
		if strings.IndexFunc(line, isSpace) == 0 && Trim(line) != "" {
			return i + 1
		}
	}
	return 0
}

func LineEnding(line string) string {
	switch {
	case strings.HasSuffix(line, "\r\n"):
		return "\r\n"
	case strings.HasSuffix(line, "\n"):
		return "\n"
	}
	return ""
}
