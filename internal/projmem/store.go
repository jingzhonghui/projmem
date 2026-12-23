package projmem

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

type Store struct {
	Home string
}

func NewStore(home string) *Store {
	if home == "" {
		home = Home()
	}
	return &Store{Home: home}
}

type ProjectStore struct {
	Store   *Store
	Project *Project
	Dir     string
}

func (s *Store) ProjectsDir() string { return filepath.Join(s.Home, "projects") }
func (s *Store) StateDir() string    { return filepath.Join(s.Home, "state") }
func (s *Store) SessionsDir() string { return filepath.Join(s.Home, "state", "sessions") }
func (s *Store) BinDir() string      { return filepath.Join(s.Home, "bin") }

func (s *Store) EnsureRoot() error {
	for _, d := range []string{s.Home, s.ProjectsDir(), s.StateDir(), s.SessionsDir()} {
		if err := os.MkdirAll(d, 0700); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) ProjectDir(key string) string { return filepath.Join(s.ProjectsDir(), key) }

func withFileLock(path string, fn func() error) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return fn()
}

func atomicWrite(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() {
		_ = f.Close()
		_ = os.Remove(tmp)
	}()
	if err := f.Chmod(perm); err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (s *Store) LoadProject(key string) (*Project, error) {
	b, err := os.ReadFile(filepath.Join(s.ProjectDir(key), "project.json"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	var p Project
	if err := json.Unmarshal(b, &p); err != nil {
		return nil, fmt.Errorf("decode project: %w", err)
	}
	return &p, nil
}

func (s *Store) SaveProject(p Project) error {
	if err := s.EnsureRoot(); err != nil {
		return err
	}
	if err := os.MkdirAll(s.ProjectDir(p.Key), 0700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	return atomicWrite(filepath.Join(s.ProjectDir(p.Key), "project.json"), append(b, '\n'), 0600)
}

func (s *Store) ListProjects() ([]Project, error) {
	if err := s.EnsureRoot(); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(s.ProjectsDir())
	if err != nil {
		return nil, err
	}
	var out []Project
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(s.ProjectsDir(), e.Name(), "project.json"))
		if err != nil {
			continue
		}
		var p Project
		if err := json.Unmarshal(b, &p); err != nil {
			continue
		}
		out = append(out, p)
	}
	return out, nil
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// OpenProject resolves cwd to a repo identity and finds or creates the global
// project record.
func OpenProject(store *Store, cwd string) (*ProjectStore, error) {
	if store == nil {
		store = NewStore("")
	}
	if err := store.EnsureRoot(); err != nil {
		return nil, err
	}
	ident, err := DetectRepo(cwd)
	if err != nil {
		return nil, err
	}
	lockPath := filepath.Join(store.Home, ".resolve.lock")
	var result *Project
	err = withFileLock(lockPath, func() error {
		projects, err := store.ListProjects()
		if err != nil {
			return err
		}
		for i := range projects {
			p := projects[i]
			if RepoMatches(ident, p) {
				aliases := uniqueSorted(append(append([]string{}, p.Aliases...), ident.Aliases...))
				if !equalStrings(aliases, p.Aliases) {
					p.Aliases = aliases
					p.UpdatedAt = time.Now().UTC()
					if err := store.SaveProject(p); err != nil {
						return err
					}
				}
				result = &p
				return nil
			}
		}
		key := KeyForCanonical(ident.CanonicalURL)
		// Extremely unlikely hash collision; avoid overwriting a different project.
		if existing, err := store.LoadProject(key); err == nil && existing.CanonicalURL != ident.CanonicalURL {
			return fmt.Errorf("project key collision for %s", ident.CanonicalURL)
		}
		now := time.Now().UTC()
		p := Project{
			Key:          key,
			CanonicalURL: ident.CanonicalURL,
			Aliases:      uniqueSorted(ident.Aliases),
			Name:         ident.Name,
			Fallback:     ident.Fallback,
			CreatedAt:    now,
			UpdatedAt:    now,
		}
		if err := store.SaveProject(p); err != nil {
			return err
		}
		result = &p
		return nil
	})
	if err != nil {
		return nil, err
	}
	dir := store.ProjectDir(result.Key)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	return &ProjectStore{Store: store, Project: result, Dir: dir}, nil
}
