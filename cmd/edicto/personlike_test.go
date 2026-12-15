package main

import (
	"strings"
	"testing"
)

func TestPersonLike(t *testing.T) {
	norm := func(s string) string { return strings.NewReplacer(".", "", "-", "").Replace(s) }
	yes := []string{"87654321X", "87654321x Juan Pérez", "87654321 X Ana López", "12.345.678-Z", "X1234567L", "x 1234567 l", "87654321", "87654321A"}
	no := []string{"1234ABC Coche", "B1234XY", "2026SACH1234567 Radar", "2026/1234567", "Juan Palazios Gracia", "2026/12345678"}
	for _, s := range yes {
		if !personLike.MatchString(norm(s)) {
			t.Errorf("%q not taken for a DNI", s)
		}
	}
	for _, s := range no {
		if personLike.MatchString(norm(s)) {
			t.Errorf("%q taken for a DNI", s)
		}
	}
}
