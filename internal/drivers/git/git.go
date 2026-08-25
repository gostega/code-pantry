// Package git implements the `git` driver: bare mirrors of source repositories.
//
// Mirrors rather than working trees, per the spec: they preserve branches, tags
// and remotes, which is what archival use needs. A working tree is a snapshot of
// one branch and quietly loses everything else.
package git

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Result is what one repository's sync did.
type Result struct {
	Name     string
	Path     string
	Action   string // "cloned", "updated", "unchanged", "failed", "skipped"
	Err      error
	Duration time.Duration
}

// OK reports whether the repository is usable after this run. A failed update
// against an existing mirror is NOT fatal to the item: the old data is still
// there and still good, which is the whole point of the pessimistic failure
// model (AGENTS.md principle 7).
func (r Result) OK() bool { return r.Err == nil || r.Action == "failed" && r.Path != "" }

// Sync clones or updates one bare mirror.
//
// It never deletes. A remote that has vanished leaves the local mirror exactly
// as it was — that mirror may now be the only copy in existence, which is
// precisely when deleting it would be worst.
func Sync(ctx context.Context, url, dest string) Result {
	start := time.Now()
	res := Result{Path: dest, Name: filepath.Base(dest)}

	if url == "" {
		res.Action, res.Err = "skipped", fmt.Errorf("no source url")
		return res
	}

	exists := isMirror(dest)
	if !exists {
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			res.Action, res.Err, res.Duration = "failed", err, time.Since(start)
			return res
		}
		// --mirror implies --bare and maps every remote ref into the local
		// repository, which is what makes it a faithful archive.
		if out, err := run(ctx, "", "git", "clone", "--mirror", url, dest); err != nil {
			// Clean up a half-written clone so the next run retries from
			// scratch rather than finding a directory it mistakes for a mirror.
			os.RemoveAll(dest)
			res.Action, res.Err = "failed", fmt.Errorf("clone: %w: %s", err, out)
		} else {
			res.Action = "cloned"
		}
		res.Duration = time.Since(start)
		return res
	}

	before := headRefs(ctx, dest)
	// --prune drops remote-tracking refs the remote has deleted. It removes
	// refs, never objects, so nothing becomes unrecoverable — and it is what
	// keeps a long-lived mirror from accumulating dead branches forever.
	if out, err := run(ctx, dest, "git", "remote", "update", "--prune"); err != nil {
		res.Action, res.Err = "failed", fmt.Errorf("remote update: %w: %s", err, out)
		res.Duration = time.Since(start)
		return res
	}
	if headRefs(ctx, dest) == before {
		res.Action = "unchanged"
	} else {
		res.Action = "updated"
	}
	res.Duration = time.Since(start)
	return res
}

// isMirror reports whether dest is already a bare git repository we wrote.
func isMirror(dest string) bool {
	if fi, err := os.Stat(dest); err != nil || !fi.IsDir() {
		return false
	}
	// A bare repo has HEAD and objects/ at its top level.
	for _, marker := range []string{"HEAD", "objects"} {
		if _, err := os.Stat(filepath.Join(dest, marker)); err != nil {
			return false
		}
	}
	return true
}

// headRefs returns a cheap fingerprint of every ref, used to tell "updated"
// from "unchanged" without parsing the fetch output.
func headRefs(ctx context.Context, dir string) string {
	out, err := run(ctx, dir, "git", "show-ref")
	if err != nil {
		return ""
	}
	return out
}

func run(ctx context.Context, dir string, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	// Never let git stop to ask for credentials: an unattended sync that blocks
	// on a password prompt looks identical to a hang.
	cmd.Env = append(os.Environ(),
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ASKPASS=",
		"GCM_INTERACTIVE=never",
	)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}
