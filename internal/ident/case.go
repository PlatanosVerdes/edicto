package ident

import (
	"errors"
	"strings"
	"unicode"
)

// Case is a file number, like 2026SACH1234567 or 2026/123456.
const Case Kind = "case"

var ErrCase = errors.New("un expediente lleva entre 5 y 40 letras, números y / - . y al menos tres números")

// ParseCase reads a file number as printed. The search keeps "/" inside a token, so it is
// searched exactly as written, case aside.
func ParseCase(raw string) (string, error) {
	id := strings.ToUpper(strings.TrimSpace(raw))
	digits := 0
	for _, r := range id {
		switch {
		case unicode.IsDigit(r):
			digits++
		case r >= 'A' && r <= 'Z', r == '/', r == '-', r == '.':
		default:
			return "", ErrCase
		}
	}
	if len(id) < 5 || len(id) > 40 || digits < 3 {
		return "", ErrCase
	}
	return id, nil
}
