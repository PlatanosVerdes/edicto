// Package ident reads what edicto watches, a number plate or a person's DNI/NIE, and turns it into
// every way a notice may print it.
package ident

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

type Kind string

const (
	Plate  Kind = "plate"
	Person Kind = "person"
)

var (
	current = regexp.MustCompile(`^[0-9]{4}[A-Z]{3}$`)
	// Provincial plates (B1234XY, M1234Z) and mopeds (C1234ABC).
	older = regexp.MustCompile(`^[A-Z]{1,2}[0-9]{4}[A-Z]{0,3}$`)
	dni   = regexp.MustCompile(`^[0-9]{8}[A-Z]$`)
	nie   = regexp.MustCompile(`^[XYZ][0-9]{7}[A-Z]$`)
)

const controlLetters = "TRWAGMYFPDXBNJZSQVHLCKE"

var (
	ErrNotAnID      = errors.New("no es una matrícula española (1234ABC, B1234XY, C1234ABC) ni un DNI/NIE")
	ErrControlDigit = errors.New("la letra no cuadra con los números de ese DNI/NIE")
)

// Parse reads a plate or a DNI/NIE, ignoring case, spaces, hyphens and dots.
func Parse(raw string) (Kind, string, error) {
	var b strings.Builder
	for _, r := range strings.ToUpper(strings.TrimSpace(raw)) {
		switch {
		case r == ' ' || r == '-' || r == '.':
		case unicode.IsDigit(r) || (r >= 'A' && r <= 'Z'):
			b.WriteRune(r)
		default:
			return "", "", ErrNotAnID
		}
	}
	id := b.String()
	switch {
	case dni.MatchString(id) || nie.MatchString(id):
		if !validControl(id) {
			return "", "", ErrControlDigit
		}
		return Person, id, nil
	case current.MatchString(id) || older.MatchString(id):
		return Plate, id, nil
	}
	return "", "", ErrNotAnID
}

func validControl(id string) bool {
	digits := strings.NewReplacer("X", "0", "Y", "1", "Z", "2").Replace(id[:len(id)-1])
	n, err := strconv.Atoi(digits)
	return err == nil && controlLetters[n%23] == id[len(id)-1]
}

// Queries are the search terms for a parsed id: joined, and each separator as an exact phrase.
// The TEU search matches whole tokens, so "1234ABC" never finds "1234 ABC".
func Queries(id string) []string {
	groups := split(id)
	queries := []string{id}
	for _, sep := range []string{" ", "-"} {
		queries = append(queries, `"`+strings.Join(groups, sep)+`"`)
	}
	return queries
}

// Masked is what edicto shows of an id: plates whole, a person's DNI/NIE with its last three
// digits and letter only.
func Masked(kind Kind, id string) string {
	if kind != Person || len(id) < 4 {
		return id
	}
	return strings.Repeat("*", len(id)-4) + id[len(id)-4:]
}

// split cuts an id where letters meet digits: B1234XY -> B, 1234, XY.
func split(id string) []string {
	var groups []string
	start := 0
	for i := 1; i < len(id); i++ {
		if isDigit(id[i]) != isDigit(id[i-1]) {
			groups = append(groups, id[start:i])
			start = i
		}
	}
	return append(groups, id[start:])
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }
