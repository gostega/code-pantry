package app

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/gostega/code-pantry/internal/ledger"
	"github.com/gostega/code-pantry/internal/model"
	"github.com/gostega/code-pantry/internal/target"
)

// Want is one item that should be on one medium, and why.
type Want struct {
	CID       string
	Item      string
	TargetID  string
	RelPath   string
	SizeBytes int64

	// Reason is what put it there: a pin, a label, or a rule. Shown in every
	// plan, because "why is this 4 GB file going on my go-bag drive" is the
	// question a placement plan exists to answer.
	Reason string

	// Held is whether the medium already has it.
	Held bool
	// Online is whether the medium is attached right now.
	Online bool

	// rank orders the copying: what could never be made again first, then what
	// a machine needs to start. A medium that fills up, or is pulled out early,
	// should already hold the things that matter most.
	rank int
}

// Extra is something on a medium that its policy does not call for.
//
// What happens to it is the mirror policy's business: soft flags it, hard
// removes it, and every other fill leaves it alone. Plan lists only what the
// ledger has recorded there. Place and Rehearse look at the medium itself: see
// lookAtMirror.
type Extra struct {
	CID       string
	Item      string
	TargetID  string
	RelPath   string
	SizeBytes int64
	// WouldRemove is true only where the medium's own marker arms it.
	WouldRemove bool
	// Files is how many files it comes to, when the medium was looked at.
	Files int
	// Inside is the path of the wanted item this is a leftover in, if it is one.
	Inside string
	// OnlyCopy is set when the ledger knows of no other copy anywhere.
	OnlyCopy bool
}

// Grouped folds the leftovers of one item into one line when there are many. A
// git mirror that has been repacked leaves hundreds, and they would bury the one
// file somebody would have wanted to know about.
func Grouped(extras []Extra) []Extra {
	const few = 5
	key := func(e Extra) string { return e.TargetID + "\x00" + e.Inside }
	n := map[string]int{}
	for _, e := range extras {
		n[key(e)]++
	}
	var out []Extra
	at := map[string]int{}
	for _, e := range extras {
		if e.Inside == "" || n[key(e)] <= few {
			out = append(out, e)
			continue
		}
		i, ok := at[key(e)]
		if !ok {
			i = len(out)
			at[key(e)] = i
			g := e
			g.RelPath, g.Files, g.SizeBytes = "old files in "+e.Inside, 0, 0
			out = append(out, g)
		}
		out[i].Files += e.Files
		out[i].SizeBytes += e.SizeBytes
	}
	return out
}

// Shortfall is an item that cannot reach the redundancy it asks for. It is a
// configuration problem, not a transfer to schedule, and saying so is the point.
type Shortfall struct {
	Item string
	Want int
	Have int
	// Constraint names WHAT was not met — "" for a plain count, or the spread
	// field that binds. "wants 3, would have 2" and "wants 3 distinct
	// medium_kind, would have 2" are different problems with different fixes,
	// and a number alone cannot tell you which one you have.
	Constraint string
	Reason     string
}

// Describe renders the shortfall the way it should be read aloud.
func (s Shortfall) Describe() string {
	if s.Constraint == "" {
		return fmt.Sprintf("wants %d copies, would have %d", s.Want, s.Have)
	}
	return fmt.Sprintf("wants %d distinct %s, would have %d", s.Want, s.Constraint, s.Have)
}

// Plan is what placement would do.
type Plan struct {
	Wants      []Want
	Extras     []Extra
	Shortfalls []Shortfall
	// Problems are pins naming media nobody has configured, and similar. Loud,
	// because a pin that silently does nothing is a copy you believe you have.
	Problems []string
	// Notes are attached media whose policy takes nothing, so that "nothing
	// to copy" is not read as "this drive is complete".
	Notes []string
	// Unseen is attached media that could not be looked at first, by id. Nothing
	// is written to them, because the plan for them may be wrong.
	Unseen map[string]error
}

