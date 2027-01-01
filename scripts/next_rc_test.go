// Package scripts holds the tests of the release scripts beside it.
package scripts

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The newest rc is always main, whichever runs a newer merge cancelled.
func TestNextRC(t *testing.T) {
	script, err := filepath.Abs("next-rc.sh")
	if err != nil {
		t.Fatal(err)
	}
	// Opened here too, or go test would answer from its cache after a change to it.
	if _, err := os.ReadFile(script); err != nil {
		t.Fatal(err)
	}
	// A step is a tag ("v…"), or a commit: the file it changes, then its subject.
	for _, c := range []struct {
		name  string
		steps []string
		want  string
	}{
		{"already released", nil, ""},
		{"a change", []string{"a fix"}, "v0.1.1-rc1"},
		{"another change", []string{"a fix", "v0.1.1-rc1", "a more"}, "v0.1.1-rc2"},
		{"a cut after the change's rc", []string{"a fix", "v0.1.1-rc1", "CHANGELOG.md CHANGELOG: cut v0.1.1"}, ""},
		{"a cut after the promotion", []string{"a fix", "v0.1.1-rc1", "v0.1.1", "CHANGELOG.md CHANGELOG: cut v0.1.1"}, ""},
		{"a cut that overtook the change", []string{"a fix", "CHANGELOG.md CHANGELOG: cut v0.1.1"}, "v0.1.1-rc1"},
		{"a cut that overtook a later change", []string{"a fix", "v0.1.1-rc1", "a more", "CHANGELOG.md Merge release v0.1.1"}, "v0.1.1-rc2"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			run := func(name string, args ...string) string {
				t.Helper()
				cmd := exec.Command(name, args...)
				cmd.Dir = dir
				cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
					"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("%s %v: %v\n%s", name, args, err, out)
				}
				return strings.TrimSpace(string(out))
			}
			commit := func(file, subject string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, file), []byte(subject), 0o644); err != nil {
					t.Fatal(err)
				}
				run("git", "add", file)
				run("git", "commit", "-q", "-m", subject)
			}
			run("git", "init", "-q")
			commit("a", "first")
			run("git", "tag", "v0.1.0")
			for _, s := range c.steps {
				if strings.HasPrefix(s, "v") {
					run("git", "tag", s)
					continue
				}
				file, subject, _ := strings.Cut(s, " ")
				commit(file, subject)
			}
			if got := run("bash", script); got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}
