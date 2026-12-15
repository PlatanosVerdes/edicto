package ident

import (
	"errors"
	"strings"
	"unicode"
)

// Particles belong to the surname after them: "García de la Fuente" is two surnames.
var particles = map[string]bool{
	"de": true, "del": true, "la": true, "las": true, "los": true, "y": true, "i": true,
	"da": true, "das": true, "do": true, "dos": true, "van": true, "von": true, "di": true,
}

var ErrFullName = errors.New("falta el nombre y al menos un apellido")

// FullName is a person's name split into given name and surnames.
type FullName struct {
	Given    string
	Surnames []string // each may carry its particles: "de la Fuente"
}

// ParseName reads "Juan Palazios Gracia": the last two surnames, particles included, and the
// rest as the given name. One surname is enough for names that only have one.
func ParseName(raw string) (FullName, error) {
	words := strings.Fields(raw)
	for _, w := range words {
		for _, r := range w {
			if !unicode.IsLetter(r) && r != '-' && r != '\'' && r != '.' {
				return FullName{}, errors.New("el nombre solo lleva letras")
			}
		}
	}
	var groups []string
	end := len(words)
	for len(groups) < 2 && end > 1 {
		start := end - 1
		for start > 1 && particles[strings.ToLower(words[start-1])] {
			start--
		}
		groups = append([]string{strings.Join(words[start:end], " ")}, groups...)
		end = start
	}
	if end < 1 || len(groups) == 0 || particles[strings.ToLower(words[0])] {
		return FullName{}, ErrFullName
	}
	for _, g := range groups {
		if particles[strings.ToLower(g[strings.LastIndex(g, " ")+1:])] {
			return FullName{}, ErrFullName
		}
	}
	return FullName{Given: strings.Join(words[:end], " "), Surnames: groups}, nil
}

func (n FullName) String() string {
	return strings.TrimSpace(n.Given + " " + strings.Join(n.Surnames, " "))
}

// Short is what messages show: "Juan P.G.", "María José G.F.".
func (n FullName) Short() string {
	var b strings.Builder
	for _, s := range n.Surnames {
		words := strings.Fields(s)
		r := []rune(words[len(words)-1])
		b.WriteString(strings.ToUpper(string(r[0])) + ".")
	}
	return n.Given + " " + b.String()
}

// NameQueries are the two orders notices print a name in: "Juan Palazios Gracia" and
// "Palazios Gracia, Juan". The search ignores case, accents and commas, but not order.
func NameQueries(n FullName) []string {
	surnames := strings.Join(n.Surnames, " ")
	return []string{`"` + n.Given + " " + surnames + `"`, `"` + surnames + " " + n.Given + `"`}
}