// Deficits returns the wants that are not yet satisfied on media that are
// ONLINE. An unattached medium never produces a deficit — AGENTS.md principle
// 3, and the reason status can be read without plugging anything in.
func (pl Plan) Deficits() []Want {
	var out []Want
	for _, w := range pl.Wants {
		if w.Online && !w.Held {
			out = append(out, w)
		}
	}
	return out
}

// On returns the part of the plan about one medium.
//
// Shortfalls are left out: they are about how an item is spread over every
// medium, and no single one of them is where to fix it.
func (pl Plan) On(id string) Plan {
	out := Plan{Problems: pl.Problems}
	for _, w := range pl.Wants {
		if w.TargetID == id {
			out.Wants = append(out.Wants, w)
		}
	}
	for _, e := range pl.Extras {
		if e.TargetID == id {
			out.Extras = append(out.Extras, e)
		}
	}
	for _, n := range pl.Notes {
		if strings.HasPrefix(n, id+" ") {
			out.Notes = append(out.Notes, n)
		}
	}
	return out
}

// inCopyOrder is the order items are written to a medium in.
func inCopyOrder(wants []Want) []Want {
	out := append([]Want(nil), wants...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].rank > out[j].rank })
	return out
}

// reservedDirs are never candidates for removal on any medium, at any
// mirror_policy. manifests/ carries the snapshot replication writes (ADR-0011);
// without this exemption a hard mirror deletes the manifests it has just
// written, on every run, forever.
var reservedDirs = []string{"manifests"}

func reserved(rel string) bool {
	top := rel
	if i := strings.IndexAny(rel, "/"+string(filepath.Separator)); i >= 0 {
		top = rel[:i]
	}
	for _, d := range reservedDirs {
		if top == d {
			return true
		}
	}
	return false
}

