package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/gostega/code-pantry/internal/digest"
)

// Installed reports whether there is a git to check mirrors with.
func Installed() bool {
	_, err := exec.LookPath("git")
	return err == nil
}

// CheckApart is Check for a mirror on a drive, whose config must not be used: a
// repository's config can name programs for git to run, and a drive has been in
// other people's machines.
//
// git is given a repository of our own instead, in a temporary folder, with the
// drive's refs copied into it and the drive's objects read where they are.
// Nothing is written to the drive, and it does not matter who owns the files.
func CheckApart(ctx context.Context, dir string) error {
	if !Installed() {
		return ErrNoGit
	}
	tmp, err := os.MkdirTemp("", "code-pantry-check-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	config, err := plainConfig(ctx, filepath.Join(dir, "config"))
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(tmp, "config"), config, 0o644); err != nil {
		return err
	}
	for _, d := range []string{"refs", "objects"} { // git sees no repository without them
		if err := os.Mkdir(filepath.Join(tmp, d), 0o755); err != nil {
			return err
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	if fi, err := root.Stat("objects"); err != nil || !fi.IsDir() {
		return errors.New("it has no objects folder")
	}
	for _, name := range []string{"HEAD", "packed-refs", "shallow", "refs", "reftable"} {
		if err := copyInto(root, name, tmp); err != nil {
			return err
		}
	}
	objects, err := filepath.Abs(filepath.Join(dir, "objects"))
	if err != nil {
		return err
	}
	return fsck(ctx, tmp, "GIT_OBJECT_DIRECTORY="+objects)
}

// plainConfig is a config that says how a repository is stored, and nothing else
// of what its own config says. Reading one value from a named file runs nothing.
func plainConfig(ctx context.Context, from string) ([]byte, error) {
	var ext bytes.Buffer
	for _, key := range []struct{ name, known string }{
		{"objectformat", "sha1 sha256"}, {"refstorage", "files reftable"},
	} {
		v, err := run(ctx, os.TempDir(), "git", "config", "--file", from, "--get", "extensions."+key.name)
		if err != nil || v == "" {
			continue // not set, which is the ordinary case
		}
		if !strings.Contains(" "+key.known+" ", " "+v+" ") {
			return nil, fmt.Errorf("its config has %s %q, which is not one git has", key.name, v)
		}
		fmt.Fprintf(&ext, "\t%s = %s\n", key.name, v)
	}
	if ext.Len() == 0 {
		return []byte("[core]\n\trepositoryformatversion = 0\n\tbare = true\n"), nil
	}
	return []byte("[core]\n\trepositoryformatversion = 1\n\tbare = true\n[extensions]\n" + ext.String()), nil
}

// copyInto copies a file or a folder of small files out of root. Links are left
// out: a mirror has none, and one on a drive could lead anywhere.
func copyInto(root *os.Root, name, dest string) error {
	return fs.WalkDir(root.FS(), name, func(p string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) && p == name {
			return nil
		}
		if err != nil {
			return err
		}
		to := filepath.Join(dest, filepath.FromSlash(p))
		switch {
		case d.IsDir():
			return os.MkdirAll(to, 0o755)
		case !d.Type().IsRegular(), digest.IsPartial(p):
			return nil
		}
		in, err := root.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.Create(to)
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			out.Close()
			return err
		}
		return out.Close()
	})
}
