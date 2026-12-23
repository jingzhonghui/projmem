package projmem

import (
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// Home returns the global projmem directory. PROJMEM_HOME overrides the
// default ~/.projmem for tests and custom setups.
func Home() string {
	if h := strings.TrimSpace(os.Getenv("PROJMEM_HOME")); h != "" {
		return h
	}
	h, err := os.UserHomeDir()
	if err != nil || h == "" {
		return filepath.Join(".", ".projmem")
	}
	return filepath.Join(h, ".projmem")
}

// CanonicalizeRemote normalizes SSH/HTTPS styles of a Git remote into
// host/path (or path:<absolute> for local remotes).
func CanonicalizeRemote(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false
	}
	if strings.HasPrefix(raw, "file://") {
		u, err := url.Parse(raw)
		if err != nil {
			return "", false
		}
		p, err := filepath.Abs(filepath.Clean(u.Path))
		if err != nil || p == "" {
			return "", false
		}
		return canonicalLocalPath(p), true
	}
	if strings.HasPrefix(raw, "/") {
		return canonicalLocalPath(raw), true
	}
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" {
			return "", false
		}
		host := strings.ToLower(u.Hostname())
		if host == "" {
			return "", false
		}
		if port := u.Port(); port != "" {
			defaultPort := map[string]string{
				"http": "80", "https": "443", "ssh": "22", "git": "9418",
			}[strings.ToLower(u.Scheme)]
			if port != defaultPort {
				host += ":" + port
			}
		}
		path := strings.Trim(u.Path, "/")
		path = strings.TrimSuffix(path, ".git")
		path = strings.TrimRight(path, "/")
		if path == "" {
			return "", false
		}
		return host + "/" + path, true
	}
	// SCP-like syntax: git@host:path (or host:path).
	if i := strings.Index(raw, ":"); i > 0 && !strings.Contains(raw[:i], "/") {
		left := raw[:i]
		host := left
		if j := strings.LastIndex(left, "@"); j >= 0 {
			host = left[j+1:]
		}
		host = strings.ToLower(host)
		path := strings.Trim(raw[i+1:], "/")
		path = strings.TrimSuffix(path, ".git")
		path = strings.TrimRight(path, "/")
		if host == "" || path == "" {
			return "", false
		}
		return host + "/" + path, true
	}
	return "", false
}

func canonicalLocalPath(p string) string {
	p = filepath.Clean(p)
	s := filepath.ToSlash(p)
	s = strings.TrimRight(s, "/")
	s = strings.TrimSuffix(s, ".git")
	if s == "" {
		s = "/"
	}
	return "path:" + s
}

func looksLikeLocalRemote(raw, base string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false
	}
	if strings.HasPrefix(raw, "file://") || strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, ".") {
		return true
	}
	if strings.Contains(raw, "://") {
		return false
	}
	if i := strings.Index(raw, ":"); i > 0 && !strings.Contains(raw[:i], "/") {
		// Could be scp style (git@host:path) or host:path. If the right side
		// looks like an absolute or relative path, ambiguous; prefer remote.
		return false
	}
	// e.g. "repo.git" or "sub/dir" without scheme is a local path.
	if _, err := os.Stat(filepath.Join(base, raw)); err == nil {
		return true
	}
	return strings.HasSuffix(raw, ".git") || strings.Contains(raw, string(filepath.Separator))
}

func canonicalRemote(raw, base string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "file://") {
		return CanonicalizeRemote(raw)
	}
	if looksLikeLocalRemote(raw, base) {
		p := raw
		if !filepath.IsAbs(p) {
			p = filepath.Join(base, p)
		}
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		return canonicalLocalPath(p), true
	}
	return CanonicalizeRemote(raw)
}

// KeyForCanonical returns a stable, filesystem-safe project key.
func KeyForCanonical(canonical string) string {
	sum := sha256.Sum256([]byte(canonical))
	return hex.EncodeToString(sum[:])[:16]
}

func nameFromCanonical(canonical string) string {
	if strings.HasPrefix(canonical, "path:") {
		return filepath.Base(strings.TrimPrefix(canonical, "path:"))
	}
	parts := strings.Split(strings.Trim(canonical, "/"), "/")
	if len(parts) > 0 && parts[len(parts)-1] != "" {
		return parts[len(parts)-1]
	}
	return canonical
}

func runGit(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func uniqueSorted(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// DetectRepo resolves the current directory to a stable repository identity.
// It never reads or writes the memory store.
func DetectRepo(cwd string) (RepoIdentity, error) {
	abs, err := filepath.Abs(cwd)
	if err != nil {
		return RepoIdentity{}, err
	}
	root := abs
	if top, err := runGit(abs, "rev-parse", "--show-toplevel"); err == nil && top != "" {
		root = top
	}
	remoteNamesOut, gitOK := runGit(root, "remote")
	remoteCanon := map[string]string{}
	if gitOK == nil {
		for _, name := range strings.Split(remoteNamesOut, "\n") {
			name = strings.TrimSpace(name)
			if name == "" {
				continue
			}
			raw, err := runGit(root, "remote", "get-url", name)
			if err != nil || raw == "" {
				continue
			}
			if c, ok := canonicalRemote(raw, root); ok {
				remoteCanon[name] = c
			}
		}
	}

	identity := RepoIdentity{Root: root}
	if len(remoteCanon) == 0 {
		fallback := canonicalLocalPath(root)
		identity.CanonicalURL = fallback
		identity.Aliases = []string{fallback}
		identity.Fallback = true
		identity.Name = filepath.Base(root)
		return identity, nil
	}

	var names []string
	for n := range remoteCanon {
		names = append(names, n)
	}
	sort.Strings(names)
	primary := names[0]
	if _, ok := remoteCanon["origin"]; ok {
		primary = "origin"
	}
	identity.CanonicalURL = remoteCanon[primary]
	var aliases []string
	for _, n := range names {
		if c := remoteCanon[n]; c != "" {
			aliases = append(aliases, c)
		}
	}
	identity.Aliases = uniqueSorted(aliases)
	identity.Name = nameFromCanonical(identity.CanonicalURL)
	return identity, nil
}

func RepoMatches(identity RepoIdentity, p Project) bool {
	candidates := append([]string{identity.CanonicalURL}, identity.Aliases...)
	for _, c := range candidates {
		if c == "" {
			continue
		}
		if c == p.CanonicalURL {
			return true
		}
		for _, a := range p.Aliases {
			if c == a {
				return true
			}
		}
	}
	return false
}
