package session

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// AliasStore persists user-defined session display names as a simple
// JSON map (session ID -> display name) at ~/.config/naviclaude/session-names.json.
type AliasStore struct {
	path    string
	mu      sync.RWMutex
	aliases map[string]string

	// loadErr keeps the last read error so LoadErr can tell corrupt from empty.
	loadErr error
	stamp   fileStamp // the file as last read or written
}

// NewAliasStore creates a store that reads/writes to path.
// If path is empty, DefaultAliasPath() is used.
func NewAliasStore(path string) *AliasStore {
	if path == "" {
		path = DefaultAliasPath()
	}
	s := &AliasStore{path: path, aliases: make(map[string]string)}
	s.load()
	return s
}

// DefaultAliasPath returns ~/.config/naviclaude/session-names.json.
func DefaultAliasPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "naviclaude", "session-names.json")
}

// All returns a copy of all aliases, read again when another instance or the web page
// changed the file.
func (s *AliasStore) All() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.path != "" && stampOf(s.path) != s.stamp {
		s.load()
	}
	out := make(map[string]string, len(s.aliases))
	for k, v := range s.aliases {
		out[k] = v
	}
	return out
}

// Set stores (or, for an empty name, removes) a session's display name. It merges into the
// file as it is now: other naviClaude instances write it too.
func (s *AliasStore) Set(sessionID, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	aliases := s.aliases
	if s.path != "" {
		unlock, err := lockDir(filepath.Dir(s.path))
		if err == nil { // some network homes can't lock a directory; a rename still has to work
			defer unlock()
		}
		if aliases, err = readAliases(s.path); err != nil {
			return fmt.Errorf("cannot read %s, so it was left as it is: %w", s.path, err)
		}
	}
	if name == "" {
		delete(aliases, sessionID)
	} else {
		aliases[sessionID] = name
	}
	if err := s.save(aliases); err != nil {
		return err
	}
	s.aliases, s.loadErr, s.stamp = aliases, nil, stampOf(s.path)
	return nil
}

// LoadErr returns the last read error; nil when the file loaded or was missing.
func (s *AliasStore) LoadErr() error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.loadErr
}

func (s *AliasStore) load() {
	s.stamp = stampOf(s.path)
	aliases, err := readAliases(s.path)
	if err == nil {
		s.aliases = aliases
	}
	s.loadErr = err
}

// readAliases reads the file at path; a missing or empty one holds no names.
func readAliases(path string) (map[string]string, error) {
	aliases := map[string]string{}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) || (err == nil && len(bytes.TrimSpace(data)) == 0) {
		return aliases, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &aliases); err != nil {
		return nil, err
	}
	if aliases == nil { // the file says null
		aliases = map[string]string{}
	}
	return aliases, nil
}

// save writes via a temp file and rename so neither readers nor a crash see a
// partial file. Callers hold s.mu.
func (s *AliasStore) save(aliases map[string]string) error {
	if s.path == "" {
		return nil
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(aliases, "", "  ")
	if err != nil {
		return err
	}

	tmp, err := os.CreateTemp(dir, ".session-names-*.json.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	// Best-effort cleanup if we fail before the rename succeeds.
	defer func() {
		if tmpName != "" {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmpName, s.path); err != nil {
		return err
	}
	// Rename succeeded; suppress the deferred cleanup.
	tmpName = ""
	return nil
}
