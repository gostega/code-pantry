package app

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"

	"github.com/gostega/code-pantry/internal/ledger"
	"github.com/gostega/code-pantry/internal/render"
	"github.com/gostega/code-pantry/internal/target"
)

// ManifestsDirName is the directory a replica's snapshot lives in. It is
// reserved from mirror pruning at every policy — see place.go's reservedDirs
// and ADR-0011.
const ManifestsDirName = "manifests"

// ReplicaResult is what replication did to one medium.
type ReplicaResult struct {
	TargetID string
	Wrote    []string
	Skipped  string
	Err      error
}

// Replicate writes a read-only ledger snapshot onto every attached replica.
//
// ADR-0011, and the reason it exists: a medium that arrives carrying bytes and
// nothing else is mute. Someone holding it cannot tell what it is, what the
// pantry holds, or what is missing. Three small files fix that, and they cost a
// few megabytes against media measured in tens of gigabytes.
//
// No ledger.db is written. Not a read-only copy, not a renamed one — none. A
// database on a stick is an invitation to run against it, and then there are two
// disagreeing truths and a merge problem, which is exactly what ADR-0007 avoided
// at the ITApp seam.
func (p *Pantry) Replicate() ([]ReplicaResult, error) { return p.replicate("") }

// replicate is Replicate, limited to one medium when only names it.
func (p *Pantry) replicate(only string) ([]ReplicaResult, error) {
	views, err := p.Targets()
	if err != nil {
		return nil, err
	}
	rows, err := p.Store.Rows()
	if err != nil {
		return nil, err
	}
	host := hostname()

	var out []ReplicaResult
	for _, v := range views {
		if only != "" && v.ID != only {
			continue
		}
		if v.ID == p.LocalTargetID {
			continue // the pantry keeps the real ledger, not a snapshot of it
		}
		res := ReplicaResult{TargetID: v.ID}
		switch {
		case v.Marker == nil:
			// Nothing is written to a medium that is not here. Obviously — but
			// worth stating, because it is the same rule that stops an offline
			// medium producing a deficit.
			res.Skipped = "not attached"
		case !v.Marker.Writable():
			res.Skipped = fmt.Sprintf("mode %s", v.Marker.Mode)
		default:
			res.Wrote, res.Err = p.replicateTo(*v.Marker, rows, host)
		}
		out = append(out, res)
	}
	return out, nil
}

func (p *Pantry) replicateTo(was target.Marker, rows []ledger.Row, host string) ([]string, error) {
	// Through an os.Root, like every other write to a medium: a manifests/ that
	// is a link must not lead these files onto somebody's system disk.
	// Everything below goes by the marker as it is now.
	root, m, err := openMedium(was)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if m.Role == target.RolePantry {
		// ADR-0011 allows exactly one authoritative medium, and it is the
		// one we are running from. A second is a configuration mistake
		// that would otherwise be discovered by two ledgers disagreeing.
		return nil, fmt.Errorf("medium %q claims role: pantry, but the pantry is %s — "+
			"only one medium may be authoritative (docs/adr/0011)", m.ID, p.Settings.Base)
	}
	if err := root.MkdirAll(ManifestsDirName, 0o755); err != nil {
		return nil, err
	}

	// manifest_scope decides how much of the pantry the snapshot describes.
	// The default is global (ADR-0011) because the value of carrying a ledger
	// is knowing what you do NOT have with you — what you do have is visible
	// by looking.
	scoped := rows
	if m.ManifestScope == target.ScopeLocal {
		scoped = scoped[:0:0]
		for _, r := range rows {
			for _, c := range r.Copies {
				if c.TargetID == m.ID {
					scoped = append(scoped, r)
					break
				}
			}
		}
	}

	here, err := p.here(m.ID, scoped, host)
	if err != nil {
		return nil, err
	}
	if host == "" {
		host = "unknown"
	}
	meta := ledger.SnapshotMeta{
		Label: m.Label, Filled: here.Filled, Files: map[string][]string{},
		SourceMachine: host,
		TargetID:      m.ID,
		Generation:    p.Store.Generation(),
		Scope:         string(m.ManifestScope),
		PantryPath:    p.Settings.Base,
	}

	for cid, h := range here.Files {
		for _, f := range h.Files {
			meta.Files[cid] = append(meta.Files[cid], f.Name)
		}
		if h.More > 0 {
			meta.Files[cid] = append(meta.Files[cid], fmt.Sprintf("… and %d more", h.More))
		}
	}

	var wrote []string
	write := func(name string, body func(io.Writer) error) error {
		at := path.Join(ManifestsDirName, name)
		if err := writeRooted(root, at, body); err != nil {
			return err
		}
		wrote = append(wrote, filepath.Join(m.Root, at))
		return nil
	}
	if err := write("ledger.yaml", func(w io.Writer) error {
		return ledger.WriteSnapshot(w, scoped, meta)
	}); err != nil {
		return wrote, err
	}
	if err := write("index.html", func(w io.Writer) error {
		return render.HTML(w, scoped, ledger.Summarise(scoped), p.Store.Generation(), here)
	}); err != nil {
		return wrote, err
	}

	// The README is written once and then left alone. It is prose for a human,
	// and rewriting it every run would churn the medium for nothing.
	if _, err := root.Lstat(path.Join(ManifestsDirName, "README.txt")); errors.Is(err, fs.ErrNotExist) {
		if err := write("README.txt", func(w io.Writer) error {
			_, err := io.WriteString(w, ledger.ReplicaReadme)
			return err
		}); err != nil {
			return wrote, err
		}
	}

	// A drive is most likely to be pulled out now.
	if err := syncMedium(root); err != nil {
		return wrote, err
	}

	// The guarantee, enforced rather than merely intended: no database ever
	// reaches a replica. If one is here, something put it here, and saying so
	// is better than letting it sit looking authoritative.
	// And one line at the top of the drive, where somebody handed it looks first.
	// A README.txt that is already there is somebody's own, and stays.
	if _, err := root.Lstat(SignpostName); errors.Is(err, fs.ErrNotExist) {
		if err := writeRooted(root, SignpostName, func(w io.Writer) error {
			_, err := io.WriteString(w, Signpost)
			return err
		}); err != nil {
			return wrote, err
		}
		wrote = append(wrote, filepath.Join(m.Root, SignpostName))
	}
	if _, err := root.Lstat(path.Join(ManifestsDirName, "ledger.db")); err == nil {
		return wrote, fmt.Errorf(
			"%s holds a ledger.db — a replica must never carry the database (docs/adr/0011). "+
				"Remove it by hand; code-pantry will not, because it did not put it there",
			filepath.Join(m.Root, ManifestsDirName))
	}
	return wrote, nil
}

// SignpostName and Signpost are the note at the top of a drive.
const (
	SignpostName = "README.txt"
	Signpost     = `To see what is on this drive, which versions, and where to find each one,
open this file in a web browser:

    manifests/index.html

manifests/ledger.yaml says the same as plain text.
`
)

// writeRooted writes one file on a medium by way of a new one beside it, so that
// a drive pulled out mid-write keeps the old file, and a link at either name is
// replaced rather than followed.
func writeRooted(root *os.Root, at string, body func(io.Writer) error) error {
	tmp := at + ".tmp"
	if err := root.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if err = body(f); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = root.Rename(tmp, at)
	}
	if err != nil {
		root.Remove(tmp)
	}
	return err
}
