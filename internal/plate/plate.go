// Package plate turns a Spanish number plate into every way a notice may print it.
package plate

import (
	"errors"
	"regexp"
	"strings"
	"unicode"
)

var (
	current = regexp.MustCompile(`^[0-9]{4}[A-Z]{3}$`)
	// Provincial plates (B1234XY, M1234Z) and mopeds (C1234ABC).
	older = regexp.MustCompile(`^[A-Z]{1,2}[0-9]{4}[A-Z]{0,3}$`)
)

// Normalize upper-cases a plate and drops its spaces, hyphens and dots.
func Normalize(raw string) (string, error) {
	var b strings.Builder
	for _, r := range strings.ToUpper(strings.TrimSpace(raw)) {
		switch {
		case r == ' ' || r == '-' || r == '.':
		case unicode.IsDigit(r) || (r >= 'A' && r <= 'Z'):
			b.WriteRune(r)
		default:
			return "", errors.New("una matrícula solo lleva letras y números")
		}
	}
	p := b.String()
	if !current.MatchString(p) && !older.MatchString(p) {
		return "", errors.New("no parece una matrícula española (1234ABC, B1234XY o C1234ABC)")
	}
	return p, nil
}

// Queries are the search terms for a normalized plate: joined, and each separator as an exact
// phrase. The TEU search matches whole tokens, so "1234ABC" never finds "1234 ABC".
func Queries(p string) []string {
	groups := split(p)
	queries := []string{p}
	for _, sep := range []string{" ", "-"} {
		queries = append(queries, `"`+strings.Join(groups, sep)+`"`)
	}
	return queries
}

// split cuts a plate where letters meet digits: B1234XY -> B, 1234, XY.
func split(p string) []string {
	var groups []string
	start := 0
	for i := 1; i < len(p); i++ {
		if isDigit(p[i]) != isDigit(p[i-1]) {
			groups = append(groups, p[start:i])
			start = i
		}
	}
	return append(groups, p[start:])
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }
