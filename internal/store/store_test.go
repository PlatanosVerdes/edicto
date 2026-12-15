package store

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/PlatanosVerdes/edicto/internal/ident"
)

var (
	testKey  = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))
	otherKey = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{8}, 32))
)

func TestStoreRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	s, err := Open(path, testKey)
	if err != nil {
		t.Fatal(err)
	}
	if added, err := s.Add(Watch{Kind: ident.Plate, ID: "1234ABC", Name: "coche"}); err != nil || !added {
		t.Fatalf("Add = %v, %v", added, err)
	}
	if added, _ := s.Add(Watch{Kind: ident.Plate, ID: "1234ABC", Name: "XSR"}); added {
		t.Error("second Add of the same id reported it as new")
	}
	s.Add(Watch{Kind: ident.Person, ID: "12345678Z", Name: "Yo"})
	fresh, err := s.MarkSeen("1234ABC", []string{"A", "B", "A"})
	if err != nil || !reflect.DeepEqual(fresh, []string{"A", "B"}) {
		t.Fatalf("MarkSeen = %v, %v", fresh, err)
	}
	if fresh, _ := s.MarkSeen("1234ABC", []string{"B", "C"}); !reflect.DeepEqual(fresh, []string{"C"}) {
		t.Errorf("second MarkSeen = %v, want [C]", fresh)
	}
	if fresh, _ := s.MarkSeen("9999ZZZ", []string{"X"}); fresh != nil {
		t.Errorf("MarkSeen for an unknown id = %v", fresh)
	}

	raw, _ := os.ReadFile(path)
	if bytes.Contains(raw, []byte("12345678Z")) || bytes.Contains(raw, []byte("1234ABC")) {
		t.Fatal("ids are readable in the file")
	}

	reopened, err := Open(path, testKey)
	if err != nil {
		t.Fatal(err)
	}
	st := reopened.Snapshot()
	if len(st.Watches) != 2 || st.Watches[0].Name != "XSR" || st.Watches[1].Kind != ident.Person {
		t.Errorf("watches after reopen = %+v", st.Watches)
	}
	if !reflect.DeepEqual(st.Seen["1234ABC"], []string{"A", "B", "C"}) {
		t.Errorf("seen after reopen = %v", st.Seen)
	}
	ref := reopened.Ref("12345678Z")
	w, ok := reopened.ByRef(ref)
	if !ok || w.ID != "12345678Z" || strings.Contains(ref, "5678") {
		t.Errorf("ByRef = %+v, %v", w, ok)
	}

	if removed, _ := reopened.Remove("1234ABC"); !removed {
		t.Error("Remove did not find the id")
	}
	if st := reopened.Snapshot(); len(st.Watches) != 1 || st.Seen["1234ABC"] != nil {
		t.Errorf("after Remove = %+v", st)
	}
}

func TestRefDependsOnTheKey(t *testing.T) {
	a, _ := Open(filepath.Join(t.TempDir(), "a"), testKey)
	b, _ := Open(filepath.Join(t.TempDir(), "b"), otherKey)
	if a.Ref("12345678Z") == b.Ref("12345678Z") {
		t.Error("the ref does not depend on the key")
	}
}

func TestWrongKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	s, _ := Open(path, testKey)
	s.Add(Watch{Kind: ident.Plate, ID: "1234ABC"})
	if _, err := Open(path, otherKey); err == nil {
		t.Error("opened with another key")
	}
	for _, bad := range []string{"", "short", base64.StdEncoding.EncodeToString([]byte("16 bytes only!!!"))} {
		if _, err := Open(path, bad); err == nil {
			t.Errorf("accepted key %q", bad)
		}
	}
}

func TestMigratesThePlaintextState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	old := `{"vehicles":[{"plate":"1234ABC","name":"XSR"}],"seen":{"1234ABC":["BOE-N-1"]},` +
		`"last_check":"2026-12-15T10:32:00+01:00"}`
	os.WriteFile(path, []byte(old), 0o600)

	s, err := Open(path, testKey)
	if err != nil {
		t.Fatal(err)
	}
	st := s.Snapshot()
	want := []Watch{{Kind: ident.Plate, ID: "1234ABC", Name: "XSR"}}
	if !reflect.DeepEqual(st.Watches, want) || !reflect.DeepEqual(st.Seen["1234ABC"], []string{"BOE-N-1"}) ||
		st.LastCheck.IsZero() {
		t.Errorf("migrated state = %+v", st)
	}
	raw, _ := os.ReadFile(path)
	if !bytes.HasPrefix(raw, []byte(magic)) || bytes.Contains(raw, []byte("1234ABC")) {
		t.Error("the old file was not encrypted in place")
	}
	if again, err := Open(path, testKey); err != nil || len(again.Snapshot().Watches) != 1 {
		t.Errorf("reopening the migrated file: %v", err)
	}
}
