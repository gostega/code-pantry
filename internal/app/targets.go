package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gostega/code-pantry/internal/ledger"
	"github.com/gostega/code-pantry/internal/model"
	"github.com/gostega/code-pantry/internal/target"
)

// TargetView is one medium as `targets` shows it: what the ledger remembers,
// plus what the marker says when the medium is actually in front of us.
type TargetView struct {
	ledger.Target

	// Marker is the medium's live self-description, present only when the
	// medium is online. When it is nil the policy columns read "—", which is
	// the honest answer: the marker is on the drive, and the drive is in a
	// drawer. Guessing from a cached copy is how you end up believing an
	// unplugged disk is not armed when it is.
	Marker *target.Marker

	// Err is a medium that is present but whose marker will not parse. It is
	// shown rather than skipped: a target that has become unreadable is
	// something to fix, and silence about it is how it stays broken.
	Err error
}

// Policy renders the write policy for a listing, or "—" when the medium is not
// here to be asked.
func (v TargetView) Policy() string {
	if v.Marker == nil {
		return "—"
	}
	s := fmt.Sprintf("%s / %s", v.Marker.Mode, v.Marker.Fill)
	if v.Marker.MirrorPolicy != "" {
		s += " / " + string(v.Marker.MirrorPolicy)
	}
	if v.Marker.Armed() {
		s += "  ARMED"
	}
	return s
}

// Targets lists every medium the pantry knows about, refreshing the online
// state of each by looking for its marker at the path it was last seen at.
//
// The mount path is a HINT, never identity (spec.md §5, AC #6). If the drive is
// mounted somewhere else today, this reports it offline and finding it again is
// `target add` on the new path — which recognises the cid and updates the
// remembered path rather than creating a second medium.
func (p *Pantry) Targets() ([]TargetView, error) {
	known, err := p.Store.Targets()
	if err != nil {
		return nil, err
	}
	out := make([]TargetView, 0, len(known))
	for _, t := range known {
		v := TargetView{Target: t}
		if t.Root != "" {
			m, err := target.Read(t.Root)
			switch {
			case err == nil && m.ID == t.ID && m.CID != t.CID && t.ID != p.LocalTargetID:
				// The cid is the identity (ADR-0008); an id is only a name, and
				// somebody else's drive can be called fieldkit1 too. What the
				// ledger says about ours is not true of this one. The pantry's own
				// row is older than its marker and may have another cid.
				v.Err = fmt.Errorf("%s holds a different medium that is also called %q", t.Root, m.ID)
			case err == nil && m.ID == t.ID:
				v.Marker = &m
			case err == nil:
				// A marker is there, and it belongs to a different medium.
				// Somebody's mountpoint got reused; this target is not here.
				v.Err = fmt.Errorf("%s now holds target %q, not %q", t.Root, m.ID, t.ID)
			case errors.Is(err, target.ErrNoMarker):
				// Offline, or unmounted. Not an error: absent is not missing.
			default:
				v.Err = err
			}
		}
		if v.Marker != nil {
			if err := p.Store.UpsertTarget(t.CID, t.ID, t.Label, t.Root, true); err != nil {
				return nil, err
			}
			v.Online = true
			v.LastSeen = time.Now().UTC()
		} else {
			// One at a time, once it has been looked for. Another run may be reading
			// this, and must not find drives that are here marked as away.
			if err := p.Store.SetTargetOffline(t.ID, t.Root); err != nil {
				return nil, err
			}
			v.Online = false
		}
		out = append(out, v)
	}
	return out, nil
}

// AddTargetOptions configures a medium being brought into the pantry.
type AddTargetOptions struct {
	ID           string
	Label        string
	Role         target.Role
	Mode         target.Mode
	Fill         target.Fill
	MirrorPolicy target.MirrorPolicy
	CapacityHint string
	Reserve      string
	Labels       []string
	Where        string

	// MediumKind and Location are what make `spread` answerable — an item can
	// ask for its copies to sit on different KINDS of thing, or in different
	// places, and neither is knowable unless the medium says so when it is
	// armed.
	MediumKind target.MediumKind
	Location   string

	// AlwaysConnected is kept in the ledger and not in the marker.
	AlwaysConnected bool
}

