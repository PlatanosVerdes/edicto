package ident

import (
	"errors"
	"reflect"
	"testing"
)

// Made-up ids with valid control letters: 12345678 % 23 = 14 -> Z; X1234567 -> 01234567 % 23 = 19 -> L.
func TestParse(t *testing.T) {
	tests := []struct {
		raw  string
		kind Kind
		id   string
		err  error
	}{
		{"1234abc", Plate, "1234ABC", nil},
		{" 1234-ABC ", Plate, "1234ABC", nil},
		{"B-1234-XY", Plate, "B1234XY", nil},
		{"m 1234 z", Plate, "M1234Z", nil},
		{"C1234BCD", Plate, "C1234BCD", nil},
		{"12345678z", Person, "12345678Z", nil},
		{"12.345.678-Z", Person, "12345678Z", nil},
		{"x1234567l", Person, "X1234567L", nil},
		{"Y 1234567 X", Person, "Y1234567X", nil},
		{"12345678A", "", "", ErrControlDigit},
		{"X1234567A", "", "", ErrControlDigit},
		{"", "", "", ErrNotAnID},
		{"123ABC", "", "", ErrNotAnID},
		{"ABC1234", "", "", ErrNotAnID},
		{"1234ÑBC", "", "", ErrNotAnID},
		{"1234_ABC", "", "", ErrNotAnID},
		{"1234567Z", "", "", ErrNotAnID},
	}
	for _, tt := range tests {
		kind, id, err := Parse(tt.raw)
		if kind != tt.kind || id != tt.id || !errors.Is(err, tt.err) {
			t.Errorf("Parse(%q) = %q, %q, %v; want %q, %q, %v", tt.raw, kind, id, err, tt.kind, tt.id, tt.err)
		}
	}
}

func TestQueries(t *testing.T) {
	tests := []struct {
		id   string
		want []string
	}{
		{"1234ABC", []string{"1234ABC", `"1234 ABC"`, `"1234-ABC"`}},
		{"B1234XY", []string{"B1234XY", `"B 1234 XY"`, `"B-1234-XY"`}},
		{"12345678Z", []string{"12345678Z", `"12345678 Z"`, `"12345678-Z"`}},
		{"X1234567L", []string{"X1234567L", `"X 1234567 L"`, `"X-1234567-L"`}},
	}
	for _, tt := range tests {
		if got := Queries(tt.id); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("Queries(%q) = %q, want %q", tt.id, got, tt.want)
		}
	}
}

func TestMasked(t *testing.T) {
	if got := Masked(Person, "12345678Z"); got != "*****678Z" {
		t.Errorf("person = %q", got)
	}
	if got := Masked(Person, "X1234567L"); got != "*****567L" {
		t.Errorf("NIE = %q", got)
	}
	if got := Masked(Plate, "1234ABC"); got != "1234ABC" {
		t.Errorf("plate = %q", got)
	}
}
