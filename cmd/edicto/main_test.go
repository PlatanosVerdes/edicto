package main

import (
	"reflect"
	"testing"
	"time"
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

func TestSplitPlate(t *testing.T) {
	tests := []struct {
		args        []string
		plate, name string
		ok          bool
	}{
		{[]string{"1234abc"}, "1234ABC", "", true},
		{[]string{"1234ABC", "XSR", "900"}, "1234ABC", "XSR 900", true},
		{[]string{"1234", "ABC", "moto"}, "1234ABC", "moto", true},
		{[]string{"B", "1234", "XY", "coche", "viejo"}, "B1234XY", "coche viejo", true},
		{[]string{"1234-ABC"}, "1234ABC", "", true},
		{nil, "", "", false},
		{[]string{"hola"}, "", "", false},
	}
	for _, tt := range tests {
		p, name, err := splitPlate(tt.args)
		if (err == nil) != tt.ok || p != tt.plate || name != tt.name {
			t.Errorf("splitPlate(%q) = %q, %q, %v", tt.args, p, name, err)
		}
	}
}
