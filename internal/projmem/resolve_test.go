package projmem

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func initRepo(t *testing.T, remote string) string {
	t.Helper()
	dir := t.TempDir()
	gitRun(t, dir, "init", "-q")
	if remote != "" {
		gitRun(t, dir, "remote", "add", "origin", remote)
	}
	return dir
}

func TestCanonicalizeRemote(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"git@github.com:org/repo.git", "github.com/org/repo", true},
		{"https://github.com/org/repo.git", "github.com/org/repo", true},
		{"ssh://git@github.com/org/repo/", "github.com/org/repo", true},
		{"https://user:pass@GitHub.com:443/org/repo.git", "github.com/org/repo", true},
		{"ssh://git@git.example.com:2222/team/repo.git", "git.example.com:2222/team/repo", true},
		{"file:///tmp/a/repo.git", "path:/tmp/a/repo", true},
		{"not a url", "", false},
		{"", "", false},
	}
	for _, c := range cases {
		got, ok := CanonicalizeRemote(c.in)
		if ok != c.ok || got != c.want {
			t.Errorf("CanonicalizeRemote(%q) = %q,%v want %q,%v", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestDetectRepoAndMatchingAcrossPaths(t *testing.T) {
	dir1 := initRepo(t, "git@github.com:org/repo.git")
	dir2 := initRepo(t, "https://github.com/org/repo.git")
	id1, err := DetectRepo(dir1)
	if err != nil {
		t.Fatal(err)
	}
	id2, err := DetectRepo(dir2)
	if err != nil {
		t.Fatal(err)
	}
	if id1.CanonicalURL != "github.com/org/repo" || id2.CanonicalURL != "github.com/org/repo" {
		t.Fatalf("unexpected canonicals: %q %q", id1.CanonicalURL, id2.CanonicalURL)
	}
	if KeyForCanonical(id1.CanonicalURL) != KeyForCanonical(id2.CanonicalURL) {
		t.Fatal("keys differ for same repo")
	}

	store := NewStore(t.TempDir())
	p1, err := OpenProject(store, dir1)
	if err != nil {
		t.Fatal(err)
	}
	p2, err := OpenProject(store, dir2)
	if err != nil {
		t.Fatal(err)
	}
	if p1.Project.Key != p2.Project.Key {
		t.Fatalf("same repo URL created different projects: %s %s", p1.Project.Key, p2.Project.Key)
	}
	// Check file permissions are private.
	info, err := os.Stat(filepath.Join(p1.Dir, "project.json"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("project.json mode = %o", info.Mode().Perm())
	}
}

func TestDetectRepoFallbackNonGit(t *testing.T) {
	dir1 := t.TempDir()
	dir2 := t.TempDir()
	id1, err := DetectRepo(dir1)
	if err != nil {
		t.Fatal(err)
	}
	if !id1.Fallback || id1.CanonicalURL == "" || id1.CanonicalURL[:5] != "path:" {
		t.Fatalf("unexpected fallback identity: %+v", id1)
	}
	store := NewStore(t.TempDir())
	p1, err := OpenProject(store, dir1)
	if err != nil {
		t.Fatal(err)
	}
	p2, err := OpenProject(store, dir2)
	if err != nil {
		t.Fatal(err)
	}
	if p1.Project.Key == p2.Project.Key {
		t.Fatal("different non-git dirs should not share project")
	}
}

func TestConcurrentAddEntries(t *testing.T) {
	ps := testProjectStore(t)
	const n = 12
	errCh := make(chan error, n)
	for i := 0; i < n; i++ {
		go func(i int) {
			_, err := AddEntry(ps, AddOptions{
				Category: CategoryPitfall,
				Text:     "concurrent entry " + string(rune('a'+i)),
			})
			errCh <- err
		}(i)
	}
	for i := 0; i < n; i++ {
		if err := <-errCh; err != nil {
			t.Fatal(err)
		}
	}
	entries, err := ListEntries(ps, ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != n {
		t.Fatalf("got %d entries, want %d", len(entries), n)
	}
}
