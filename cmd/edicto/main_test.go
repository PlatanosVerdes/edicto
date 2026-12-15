package main

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/PlatanosVerdes/edicto/internal/ident"
)

func TestNextRun(t *testing.T) {
	madrid, _ := time.LoadLocation("Europe/Madrid")
	at := 9 * time.Hour
	day := func(d, h, m int) time.Time { return time.Date(2026, 12, d, h, m, 0, 0, madrid) }
	tests := []struct {
		name      string
		now, last time.Time
		want      time.Time
	}{
		{"before the slot", day(15, 8, 0), day(14, 9, 0), day(15, 9, 0)},
		{"slot passed, not checked today", day(15, 10, 0), day(14, 9, 0), day(15, 10, 0)},
		{"slot passed, never checked", day(15, 10, 0), time.Time{}, day(15, 10, 0)},
		{"slot passed, already checked", day(15, 10, 0), day(15, 9, 0), day(16, 9, 0)},
		{"end of month", day(31, 23, 0), day(31, 9, 0), time.Date(2027, 1, 1, 9, 0, 0, 0, madrid)},
	}
	for _, tt := range tests {
		if got := nextRun(tt.now, tt.last, at); !got.Equal(tt.want) {
			t.Errorf("%s: nextRun = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestParseCommand(t *testing.T) {
	tests := []struct {
		text, name string
		args       []string
	}{
		{"/edicto_alta 1234ABC moto", "edicto_alta", []string{"1234ABC", "moto"}},
		{"/Edicto_Lista@PlatanosServicesBot", "edicto_lista", []string{}},
		{"hola", "", nil},
		{"", "", nil},
	}
	for _, tt := range tests {
		name, args := parseCommand(tt.text)
		if name != tt.name || (len(args) > 0 || len(tt.args) > 0) && !reflect.DeepEqual(args, tt.args) {
			t.Errorf("parseCommand(%q) = %q, %q", tt.text, name, args)
		}
	}
}

func TestSplitID(t *testing.T) {
	tests := []struct {
		args     []string
		kind     ident.Kind
		id, name string
		err      error
	}{
		{[]string{"1234abc"}, ident.Plate, "1234ABC", "", nil},
		{[]string{"1234ABC", "XSR", "900"}, ident.Plate, "1234ABC", "XSR 900", nil},
		{[]string{"1234", "ABC", "Coche"}, ident.Plate, "1234ABC", "Coche", nil},
		{[]string{"B", "1234", "XY", "Coche", "viejo"}, ident.Plate, "B1234XY", "Coche viejo", nil},
		{[]string{"12345678Z", "Ana"}, ident.Person, "12345678Z", "Ana", nil},
		{[]string{"12.345.678", "Z", "Ana", "B"}, ident.Person, "12345678Z", "Ana B", nil},
		{[]string{"X", "1234567", "L"}, ident.Person, "X1234567L", "", nil},
		{[]string{"12345678A", "Ana"}, "", "", "", ident.ErrControlDigit},
		{[]string{"hola"}, "", "", "", ident.ErrNotAnID},
	}
	for _, tt := range tests {
		kind, id, name, err := splitID(tt.args)
		if kind != tt.kind || id != tt.id || name != tt.name || (tt.err != nil && !errors.Is(err, tt.err)) || (tt.err == nil && err != nil) {
			t.Errorf("splitID(%q) = %q, %q, %q, %v", tt.args, kind, id, name, err)
		}
	}
	if _, _, _, err := splitID(nil); err == nil {
		t.Error("splitID(nil) gave no error")
	}
}