// Plan works out what belongs where.
//
// The four mechanisms compose, exactly as spec.md §5 says (Q10):
//
//   - a target's accepts.labels matches an item's labels — hand-applied,
//     "this specific document is critical";
//   - a target's accepts.where matches the item — "everything
//     not_recoverable_offline under 5G", without labelling four hundred things;
//   - an item's pin names a target — "and specifically here", and it applies
//     whether or not that target's policy would have taken it;
//   - an item's copies: N asks for N distinct media.
//
// copies is a MINIMUM THAT IS CHECKED, not a chooser. An item goes to every
// medium whose policy accepts it, plus every medium it is pinned to; if that
// comes to fewer than N, the plan reports a shortfall rather than inventing a
// medium to use. Choosing media on the item's behalf would mean the same item
// landing somewhere different each run as drives came and went, which is not
// something anyone could reason about when it mattered.
func (p *Pantry) Plan() (Plan, error) {
	var pl Plan

	views, err := p.Targets()
	if err != nil {
		return pl, err
	}
	rows, err := p.Store.Rows()
	if err != nil {
		return pl, err
	}

	for _, v := range views {
		if v.ID == p.LocalTargetID || v.Marker == nil {
			continue
		}
		if len(v.Marker.Accepts.Labels) == 0 && v.Marker.Accepts.Where == "" {
			pl.Notes = append(pl.Notes, fmt.Sprintf(
				"%s takes nothing by policy: it has no -accepts and no -where, so only items "+
					"that pin it are planned for it. Set one with: code-pantry target set %s -where '…'",
				v.ID, v.Marker.Root))
		}
	}

	byCID := map[string]ledger.Row{}
	for _, r := range rows {
		byCID[r.CID] = r
	}

	// Curated intent, joined to ledger fact. Intent says what should be kept;
	// only the ledger knows how big it turned out to be, which is what a
	// `size` rule needs.
	items := p.Inventory.Items()
	known := map[string]bool{}
	for _, v := range views {
		known[v.ID] = true
	}

	for _, it := range items {
		cid, ok := p.Store.FindByName(it.Name)
		if !ok {
			continue
		}
		row := byCID[cid]
		sized := model.Sized{Item: it, SizeBytes: row.Size()}

		held := map[string]ledger.Presence{}
		for _, c := range row.Copies {
			held[c.TargetID] = c
		}

		wantOn := map[string]string{} // target id -> reason

		for _, id := range it.Pin {
			if !known[id] {
				pl.Problems = append(pl.Problems, fmt.Sprintf(
					"%s is pinned to %q, which is not a configured medium", it.Name, id))
				continue
			}
			wantOn[id] = "pinned"
		}

		for _, v := range views {
			if v.ID == p.LocalTargetID {
				// The pantry holds everything by definition; placement is
				// about the media around it.
				continue
			}
			if v.Marker == nil {
				// Policy lives on the medium. With the medium in a drawer we
				// cannot know what it accepts, so an unattached target keeps
				// whatever the ledger already records and gains nothing new.
				// This is why an offline medium never produces a deficit.
				continue
			}
			if _, pinned := wantOn[v.ID]; pinned {
				continue
			}
			if reason, ok := acceptReason(*v.Marker, sized, it.Labels); ok {
				wantOn[v.ID] = reason
			}
		}

		for id, reason := range wantOn {
			_, has := held[id]
			pl.Wants = append(pl.Wants, Want{
				CID: cid, Item: it.Name, TargetID: id, RelPath: it.RelPath(),
				SizeBytes: row.Size(), Reason: reason, Held: has,
				Online: onlineOf(views, id),
				rank:   it.Recoverability.Disposability()*10 + it.BootstrapRole.Rank(),
			})
		}

		if it.Copies > 0 {
			pl.Shortfalls = append(pl.Shortfalls,
				p.shortfallsFor(it, wantOn, held, views)...)
		}
	}

	// A policy that matches nothing at all looks exactly like a drive that is
	// complete, unless somebody says so (gh #14).
	takes := map[string]bool{}
	for _, w := range pl.Wants {
		takes[w.TargetID] = true
	}
	for _, v := range views {
		if v.ID == p.LocalTargetID || v.Marker == nil || takes[v.ID] {
			continue
		}
		if a := v.Marker.Accepts; len(a.Labels) > 0 || a.Where != "" {
			pl.Notes = append(pl.Notes, fmt.Sprintf(
				"%s takes nothing: no item in the inventory matches its policy (%s). "+
					"For a drive that takes everything: code-pantry target set %s -where 'size >= 0'",
				v.ID, describeAccepts(a), v.Marker.Root))
		}
	}

	// Extras: recorded on a medium, not called for by it. Only computed for
	// media that are attached — what is on an unplugged drive is not something
	// to have opinions about.
	wanted := map[string]bool{}
	for _, w := range pl.Wants {
		wanted[w.TargetID+"\x00"+w.CID] = true
	}
	for _, v := range views {
		if v.Marker == nil || v.ID == p.LocalTargetID {
			continue
		}
		copies, err := p.Store.PresenceOn(v.ID)
		if err != nil {
			return pl, err
		}
		for _, c := range copies {
			if wanted[v.ID+"\x00"+c.CID] || reserved(c.Path) {
				continue
			}
			name := c.CID
			if r, ok := byCID[c.CID]; ok {
				name = r.Name
			}
			pl.Extras = append(pl.Extras, Extra{
				CID: c.CID, Item: name, TargetID: v.ID, RelPath: c.Path,
				SizeBytes: c.SizeBytes, WouldRemove: v.Marker.Armed() && offLimits(*v.Marker) == nil,
			})
		}
	}

	sort.Slice(pl.Wants, func(i, j int) bool {
		if pl.Wants[i].TargetID != pl.Wants[j].TargetID {
			return pl.Wants[i].TargetID < pl.Wants[j].TargetID
		}
		return pl.Wants[i].Item < pl.Wants[j].Item
	})
	sort.Slice(pl.Extras, func(i, j int) bool {
		if pl.Extras[i].TargetID != pl.Extras[j].TargetID {
			return pl.Extras[i].TargetID < pl.Extras[j].TargetID
		}
		return pl.Extras[i].Item < pl.Extras[j].Item
	})
	sort.Slice(pl.Shortfalls, func(i, j int) bool { return pl.Shortfalls[i].Item < pl.Shortfalls[j].Item })
	return pl, nil
}

