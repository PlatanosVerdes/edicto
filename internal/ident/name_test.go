package ident

import (
	"errors"
	"reflect"
	"testing"
)

func TestParseName(t *testing.T) {
	tests := []struct {
		raw      string
		given    string
		surnames []string
		short    string
	}{
		{"Juan Palazios Gracia", "Juan", []string{"Palazios", "Gracia"}, "Juan P.G."},
		{"  juan   palazios gracia ", "juan", []string{"palazios", "gracia"}, "juan P.G."},
		{"María José García de la Fuente", "María José", []string{"García", "de la Fuente"}, "María José G.F."},
		{"Ana del Río López", "Ana", []string{"del Río", "López"}, "Ana R.L."},
		{"John Smith", "John", []string{"Smith"}, "John S."},
		{"Pedro Sánchez-Mira O'Neill", "Pedro", []string{"Sánchez-Mira", "O'Neill"}, "Pedro S.O."},
	}
	for _, tt := range tests {
		n, err := ParseName(tt.raw)
		if err != nil || n.Given != tt.given || !reflect.DeepEqual(n.Surnames, tt.surnames) || n.Short() != tt.short {
			t.Errorf("ParseName(%q) = %+v %q, %v", tt.raw, n, n.Short(), err)
		}
	}
	for _, bad := range []string{"", "Juan", "de la", "Juan 123", "Juan P@lazios"} {
		if _, err := ParseName(bad); err == nil {
			t.Errorf("ParseName(%q) gave no error", bad)
		}
	}
	if _, err := ParseName("Juan"); !errors.Is(err, ErrFullName) {
		t.Errorf("one word: %v", err)
	}
}

func TestNameQueries(t *testing.T) {
	n, _ := ParseName("Juan Palazios Gracia")
	want := []string{`"Juan Palazios Gracia"`, `"Palazios Gracia Juan"`}
	if got := NameQueries(n); !reflect.DeepEqual(got, want) {
		t.Errorf("NameQueries = %q", got)
	}
}

func TestParseCase(t *testing.T) {
	good := map[string]string{
		"2026sach1234567": "2026SACH1234567",
		" 2026/123456 ":   "2026/123456",
		"BA-123.456/26":   "BA-123.456/26",
	}
	for raw, want := range good {
		if got, err := ParseCase(raw); err != nil || got != want {
			t.Errorf("ParseCase(%q) = %q, %v", raw, got, err)
		}
	}
	for _, bad := range []string{"", "12", "ABCDEF", "AB12", "2026 1234", "2026_1234", "1234567890123456789012345678901234567890X"} {
		if _, err := ParseCase(bad); err == nil {
			t.Errorf("ParseCase(%q) gave no error", bad)
		}
	}
}
