package app

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/gostega/code-pantry/internal/ledger"
	"github.com/gostega/code-pantry/internal/model"
)

// Pending is one unreviewed discovery waiting for a human verdict.
type Pending struct {
	CID       string
	Name      string
	Path      string
	SizeBytes int64
	SHA256    string
	TargetID  string

	// FirstSeen and LastSeen bound the question "how long has this been
	// sitting here unruled-on" — which is half of deciding whether it matters.
	FirstSeen time.Time
	LastSeen  time.Time
}

// Pending returns unreviewed discoveries, largest first.
//
// Largest first because the question this loop exists to answer is "what is
// eating the disk, and can I lose it" — and a review that starts with the
// 3 KB files is one nobody finishes.
//
// Snoozed items are omitted while their snooze holds. That is the whole point
// of a snooze: it is "not now", and an item that keeps reappearing is one the
// operator learns to skip past without reading.
func (p *Pantry) Pending() ([]Pending, error) {
	rows, _, err := p.Rows()
	if err != nil {
		return nil, err
	}
	reviews, err := p.Store.Reviews()
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()

	var out []Pending
	for _, r := range rows {
		if r.Classification != model.Unreviewed {
			continue
		}
		if rev, ok := reviews[r.CID]; ok && rev.Snoozed(now) {
			continue
		}
		pd := Pending{CID: r.CID, Name: r.Name, SizeBytes: r.Size(),
			FirstSeen: r.FirstSeen, LastSeen: r.LastSeen}
		if len(r.Copies) > 0 {
			pd.Path = r.Copies[0].Path
			pd.SHA256 = r.Copies[0].SHA256
			pd.TargetID = r.Copies[0].TargetID
		}
		out = append(out, pd)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SizeBytes > out[j].SizeBytes })
	return out, nil
}

// SnoozeFor suppresses an item for a period.
func (p *Pantry) SnoozeFor(cid string, d time.Duration) error {
	return p.Store.Snooze(cid, time.Now().UTC().Add(d), "snoozed from review")
}

// Ignore records a deliberate decision not to care about something.
//
// A reason is REQUIRED, and the caller may not pass an empty one. ADR-0003
// asks for this on ignore rules in the curated file for the same reason it
// matters here: an ignore with no reason becomes indistinguishable from an
// oversight the moment you have forgotten writing it, and six months later
// nobody can tell whether the 40 GB directory was considered or missed.
func (p *Pantry) Ignore(cid, reason string) error {
	if strings.TrimSpace(reason) == "" {
		return fmt.Errorf("an ignore needs a reason — without one it is indistinguishable " +
			"from an oversight the moment you have forgotten writing it")
	}
	return p.Store.SetClassification(cid, model.Ignored, strings.TrimSpace(reason))
}

// AdoptFragment renders the YAML a human pastes into inventory.yaml to adopt a
// discovery.
//
// IT RETURNS TEXT. It does not write, and there is no marshaller for the
// curated inventory anywhere in this program — ADR-0003 and AGENTS.md principle
// 1. The file is a decision record with prose reasons in it, and a tool that
// rewrites it will eventually lose the comment explaining why something
// mattered. Adopting is a thing the human does; this only saves the typing.
func (p *Pantry) AdoptFragment(pd Pending) string {
	name := suggestItemName(pd.Path, pd.Name)
	class := model.ClassAssets
	if strings.HasPrefix(pd.Path, "critical-assets") {
		class = model.ClassCritical
	} else if strings.HasPrefix(pd.Path, "source") {
		class = model.ClassSource
	}

	var b strings.Builder
	fmt.Fprintf(&b, "  # found at %s", pd.Path)
	if pd.SizeBytes > 0 {
		fmt.Fprintf(&b, "  (%s)", model.Bytes(pd.SizeBytes))
	}
	b.WriteString("\n")
	fmt.Fprintf(&b, "  - cid: %s\n", pd.CID)
	fmt.Fprintf(&b, "    name: %s\n", name)
	fmt.Fprintf(&b, "    kind: file            # source | iso | model | release | archive | …\n")
	fmt.Fprintf(&b, "    driver: raw\n")
	fmt.Fprintf(&b, "    storage_class: %s\n", class)
	fmt.Fprintf(&b, "    recoverability: unknown   # ← DECIDE THIS. It is the whole point of the entry.\n")
	if pd.SHA256 != "" {
		fmt.Fprintf(&b, "    checksum: sha256:%s\n", pd.SHA256)
	}
	fmt.Fprintf(&b, "    notes: \"\"            # why does this matter? Future you is the reader.\n")
	return b.String()
}

// suggestItemName proposes an inventory name from the path, because typing one
// out is the friction that stops a review getting finished.
func suggestItemName(path, fallback string) string {
	// An item is a DIRECTORY of files under their upstream names, so the useful
	// name is the directory under the storage class — not the file inside it.
	// "assets/unknown-dump-2024/blob" should suggest "unknown-dump-2024", and
	// suggesting "blob" is how an inventory fills up with entries called blob.
	base := strings.TrimPrefix(path, "critical-assets/")
	base = strings.TrimPrefix(base, "assets/")
	base = strings.TrimPrefix(base, "source/")
	if i := strings.Index(base, "/"); i > 0 {
		base = base[:i]
	}
	base = strings.TrimSuffix(base, ".git")
	if base == "" {
		base = fallback
	}
	out := make([]rune, 0, len(base))
	for _, r := range strings.ToLower(base) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '.':
			out = append(out, r)
		default:
			out = append(out, '-')
		}
	}
	name := strings.Trim(string(out), "-")
	if name == "" {
		return "unnamed-item"
	}
	return name
}

// ReviewCounts is the headline the review surface leads with.
type ReviewCounts struct {
	Pending      int
	PendingBytes int64
	Snoozed      int
	Ignored      int
}

func (p *Pantry) ReviewCounts() (ReviewCounts, error) {
	var c ReviewCounts
	rows, _, err := p.Rows()
	if err != nil {
		return c, err
	}
	reviews, err := p.Store.Reviews()
	if err != nil {
		return c, err
	}
	now := time.Now().UTC()
	for _, r := range rows {
		switch r.Classification {
		case model.Ignored:
			c.Ignored++
		case model.Unreviewed:
			if rev, ok := reviews[r.CID]; ok && rev.Snoozed(now) {
				c.Snoozed++
				continue
			}
			c.Pending++
			c.PendingBytes += r.Size()
		}
	}
	return c, nil
}

var _ = ledger.Review{}