// AddTarget writes a marker to a medium and registers it.
//
// The medium must exist and be a directory; the caller is responsible for
// having confirmed with the operator first. That confirmation belongs here, at
// CONFIGURE time, and nowhere near the code that later writes to this drive —
// AGENTS.md principle 5.
func (p *Pantry) AddTarget(root string, opts AddTargetOptions) (target.Marker, error) {
	var m target.Marker

	fi, err := os.Stat(root)
	if err != nil {
		return m, err
	}
	if !fi.IsDir() {
		return m, fmt.Errorf("%s is not a directory", root)
	}

	// Already a target? Then this is the same drive turning up at a new
	// mountpoint, which is the ordinary case for removable media and must not
	// mint a second identity.
	if existing, err := target.Read(root); err == nil {
		if err := p.RegisterTarget(existing); err != nil {
			return existing, err
		}
		return existing, fmt.Errorf("%s is already target %q — its remembered path is now up to date, "+
			"and nothing else was changed. To change what it takes, use: code-pantry target set %s -where …",
			root, existing.ID, ShellQuote(root))
	} else if !errors.Is(err, target.ErrNoMarker) {
		return m, err
	}

	id := opts.ID
	if id == "" {
		id = suggestID(root)
	}
	if !target.ValidID(id) {
		return m, fmt.Errorf("%q is not a usable target id "+
			"(lower-case letters, digits, dot, dash and underscore)", id)
	}
	// AC #4, before anything is written: an id already in use by a DIFFERENT
	// medium is refused, not merged. Merging would fold two drives into one
	// ledger row and every presence record would then be a lie about which
	// disk the bytes are on.
	if existing, found, err := p.Store.TargetByID(id); err != nil {
		return m, err
	} else if found {
		return m, fmt.Errorf("target id %q is already taken by the medium last seen at %s (cid %s) — "+
			"choose another id with -id", id, existing.Root, existing.CID)
	}

	m = target.Marker{
		CID:          model.NewCID(),
		ID:           id,
		Label:        opts.Label,
		CapacityHint: opts.CapacityHint,
		Role:         opts.Role,
		MediumKind:   opts.MediumKind,
		Location:     opts.Location,
		Mode:         opts.Mode,
		Fill:         opts.Fill,
		MirrorPolicy: opts.MirrorPolicy,
		Reserve:      opts.Reserve,
		Accepts:      target.Accepts{Labels: opts.Labels, Where: opts.Where},
	}
	if err := target.Write(root, m); err != nil {
		return m, err
	}
	m.Root = root
	if err := p.RegisterTarget(m); err != nil || !opts.AlwaysConnected {
		return m, err
	}
	return m, p.SetAlwaysConnected(m.ID, true)
}

// RegisterTarget records a medium in the ledger, refusing an id that belongs to
// a different medium.
//
// Identity is the cid in the marker. The id is a human handle and the root is
// where it happened to be mounted; both may change, and neither is what the
// ledger keys on when deciding whether this is a drive it already knows.
func (p *Pantry) RegisterTarget(m target.Marker) error {
	existing, found, err := p.Store.TargetByID(m.ID)
	if err != nil {
		return err
	}
	if found && existing.CID != m.CID {
		return fmt.Errorf("refusing to register %s: target id %q already belongs to cid %s, "+
			"and this medium carries cid %s. Two media are claiming one identity; "+
			"rename one in its %s",
			m.Root, m.ID, existing.CID, m.CID, target.MarkerName)
	}
	return p.Store.UpsertTarget(m.CID, m.ID, m.Label, m.Root, true)
}

// RequireWritable is the gate every path that writes to a medium goes through.
//
// AC #3, and the safety property in one call: a medium with no marker is
// refused, unconditionally and with a message that says what to do about it.
// There is no flag to skip this. An override would be spent within a week on an
// afternoon when someone was in a hurry, which is precisely the afternoon this
// exists to survive.
func (p *Pantry) RequireWritable(root string) (target.Marker, error) {
	m, err := target.Require(root)
	if err != nil {
		return m, err
	}
	if err := p.RegisterTarget(m); err != nil {
		return m, err
	}
	return m, nil
}

// suggestID proposes an id from the mountpoint's own name, which is usually the
// volume label and therefore already the name the human uses for the drive.
// It is only a suggestion: the id it produces is written into the marker once
// and is identity from then on.
func suggestID(root string) string {
	base := filepath.Base(filepath.Clean(root))
	out := make([]rune, 0, len(base))
	for _, r := range base {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			out = append(out, r)
		case r >= 'A' && r <= 'Z':
			out = append(out, r+('a'-'A'))
		default:
			out = append(out, '-')
		}
	}
	id := strings.Trim(string(out), "-")
	if !target.ValidID(id) {
		// A cid is Crockford base32 and therefore upper case; ids are not.
		return "medium-" + strings.ToLower(model.NewCID()[:8])
	}
	return id
}