// shortfallsFor checks an item's redundancy: the count, and any spread.
//
// The two are separate questions and both are asked. copies: 3 alone means
// three targets and nothing more — which is what somebody who types "3" means,
// and is the default precisely so nothing existing changes meaning. But three
// targets can be three USB sticks out of one bag, and those are three copies
// and ONE failure mode. `spread: [medium_kind]` is how you say you meant the
// other thing.
func (p *Pantry) shortfallsFor(it model.Item, wantOn map[string]string,
	held map[string]ledger.Presence, views []TargetView) []Shortfall {

	// Every medium that would hold it once the plan is carried out. The pantry
	// counts when it already has the bytes: a copy on the shelf is a copy.
	placed := make([]string, 0, len(wantOn)+1)
	for id := range wantOn {
		placed = append(placed, id)
	}
	if _, onPantry := held[p.LocalTargetID]; onPantry {
		placed = append(placed, p.LocalTargetID)
	}

	var out []Shortfall
	if len(placed) < it.Copies {
		out = append(out, Shortfall{
			Item: it.Name, Want: it.Copies, Have: len(placed),
			Reason: "not enough media accept it — add a label, widen a rule, or pin it",
		})
	}

	byID := map[string]*target.Marker{}
	for i := range views {
		byID[views[i].ID] = views[i].Marker
	}

	for _, field := range it.Spread {
		// Count DISTINCT values, and count a medium that cannot answer as its
		// own unknown rather than lumping every silent one together — three
		// drives with no location recorded are not known to share a room, and
		// pretending they do would invent a failure nobody has.
		seen := map[string]bool{}
		unknown := 0
		for _, id := range placed {
			m := byID[id]
			if m == nil {
				unknown++
				continue
			}
			if v, ok := m.SpreadValue(field); ok && v != "" {
				seen[v] = true
			} else {
				unknown++
			}
		}
		distinct := len(seen) + unknown
		if distinct < it.Copies {
			reason := fmt.Sprintf("the media that accept it share a %s", field)
			if unknown > 0 {
				reason += fmt.Sprintf("; %d of them do not record one", unknown)
			}
			out = append(out, Shortfall{
				Item: it.Name, Want: it.Copies, Have: distinct,
				Constraint: field, Reason: reason,
			})
		}
	}
	return out
}

// acceptReason says whether a medium wants an item, and which mechanism said
// so. The reason is not decoration: a plan that cannot explain itself is one
// nobody will trust enough to run unattended.
func acceptReason(m target.Marker, it model.Sized, labels []string) (string, bool) {
	for _, want := range m.Accepts.Labels {
		for _, has := range labels {
			if want == has {
				return "label " + want, true
			}
		}
	}
	if !m.Rule().Empty() && m.Rule().Match(it) {
		return "rule: " + m.Rule().Source(), true
	}
	return "", false
}

func describeAccepts(a target.Accepts) string {
	var parts []string
	if len(a.Labels) > 0 {
		parts = append(parts, "label "+strings.Join(a.Labels, " or "))
	}
	if a.Where != "" {
		parts = append(parts, "rule "+a.Where)
	}
	return strings.Join(parts, ", ")
}

func onlineOf(views []TargetView, id string) bool {
	for _, v := range views {
		if v.ID == id {
			return v.Marker != nil
		}
	}
	return false
}
