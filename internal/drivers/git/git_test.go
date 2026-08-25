package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// upstream builds a small real repository to mirror. Using real git rather than
// a fake keeps the test honest about what --mirror actually does.
func upstream(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@e",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@e")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	run("init", "-q", "-b", "main")
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one"), 0o644)
	run("add", "-A")
	run("commit", "-qm", "one")
	run("tag", "v0.1.0")
	run("branch", "side")
	return dir
}

func commitMore(t *testing.T, dir string) {
	t.Helper()
	os.WriteFile(filepath.Join(dir, "b.txt"), []byte("two"), 0o644)
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-qm", "two"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@e",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@e")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
}

func TestCloneThenUpdateIsIdempotent(t *testing.T) {
	up := upstream(t)
	dest := filepath.Join(t.TempDir(), "thing.git")
	ctx := context.Background()

	if r := Sync(ctx, up, dest); r.Err != nil || r.Action != "cloned" {
		t.Fatalf("first sync = %s, %v", r.Action, r.Err)
	}
	// Running again must update in place, not re-clone.
	if r := Sync(ctx, up, dest); r.Err != nil || r.Action != "unchanged" {
		t.Fatalf("second sync = %s, %v; want unchanged", r.Action, r.Err)
	}
	commitMore(t, up)
	if r := Sync(ctx, up, dest); r.Err != nil || r.Action != "updated" {
		t.Fatalf("third sync = %s, %v; want updated", r.Action, r.Err)
	}
}

func TestMirrorPreservesBranchesAndTags(t *testing.T) {
	// The reason the spec chose --mirror over a working tree.
	up := upstream(t)
	dest := filepath.Join(t.TempDir(), "thing.git")
	if r := Sync(context.Background(), up, dest); r.Err != nil {
		t.Fatal(r.Err)
	}
	out, err := exec.Command("git", "--git-dir", dest, "show-ref").CombinedOutput()
	if err != nil {
		t.Fatal(err)
	}
	refs := string(out)
	for _, want := range []string{"refs/heads/main", "refs/heads/side", "refs/tags/v0.1.0"} {
		if !contains(refs, want) {
			t.Errorf("mirror lost %s:\n%s", want, refs)
		}
	}
}

func TestVanishedRemoteLeavesTheMirrorAlone(t *testing.T) {
	// The single most important behaviour in the failure model: that mirror may
	// now be the only copy in existence.
	up := upstream(t)
	dest := filepath.Join(t.TempDir(), "thing.git")
	ctx := context.Background()
	if r := Sync(ctx, up, dest); r.Err != nil {
		t.Fatal(r.Err)
	}
	os.RemoveAll(up)

	r := Sync(ctx, up, dest)
	if r.Err == nil {
		t.Error("expected the update against a vanished remote to report an error")
	}
	if r.Action != "failed" {
		t.Errorf("action = %q, want failed", r.Action)
	}
	if _, err := os.Stat(filepath.Join(dest, "HEAD")); err != nil {
		t.Fatal("the mirror was destroyed when its remote vanished — this must never happen")
	}
	out, _ := exec.Command("git", "--git-dir", dest, "show-ref").CombinedOutput()
	if !contains(string(out), "refs/tags/v0.1.0") {
		t.Error("the mirror lost refs after its remote vanished")
	}
}

func TestFailedCloneLeavesNoHalfWrittenMirror(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "thing.git")
	r := Sync(context.Background(), "/definitely/not/a/repo", dest)
	if r.Err == nil {
		t.Fatal("expected a clone of a nonexistent path to fail")
	}
	if _, err := os.Stat(dest); err == nil {
		t.Error("a failed clone must not leave a directory the next run mistakes for a mirror")
	}
}

func TestNoSourceURLIsSkippedNotFailed(t *testing.T) {
	r := Sync(context.Background(), "", filepath.Join(t.TempDir(), "x.git"))
	if r.Action != "skipped" {
		t.Errorf("action = %q, want skipped", r.Action)
	}
}

func contains(haystack, needle string) bool {
	return len(haystack) >= len(needle) && (func() bool {
		for i := 0; i+len(needle) <= len(haystack); i++ {
			if haystack[i:i+len(needle)] == needle {
				return true
			}
		}
		return false
	})()
}
