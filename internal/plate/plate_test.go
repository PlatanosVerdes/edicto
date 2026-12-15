package plate

import (
	"reflect"
	"testing"
)

func TestNormalize(t *testing.T) {
	tests := []struct {
		raw, want string
		ok        bool
	}{
		{"1234abc", "1234ABC", true},
		{" 1234-ABC ", "1234ABC", true},
		{"1234 abc", "1234ABC", true},
		{"B-1234-XY", "B1234XY", true},
		{"m 1234 z", "M1234Z", true},
		{"C1234BCD", "C1234BCD", true},
		{"", "", false},
		{"123ABC", "", false},
		{"1234ABCD", "", false},
		{"ABC1234", "", false},
		{"1234ÑBC", "", false},
		{"1234_ABC", "", false},
	}
	for _, tt := range tests {
		got, err := Normalize(tt.raw)
		if (err == nil) != tt.ok || got != tt.want {
			t.Errorf("Normalize(%q) = %q, %v; want %q, ok=%v", tt.raw, got, err, tt.want, tt.ok)
		}
	}
}

func TestQueries(t *testing.T) {
	tests := []struct {
		plate string
		want  []string
	}{
		{"1234ABC", []string{"1234ABC", `"1234 ABC"`, `"1234-ABC"`}},
		{"B1234XY", []string{"B1234XY", `"B 1234 XY"`, `"B-1234-XY"`}},
		{"M1234Z", []string{"M1234Z", `"M 1234 Z"`, `"M-1234-Z"`}},
	}
	for _, tt := range tests {
		if got := Queries(tt.plate); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("Queries(%q) = %q, want %q", tt.plate, got, tt.want)
		}
	}
}
