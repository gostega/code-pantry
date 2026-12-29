package app

import (
	"fmt"
	"os"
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
	host, err := os.Hostname()
	if err != nil || host == "" {
		host = "unknown"
	}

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
		case v.Marker.Role == target.RolePantry:
			// ADR-0011 allows exactly one authoritative medium, and it is the
			// one we are running from. A second is a configuration mistake
			// that would otherwise be discovered by two ledgers disagreeing.
			res.Err = fmt.Errorf("medium %q claims role: pantry, but the pantry is %s — "+
				"only one medium may be authoritative (docs/adr/0011)", v.ID, p.Settings.Base)
		case !v.Marker.Writable():
			res.Skipped = fmt.Sprintf("mode %s", v.Marker.Mode)
		default:
			res.Wrote, res.Err = p.replicateTo(*v.Marker, rows, host)
		}
		out = append(out, res)
	}
	return out, nil
}

func (p *Pantry) replicateTo(m target.Marker, rows []ledger.Row, host string) ([]string, error) {
	dir := filepath.Join(m.Root, ManifestsDirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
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

	meta := ledger.SnapshotMeta{
		SourceMachine: host,
		TargetID:      m.ID,
		Generation:    p.Store.Generation(),
		Scope:         string(m.ManifestScope),
		PantryPath:    p.Settings.Base,
	}

	var wrote []string
	snap := filepath.Join(dir, "ledger.yaml")
	if err := ledger.WriteSnapshot(snap, scoped, meta); err != nil {
		return wrote, err
	}
	wrote = append(wrote, snap)

	index := filepath.Join(dir, "index.html")
	f, err := os.Create(index)
	if err != nil {
		return wrote, err
	}
	err = render.HTML(f, scoped, ledger.Summarise(scoped), p.Store.Generation())
	cerr := f.Close()
	if err != nil {
		return wrote, err
	}
	if cerr != nil {
		return wrote, cerr
	}
	wrote = append(wrote, index)

	// The README is written once and then left alone. It is prose for a human,
	// and rewriting it every run would churn the medium for nothing.
	readme := filepath.Join(dir, "README.txt")
	if _, err := os.Stat(readme); os.IsNotExist(err) {
		if err := os.WriteFile(readme, []byte(ledger.ReplicaReadme), 0o644); err != nil {
			return wrote, err
		}
		wrote = append(wrote, readme)
	}

	// The guarantee, enforced rather than merely intended: no database ever
	// reaches a replica. If one is here, something put it here, and saying so
	// is better than letting it sit looking authoritative.
	if _, err := os.Stat(filepath.Join(dir, "ledger.db")); err == nil {
		return wrote, fmt.Errorf(
			"%s holds a ledger.db — a replica must never carry the database (docs/adr/0011). "+
				"Remove it by hand; code-pantry will not, because it did not put it there",
			dir)
	}
	return wrote, nil
}
