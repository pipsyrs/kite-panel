package spec

import (
	"errors"
	"strings"
	"unicode/utf8"
)

// MaxNginxSnippet bounds the directives added to a website's server blocks.
const MaxNginxSnippet = 32 << 10

// SnippetDir holds one file of nginx directives per website, included by its server blocks.
const SnippetDir = "/etc/nginx/kitepanel-snippets"

// ValidNginxSnippet checks the text; nginx -t checks the directives themselves.
func ValidNginxSnippet(s string) error {
	if len(s) > MaxNginxSnippet || !utf8.ValidString(s) || strings.ContainsRune(s, 0) {
		return errors.New("the nginx snippet must be UTF-8 text of at most 32 KB")
	}
	// Braces must pair up, or the snippet would end the server block it is included in.
	depth, quote, escaped, comment := 0, rune(0), false, false
	for _, c := range s {
		switch {
		case comment:
			comment = c != '\n'
		case escaped:
			escaped = false
		case c == '\\':
			escaped = true
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '#':
			comment = true
		case c == '{':
			depth++
		case c == '}':
			if depth--; depth < 0 {
				return errors.New("the nginx snippet closes a block it did not open")
			}
		}
	}
	if depth != 0 {
		return errors.New("the nginx snippet leaves a block open")
	}
	return nil
}
