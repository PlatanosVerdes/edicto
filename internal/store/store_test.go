package store

import (
	"path/filepath"
	"reflect"
	"testing"
)

func TestStoreRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if added, err := s.Add(Vehicle{Plate: "1234ABC", Name: "moto"}); err != nil || !added {
		t.Fatalf("Add = %v, %v", added, err)
	}
	if added, _ := s.Add(Vehicle{Plate: "1234ABC", Name: "XSR"}); added {
		t.Error("second Add of the same plate reported it as new")
	}
	fresh, err := s.MarkSeen("1234ABC", []string{"A", "B", "A"})
	if err != nil || !reflect.DeepEqual(fresh, []string{"A", "B"}) {
		t.Fatalf("MarkSeen = %v, %v", fresh, err)
	}
	if fresh, _ := s.MarkSeen("1234ABC", []string{"B", "C"}); !reflect.DeepEqual(fresh, []string{"C"}) {
		t.Errorf("second MarkSeen = %v, want [C]", fresh)
	}
	if fresh, _ := s.MarkSeen("9999ZZZ", []string{"X"}); fresh != nil {
		t.Errorf("MarkSeen for an unknown plate = %v", fresh)
	}

	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	st := reopened.Snapshot()
	if len(st.Vehicles) != 1 || st.Vehicles[0].Name != "XSR" {
		t.Errorf("vehicles after reopen = %+v", st.Vehicles)
	}
	if !reflect.DeepEqual(st.Seen["1234ABC"], []string{"A", "B", "C"}) {
		t.Errorf("seen after reopen = %v", st.Seen)
	}

	if removed, _ := reopened.Remove("1234ABC"); !removed {
		t.Error("Remove did not find the plate")
	}
	if st := reopened.Snapshot(); len(st.Vehicles) != 0 || st.Seen["1234ABC"] != nil {
		t.Errorf("after Remove = %+v", st)
	}
}
