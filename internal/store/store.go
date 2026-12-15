// Package store keeps what edicto watches and the notices already reported, in one file encrypted
// with AES-256-GCM: it holds DNIs.
package store

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/PlatanosVerdes/edicto/internal/ident"
)

type Watch struct {
	Kind ident.Kind `json:"kind"`
	ID   string     `json:"id"`
	Name string     `json:"name,omitempty"`
}

type State struct {
	Watches   []Watch             `json:"watches"`
	Seen      map[string][]string `json:"seen"` // id -> notice ids already sent
	LastCheck time.Time           `json:"last_check,omitzero"`
	LastError string              `json:"last_error,omitempty"`
}

// legacy is the plaintext layout before people and encryption.
type legacy struct {
	Vehicles []struct {
		Plate string `json:"plate"`
		Name  string `json:"name"`
	} `json:"vehicles"`
}

// magic starts an encrypted file, so a plaintext one is told apart and migrated.
const magic = "edicto1:"

type Store struct {
	path   string
	aead   cipher.AEAD
	refKey []byte
	mu     sync.Mutex
	st     State
}

// Open reads the state with a base64 32-byte key, encrypting a plaintext file on the spot.
func Open(path, key string) (*Store, error) {
	raw, err := base64.StdEncoding.DecodeString(key)
	if err != nil || len(raw) != 32 {
		return nil, errors.New("the state key must be 32 bytes in base64 (openssl rand -base64 32)")
	}
	block, _ := aes.NewCipher(raw)
	aead, _ := cipher.NewGCM(block)
	refKey := sha256.Sum256(append([]byte("ref:"), raw...))
	s := &Store{path: path, aead: aead, refKey: refKey[:], st: State{Seen: map[string][]string{}}}

	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	plain, encrypted := []byte(nil), len(data) >= len(magic) && string(data[:len(magic)]) == magic
	if encrypted {
		if plain, err = s.open(data[len(magic):]); err != nil {
			return nil, err
		}
	} else {
		plain = data
	}
	if err := json.Unmarshal(plain, &s.st); err != nil {
		return nil, err
	}
	var old legacy
	_ = json.Unmarshal(plain, &old)
	for _, v := range old.Vehicles {
		s.st.Watches = append(s.st.Watches, Watch{Kind: ident.Plate, ID: v.Plate, Name: v.Name})
	}
	if s.st.Seen == nil {
		s.st.Seen = map[string][]string{}
	}
	if !encrypted {
		if err := s.save(); err != nil {
			return nil, fmt.Errorf("encrypting the old state: %w", err)
		}
	}
	return s, nil
}

func (s *Store) open(sealed []byte) ([]byte, error) {
	n := s.aead.NonceSize()
	if len(sealed) < n {
		return nil, errors.New("the state file is truncated")
	}
	plain, err := s.aead.Open(nil, sealed[:n], sealed[n:], nil)
	if err != nil {
		return nil, errors.New("the state file does not open with this key")
	}
	return plain, nil
}

// Snapshot returns a copy safe to read without the lock.
func (s *Store) Snapshot() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.st
	c.Watches = slices.Clone(s.st.Watches)
	c.Seen = make(map[string][]string, len(s.st.Seen))
	for k, v := range s.st.Seen {
		c.Seen[k] = slices.Clone(v)
	}
	return c
}

// Ref names a watch in button data without the id. Keyed, because a DNI has few enough values
// to recover from a plain hash.
func (s *Store) Ref(id string) string {
	mac := hmac.New(sha256.New, s.refKey)
	mac.Write([]byte(id))
	return hex.EncodeToString(mac.Sum(nil)[:6])
}

// ByRef finds a watch from its Ref.
func (s *Store) ByRef(ref string) (Watch, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, w := range s.st.Watches {
		if s.Ref(w.ID) == ref {
			return w, true
		}
	}
	return Watch{}, false
}

// Add stores a watch, or renames it when it is already there. It reports whether it is new.
func (s *Store) Add(w Watch) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.st.Watches {
		if s.st.Watches[i].ID == w.ID {
			s.st.Watches[i].Name = w.Name
			return false, s.save()
		}
	}
	s.st.Watches = append(s.st.Watches, w)
	return true, s.save()
}

func (s *Store) Remove(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.st.Watches, func(w Watch) bool { return w.ID == id })
	if i < 0 {
		return false, nil
	}
	s.st.Watches = slices.Delete(s.st.Watches, i, i+1)
	delete(s.st.Seen, id)
	return true, s.save()
}

// MarkSeen records notice ids for a watch and returns the ones not recorded before.
func (s *Store) MarkSeen(id string, notices []string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !slices.ContainsFunc(s.st.Watches, func(w Watch) bool { return w.ID == id }) {
		return nil, nil // removed while the check ran
	}
	var fresh []string
	for _, n := range notices {
		if !slices.Contains(s.st.Seen[id], n) && !slices.Contains(fresh, n) {
			fresh = append(fresh, n)
		}
	}
	if len(fresh) == 0 {
		return nil, nil
	}
	s.st.Seen[id] = append(s.st.Seen[id], fresh...)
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
	plain, err := json.Marshal(s.st)
	if err != nil {
		return err
	}
	nonce := make([]byte, s.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	data := append([]byte(magic), s.aead.Seal(nonce, nonce, plain, nil)...)
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}