// TargetChange is what `target set` changes on a medium that is already a
// target. A nil field is left as it is; a non-nil one replaces it, including
// with "" to clear it — clearing a rule is a change somebody can want.
//
// Identity is not here. The cid is forever (AGENTS.md principle 10), the id
// names every presence record, and the role decides authority (ADR-0011);
// none of them is a policy setting.
type TargetChange struct {
	Label        *string
	Mode         *target.Mode
	Fill         *target.Fill
	MirrorPolicy *target.MirrorPolicy
	Labels       *[]string
	Where        *string
	MediumKind   *target.MediumKind
	Location     *string
	CapacityHint *string
	Reserve      *string

	// AlwaysConnected is not part of the marker, and is all that can be changed
	// while the medium is away.
	AlwaysConnected *bool
}

// Empty reports whether the change would change nothing.
func (c TargetChange) Empty() bool { return c.AlwaysConnected == nil && c.MarkerUntouched() }

// MarkerUntouched reports whether nothing on the medium itself would change.
func (c TargetChange) MarkerUntouched() bool {
	return c.Label == nil && c.Mode == nil && c.Fill == nil && c.MirrorPolicy == nil &&
		c.Labels == nil && c.Where == nil && c.MediumKind == nil && c.Location == nil &&
		c.CapacityHint == nil && c.Reserve == nil
}

// Apply returns the marker with the change made, without writing anything, so
// the caller can show both before asking.
func (c TargetChange) Apply(m target.Marker) target.Marker {
	set := func(dst *string, v *string) {
		if v != nil {
			*dst = *v
		}
	}
	set(&m.Label, c.Label)
	set(&m.Location, c.Location)
	set(&m.CapacityHint, c.CapacityHint)
	set(&m.Reserve, c.Reserve)
	set(&m.Accepts.Where, c.Where)
	if c.Mode != nil {
		m.Mode = *c.Mode
	}
	if c.Fill != nil {
		m.Fill = *c.Fill
		// A mirror policy only means something under fill: mirror. Leaving a
		// stale one behind after moving off mirror would make the marker read
		// as armed-in-waiting to anyone opening it.
		if m.Fill != target.FillMirror && c.MirrorPolicy == nil {
			m.MirrorPolicy = ""
		}
	}
	if c.MirrorPolicy != nil {
		m.MirrorPolicy = *c.MirrorPolicy
	}
	if c.Labels != nil {
		m.Accepts.Labels = append([]string(nil), (*c.Labels)...)
	}
	if c.MediumKind != nil {
		m.MediumKind = *c.MediumKind
	}
	return m
}

// SetTarget changes the policy of a medium that is already a target.
//
// `target add` on such a medium only refreshes its remembered path: adding is
// minting an identity, and a second `add` must never quietly rewrite one. This
// is the separate, explicit way to say what an existing medium should take.
// Like arming, it is a configure-time decision, so the caller confirms first
// (AGENTS.md principle 5); nothing at use time asks again.
func (p *Pantry) SetTarget(root string, c TargetChange) (before, after target.Marker, err error) {
	before, err = target.Read(root)
	if errors.Is(err, target.ErrNoMarker) {
		return before, before, fmt.Errorf("%s is not a target yet — use: code-pantry target add %s", root, ShellQuote(root))
	}
	if err != nil {
		return before, before, err
	}
	if c.Empty() {
		return before, before, errors.New("target set changes nothing without at least one of " +
			"-label -mode -fill -mirror -accepts -where -medium -location -capacity -reserve -always-connected")
	}
	after = before
	if !c.MarkerUntouched() {
		if err := target.Update(root, c.Apply(before)); err != nil {
			return before, before, err
		}
		if after, err = target.Read(root); err != nil {
			return before, after, err
		}
	}
	if err := p.RegisterTarget(after); err != nil || c.AlwaysConnected == nil {
		return before, after, err
	}
	return before, after, p.SetAlwaysConnected(after.ID, *c.AlwaysConnected)
}

// ShellQuote makes a path one word of a command somebody will paste.
func ShellQuote(s string) string {
	if !strings.ContainsFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/._-+:@%", r))
	}) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
