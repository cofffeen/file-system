package store

import (
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"time"
)

type FileEntry struct {
	Name      string    `json:"name"`
	Dir       string    `json:"dir"`
	MessageID int       `json:"message_id"`
	FileID    string    `json:"file_id"`
	Size      int64     `json:"size"`
	CTime     time.Time `json:"ctime"`
	MTime     time.Time `json:"mtime"`
}

type data struct {
	Files map[string]*FileEntry `json:"files"`
	Dirs  map[string]bool       `json:"dirs"`
}

type Store struct {
	mu   sync.RWMutex
	path string
	d    data
}

func Load(path string) (*Store, error) {
	s := &Store{
		path: path,
		d: data{
			Files: make(map[string]*FileEntry),
			Dirs:  make(map[string]bool),
		},
	}
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return s, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	if err := json.Unmarshal(b, &s.d); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", path, err)
	}
	if s.d.Files == nil {
		s.d.Files = make(map[string]*FileEntry)
	}
	if s.d.Dirs == nil {
		s.d.Dirs = make(map[string]bool)
	}
	return s, nil
}

func (s *Store) saveLocked() error {
	b, err := json.MarshalIndent(s.d, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

func key(dir, name string) string { return dir + "/" + name }

func (s *Store) Get(dir, name string) (*FileEntry, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	e, ok := s.d.Files[key(dir, name)]
	return e, ok
}

func (s *Store) ListDir(dir string) []*FileEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*FileEntry, 0)
	for _, e := range s.d.Files {
		if e.Dir == dir {
			out = append(out, e)
		}
	}
	return out
}

func (s *Store) ListDirs() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]string, 0, len(s.d.Dirs))
	for d := range s.d.Dirs {
		out = append(out, d)
	}
	return out
}

func (s *Store) DirExists(dir string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.d.Dirs[dir]
}

func (s *Store) Put(e *FileEntry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.d.Files[key(e.Dir, e.Name)] = e
	return s.saveLocked()
}

func (s *Store) Delete(dir, name string) (*FileEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := key(dir, name)
	e, ok := s.d.Files[k]
	if !ok {
		return nil, fmt.Errorf("not found: %s", k)
	}
	delete(s.d.Files, k)
	return e, s.saveLocked()
}

func (s *Store) MakeDir(dir string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.d.Dirs[dir] = true
	return s.saveLocked()
}

func (s *Store) RemoveDir(dir string) ([]*FileEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var removed []*FileEntry
	for k, e := range s.d.Files {
		if e.Dir == dir {
			removed = append(removed, e)
			delete(s.d.Files, k)
		}
	}
	delete(s.d.Dirs, dir)
	return removed, s.saveLocked()
}
