// Package store keeps the watched plates and the notices already reported, in one JSON file.
package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

type Vehicle struct {
	Plate string `json:"plate"`
	Name  string `json:"name,omitempty"`
}

type State struct {
	Vehicles  []Vehicle           `json:"vehicles"`
	Seen      map[string][]string `json:"seen"` // plate -> notice ids already sent
	LastCheck time.Time           `json:"last_check,omitzero"`
	LastError string              `json:"last_error,omitempty"`
}

type Store struct {
	path string
	mu   sync.Mutex
	st   State
}

func Open(path string) (*Store, error) {
	s := &Store{path: path, st: State{Seen: map[string][]string{}}}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &s.st); err != nil {
		return nil, err
	}
	if s.st.Seen == nil {
		s.st.Seen = map[string][]string{}
	}
	return s, nil
}

// Snapshot returns a copy safe to read without the lock.
func (s *Store) Snapshot() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.st
	c.Vehicles = slices.Clone(s.st.Vehicles)
	c.Seen = make(map[string][]string, len(s.st.Seen))
	for k, v := range s.st.Seen {
		c.Seen[k] = slices.Clone(v)
	}
	return c
}

// Add stores a plate, or renames it when it is already there. It reports whether the plate is new.
func (s *Store) Add(v Vehicle) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.st.Vehicles {
		if s.st.Vehicles[i].Plate == v.Plate {
			s.st.Vehicles[i].Name = v.Name
			return false, s.save()
		}
	}
	s.st.Vehicles = append(s.st.Vehicles, v)
	return true, s.save()
}

func (s *Store) Remove(plate string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.st.Vehicles, func(v Vehicle) bool { return v.Plate == plate })
	if i < 0 {
		return false, nil
	}
	s.st.Vehicles = slices.Delete(s.st.Vehicles, i, i+1)
	delete(s.st.Seen, plate)
	return true, s.save()
}

// MarkSeen records notice ids for a plate and returns the ones not recorded before.
func (s *Store) MarkSeen(plate string, ids []string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !slices.ContainsFunc(s.st.Vehicles, func(v Vehicle) bool { return v.Plate == plate }) {
		return nil, nil // removed while the check ran
	}
	var fresh []string
	for _, id := range ids {
		if !slices.Contains(s.st.Seen[plate], id) && !slices.Contains(fresh, id) {
			fresh = append(fresh, id)
		}
	}
	if len(fresh) == 0 {
		return nil, nil
	}
	s.st.Seen[plate] = append(s.st.Seen[plate], fresh...)
	return fresh, s.save()
}

func (s *Store) Checked(at time.Time, checkErr error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.st.LastCheck = at
	s.st.LastError = ""
	if checkErr != nil {
		s.st.LastError = checkErr.Error()
	}
	return s.save()
}

func (s *Store) save() error {
	raw, err := json.MarshalIndent(s.st, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}
