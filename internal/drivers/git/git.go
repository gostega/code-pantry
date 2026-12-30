// Package git implements the `git` driver: bare mirrors of source repositories.
//
// Mirrors rather than working trees, per the spec: they preserve branches, tags
// and remotes, which is what archival use needs. A working tree is a snapshot of
// one branch and quietly loses everything else.
package git

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/gostega/code-pantry/internal/drivers"
)

// Result is what one repository's sync did. An alias rather than its own type:
// `sync` reports git and raw items in one list, and two near-identical structs
// would mean converting between them on every line printed.
type Result = drivers.Result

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
			res.Action, res.Version = "cloned", Version(ctx, dest)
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
	res.Version = Version(ctx, dest)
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

// ErrNoGit is a machine with no git on it, where a mirror cannot be checked.
var ErrNoGit = errors.New("git is not installed")

// Check reads a whole mirror and reports whether it is sound: every pack and
// object says what its name says, and everything the refs lead to is there. It
// is for the pantry's own mirrors. CheckApart is the one for a drive, whose config
// could name a program for git to start.
//
// Complaints about how an old commit was written are not damage. Plenty of real
// projects have them, and git counts them as errors all the same.
func Check(ctx context.Context, dir string) error {
	if !Installed() {
		return ErrNoGit
	}
	if _, err := os.Stat(filepath.Join(dir, "objects", "info", "alternates")); err == nil {
		return errBorrows
	}
	if err := fsck(ctx, dir); err != nil {
		return mayRead(filepath.Join(dir, "objects"), err)
	}
	return named(ctx, dir)
}

// Fault is a verdict: the mirror was looked at, and it is damaged. Any other
// error from a check means that it could not be made, and says nothing about the
// mirror.
type Fault struct{ Why string }

func (f Fault) Error() string { return f.Why }

// errBorrows is a mirror whose objects are partly in another folder. git is happy
// with it for as long as that folder is there.
var errBorrows = Fault{"it borrows objects from another folder (objects/info/alternates), so it is not whole by itself"}

// notAboutTheMirror is what git says when it is git, or this machine, that is not
// up to the job.
var notAboutTheMirror = []string{
	"unknown repository extension", "Expected git repo version", "dubious ownership",
	"ermission denied", "ut of memory", "annot allocate memory", "oo many open files",
}

// mayRead turns a bad answer into none when there are objects that this user is
// not allowed to read. git reports those as missing or broken.
func mayRead(objects string, answer error) error {
	err := filepath.WalkDir(objects, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			var f *os.File
			if f, err = os.Open(p); err == nil {
				f.Close()
			}
		}
		if errors.Is(err, fs.ErrPermission) {
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	return answer
}

func verdict(says string) error {
	for _, s := range notAboutTheMirror {
		if strings.Contains(says, s) {
			return errors.New("git could not check it: " + says)
		}
	}
	return Fault{"git fsck says: " + says}
}

// named checks that something leads to the commits. fsck follows what the refs
// lead to, so a mirror that has lost them all has nothing wrong with it, and a
// clone of it is empty. A repository that never had a commit has no objects
// either, and is sound.
func named(ctx context.Context, dir string, env ...string) error {
	for _, args := range [][]string{
		{"for-each-ref", "--count=1"},
		{"rev-parse", "--quiet", "--verify", "HEAD^{commit}"}, // no branch, and a commit checked out
	} {
		out, err := runWith(ctx, dir, env, "git", append([]string{"--git-dir=."}, args...)...)
		if ctx.Err() != nil {
			return ErrUnfinished
		}
		if err == nil && out != "" {
			return nil
		}
	}
	out, err := runWith(ctx, dir, env, "git", "--git-dir=.", "count-objects", "-v")
	if err != nil {
		return fmt.Errorf("git could not count its objects: %s", out)
	}
	for _, line := range strings.Split(out, "\n") {
		if k, n, _ := strings.Cut(line, ": "); (k == "count" || k == "in-pack") && n != "0" {
			return Fault{"its list of branches and tags is gone, so nothing leads to its commits"}
		}
	}
	return nil
}

// ErrUnfinished is a check that was stopped before it had an answer.
var ErrUnfinished = errors.New("git was stopped before it had finished")

func fsck(ctx context.Context, dir string, env ...string) error {
	out, err := runWith(ctx, dir, env, "git", "--git-dir=.", "fsck", "--full", "--no-dangling", "--no-progress")
	var exit *exec.ExitError
	if err == nil || !errors.As(err, &exit) {
		return err
	}
	if !exit.Exited() {
		return ErrUnfinished // by Ctrl-C, or for want of memory. Not a verdict
	}
	style := false
	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(line, "error in "):
			style = true
		case strings.HasPrefix(line, "warning in "), strings.HasPrefix(line, "notice: "), line == "":
		default:
			return verdict(line)
		}
	}
	if style && exit.ExitCode() == 1 {
		return nil
	}
	return Fault{fmt.Sprintf("git fsck ended with %v, and did not say why", err)}
}

// Version names what a mirror holds, for somebody choosing between two copies:
// `git describe` of its default branch, and that commit's date. Empty when there
// is nothing to describe, as in a repository with no commits.
//
// Only for the pantry's own mirrors. A repository's config can name programs for
// git to run, so this is never pointed at one on removable media.
func Version(ctx context.Context, dir string) string {
	name, err := run(ctx, dir, "git", "describe", "--tags", "--always", "HEAD")
	if err != nil || name == "" {
		return ""
	}
	if day, err := run(ctx, dir, "git", "log", "-1", "--format=%cs", "HEAD"); err == nil && day != "" {
		name += " (" + day + ")"
	}
	return name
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
	return runWith(ctx, dir, nil, name, args...)
}

func runWith(ctx context.Context, dir string, env []string, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	// Never let git stop to ask for credentials: an unattended sync that blocks
	// on a password prompt looks identical to a hang.
	cmd.Env = append(os.Environ(),
		"LC_ALL=C", // Check reads what git says
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ASKPASS=",
		"GCM_INTERACTIVE=never",
	)
	cmd.Env = append(cmd.Env, env...)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}
