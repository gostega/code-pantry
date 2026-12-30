package git

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// everything is each file under dir with its contents.
func everything(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		out[p] = ""
		if d.Type().IsRegular() {
			b, err := os.ReadFile(p)
			out[p] = string(b)
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func mirrorOf(t *testing.T, initArgs ...string) string {
	t.Helper()
	work, dest := t.TempDir(), filepath.Join(t.TempDir(), "m.git")
	gitIn(t, work, append([]string{"init", "-q", "-b", "main"}, initArgs...)...)
	os.WriteFile(filepath.Join(work, "a"), []byte(strings.Repeat("text that packs\n", 300)), 0o644)
	gitIn(t, work, "add", "-A")
	gitIn(t, work, "commit", "-qm", "one")
	gitIn(t, work, "branch", "side/line")
	gitIn(t, work, "tag", "v1")
	gitIn(t, work, "clone", "-q", "--mirror", work, dest)
	return dest
}

func loseRefs(t *testing.T, m string) {
	t.Helper()
	os.Remove(m + "/packed-refs")
	os.RemoveAll(m + "/refs")
	if err := os.MkdirAll(m+"/refs/heads", 0o755); err != nil {
		t.Fatal(err)
	}
}

func isFault(err error) bool {
	var f Fault
	return errors.As(err, &f)
}

func TestCheckApartAgreesWithCheck(t *testing.T) {
	pack := func(t *testing.T, m string) string {
		packs, _ := filepath.Glob(filepath.Join(m, "objects", "pack", "*.pack"))
		if len(packs) != 1 {
			t.Fatalf("want one pack: %q", packs)
		}
		os.Chmod(packs[0], 0o644)
		return packs[0]
	}
	for name, tc := range map[string]struct {
		init   []string
		change func(t *testing.T, m string)
		bad    bool
	}{
		"packed":             {change: func(t *testing.T, m string) { gitIn(t, m, "repack", "-adq") }},
		"refs packed":        {change: func(t *testing.T, m string) { gitIn(t, m, "pack-refs", "--all") }},
		"sha256":             {init: []string{"--object-format=sha256"}},
		"half a ref of ours": {change: func(t *testing.T, m string) { os.WriteFile(m+"/refs/heads/x.code-pantry.part", []byte("12"), 0o644) }},
		"HEAD emptied":       {bad: true, change: func(t *testing.T, m string) { os.WriteFile(m+"/HEAD", nil, 0o644) }},
		"no HEAD":            {bad: true, change: func(t *testing.T, m string) { os.Remove(m + "/HEAD") }},
		"no objects":         {bad: true, change: func(t *testing.T, m string) { os.RemoveAll(m + "/objects") }},
		"a ref to nothing": {bad: true, change: func(t *testing.T, m string) {
			os.WriteFile(m+"/refs/heads/y", []byte(strings.Repeat("1", 40)+"\n"), 0o644)
		}},
		"a ref that is not one": {bad: true, change: func(t *testing.T, m string) { os.WriteFile(m+"/refs/heads/y", []byte("rot\n"), 0o644) }},
		"every ref lost":        {bad: true, change: loseRefs},
		"refs lost, and packed": {bad: true, change: func(t *testing.T, m string) { gitIn(t, m, "repack", "-adq"); loseRefs(t, m) }},
		"packed refs emptied": {bad: true, change: func(t *testing.T, m string) {
			gitIn(t, m, "pack-refs", "--all")
			os.WriteFile(m+"/packed-refs", nil, 0o644)
		}},
		"nothing in it yet": {change: func(t *testing.T, m string) {
			os.RemoveAll(m)
			gitIn(t, filepath.Dir(m), "init", "-q", "--bare", m)
		}},
		"no branch, and a commit checked out": {change: func(t *testing.T, m string) {
			os.WriteFile(m+"/HEAD", []byte(gitIn(t, m, "rev-parse", "main")+"\n"), 0o644)
			loseRefs(t, m)
		}},
		"objects of another folder": {bad: true, change: func(t *testing.T, m string) {
			os.Rename(m+"/objects", m+"-objects")
			os.MkdirAll(m+"/objects/info", 0o755)
			os.WriteFile(m+"/objects/info/alternates", []byte(m+"-objects\n"), 0o644)
		}},
		"a pack cut short": {bad: true, change: func(t *testing.T, m string) {
			gitIn(t, m, "repack", "-adq")
			b, _ := os.ReadFile(pack(t, m))
			os.WriteFile(pack(t, m), b[:len(b)-30], 0o644)
		}},
		"a byte changed": {bad: true, change: func(t *testing.T, m string) {
			gitIn(t, m, "repack", "-adq")
			b, _ := os.ReadFile(pack(t, m))
			b[len(b)/2] ^= 0xff
			os.WriteFile(pack(t, m), b, 0o644)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			m := mirrorOf(t, tc.init...)
			if tc.change != nil {
				tc.change(t, m)
			}
			before := everything(t, m)
			err := CheckApart(context.Background(), m)
			if (err != nil) != tc.bad || err != nil && !isFault(err) {
				t.Errorf("CheckApart: %v", err)
			}
			if name != "half a ref of ours" { // which git itself takes for a broken ref
				if err := Check(context.Background(), m); (err != nil) != tc.bad || err != nil && !isFault(err) {
					t.Errorf("Check: %v", err)
				}
			}
			after := everything(t, m)
			if len(after) != len(before) {
				t.Errorf("the mirror had %d entries and has %d", len(before), len(after))
			}
			for p, was := range before {
				if after[p] != was {
					t.Errorf("%s was changed", p)
				}
			}
		})
	}
}

// A mirror on a drive that has been somewhere else. Its config asks git to fetch
// what is missing with a command of its choosing.
func TestADrivesOwnConfigIsNeverUsed(t *testing.T) {
	m := mirrorOf(t)
	// A setting that fsck itself obeys, and stops at.
	gitIn(t, m, "config", "fsck.skipList", "/nonexistent")
	if err := Check(context.Background(), m); err == nil {
		t.Fatal("fsck did not mind the setting, so this test shows nothing")
	}
	if err := CheckApart(context.Background(), m); err != nil {
		t.Errorf("the drive's config was used: %v", err)
	}

	ran := filepath.Join(t.TempDir(), "ran")
	for _, kv := range [][2]string{
		{"core.repositoryformatversion", "1"},
		{"extensions.partialclone", "origin"},
		{"remote.origin.promisor", "true"},
		{"remote.origin.url", "ext::touch " + ran},
		{"protocol.ext.allow", "always"},
		{"protocol.allow", "always"},
	} {
		gitIn(t, m, "config", kv[0], kv[1])
	}
	blob := gitIn(t, m, "rev-parse", "main:a")
	gone := filepath.Join(m, "objects", blob[:2], blob[2:])
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	// The trap is real: ordinary git, asked for the missing file, springs it.
	cmd := exec.Command("git", "--git-dir=.", "cat-file", "-p", blob)
	cmd.Dir = m
	cmd.Run()
	if _, err := os.Stat(ran); err != nil {
		t.Fatal("the trap did not spring for git itself, so this test shows nothing")
	}
	os.Remove(ran)

	if err := CheckApart(context.Background(), m); err == nil {
		t.Error("a missing object was not noticed")
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("the drive's config was used, and ran a command")
	}
}

// git reads what a link leads to, so with the drive's objects somewhere else on
// this machine it finds nothing wrong.
func TestObjectsHaveToBeOnTheDrive(t *testing.T) {
	for _, what := range []string{"objects", "objects/pack"} {
		m := mirrorOf(t)
		gitIn(t, m, "repack", "-adq")
		away := filepath.Join(t.TempDir(), "away")
		if err := os.Rename(filepath.Join(m, what), away); err != nil {
			t.Fatal(err)
		}
		os.Symlink(away, filepath.Join(m, what))
		if err := CheckApart(context.Background(), m); !isFault(err) {
			t.Errorf("%s as a link: %v", what, err)
		}
	}
}

func TestAPipeDoesNotHoldTheCheckUp(t *testing.T) {
	for _, name := range []string{"config", "HEAD", "packed-refs"} {
		m := mirrorOf(t)
		os.Remove(filepath.Join(m, name))
		if err := exec.Command("mkfifo", filepath.Join(m, name)).Run(); err != nil {
			t.Skip("no pipes here: ", err)
		}
		ctx, stop := context.WithTimeout(context.Background(), 20*time.Second)
		if err := CheckApart(ctx, m); err == nil || ctx.Err() != nil {
			t.Errorf("%s: %v", name, err)
		}
		stop()
	}
}

// What stops the check from being made says nothing about the mirror.
func TestAFailureToCheckIsNotDamage(t *testing.T) {
	check := func(t *testing.T, m string) {
		t.Helper()
		if err := CheckApart(context.Background(), m); err == nil || isFault(err) {
			t.Errorf("%v", err)
		}
	}
	t.Run("nowhere for temporary files", func(t *testing.T) {
		m := mirrorOf(t)
		t.Setenv("TMPDIR", filepath.Join(m, "nowhere"))
		check(t, m)
	})
	t.Run("a git too old for the format", func(t *testing.T) {
		m, fake := mirrorOf(t), t.TempDir()
		os.WriteFile(filepath.Join(fake, "git"), []byte("#!/bin/sh\necho 'fatal: unknown repository extension found:' >&2\nexit 128\n"), 0o755)
		t.Setenv("PATH", fake+string(os.PathListSeparator)+os.Getenv("PATH"))
		check(t, m)
		if err := Check(context.Background(), m); err == nil || isFault(err) {
			t.Errorf("Check: %v", err)
		}
	})
	t.Run("a file that may not be read", func(t *testing.T) {
		if os.Getuid() == 0 {
			t.Skip("root may read anything")
		}
		m := mirrorOf(t)
		os.Chmod(filepath.Join(m, "HEAD"), 0)
		check(t, m)

		m = mirrorOf(t)
		gitIn(t, m, "repack", "-adq")
		packs, _ := filepath.Glob(filepath.Join(m, "objects", "pack", "*"))
		for _, p := range packs {
			os.Chmod(p, 0)
		}
		check(t, m)
		if err := Check(context.Background(), m); err == nil || isFault(err) {
			t.Errorf("Check: %v", err)
		}
	})
	t.Run("no drive", func(t *testing.T) { check(t, filepath.Join(t.TempDir(), "gone")) })
}
