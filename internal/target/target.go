// Package target reads and writes .code-pantry-target, the marker file by
// which a physical medium describes itself (ADR-0004, spec.md §5).
//
// Two properties of this package are load-bearing, and neither is obvious from
// the type definitions:
//
// THE SAFETY PROPERTY. A medium with no marker is refused for writes,
// unconditionally. That is what stops code-pantry filling a drive that was
// plugged in for some entirely other reason. Every write path goes through
// Require.
//
// UNTRUSTED INPUT. A marker is a YAML file living on removable media. It may
// have been written by an older version, hand-edited at 2am, corrupted by a bad
// unmount, or authored by someone else entirely — a marker arriving on a stick
// from outside is exactly the case this tool should survive. So: every field is
// validated against a closed set, an unrecognised value is refused rather than
// defaulted, and nothing read from a marker is ever used to construct a path.
package target

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/gostega/code-pantry/internal/rule"
	"gopkg.in/yaml.v3"
)

// MarkerName is the file that makes a medium a target. It sits at the root of
// the medium, not inside the pantry directory, so that a human who finds the
// drive in a drawer sees it immediately.
const MarkerName = ".code-pantry-target"

// SchemaVersion is the marker format this build understands.
//
// It is here because a marker outlives the binary that wrote it. These files
// sit on drives for years and get read by whatever version is to hand on the
// day — which, for a tool whose whole premise is surviving an outage, may be
// considerably older than the one that wrote them.
//
// A marker from a NEWER schema is refused rather than read with old semantics.
// That asymmetry is deliberate: the fields this file carries decide what may be
// deleted, and a future version that adds, say, an exclusion list would have
// that list silently ignored by this build. Refusing to act is the only safe
// response to a file you can see you do not fully understand.
const SchemaVersion = 1

// Version is the code-pantry version stamped into markers this build writes, so
// a marker can say what made it. Set from main at startup; "dev" for a build
// outside the release path (never a literal in source).
var Version = "dev"

// SetVersion records the running build's version for markers written from here.
func SetVersion(v string) {
	if v != "" {
		Version = v
	}
}

// Role splits authoritative media from carriers. ADR-0011.
type Role string

const (
	// RolePantry is the medium holding ledger.db — the one writable truth.
	RolePantry Role = "pantry"
	// RoleReplica carries bytes plus a read-only snapshot. No database.
	RoleReplica Role = "replica"
)

// Mode is WHEN a target may be written to. spec.md §5.
type Mode string

const (
	ModeAuto   Mode = "auto"   // on attach, satisfy policy unasked
	ModePrompt Mode = "prompt" // on attach, show the deficit
	ModeManual Mode = "manual" // only when you run place
	ModeReport Mode = "report" // never writes; prints what it would do
	ModeFrozen Mode = "frozen" // read-only; verify only
)

// Fill is HOW MUCH is written. spec.md §5.
type Fill string

const (
	FillPolicy Fill = "policy" // exactly what matches
	FillTopUp  Fill = "top-up" // policy, then best-ranked extras until full
	FillMirror Fill = "mirror" // exactly the match, nothing else
)

// MirrorPolicy is what happens to extras under FillMirror.
type MirrorPolicy string

const (
	// MirrorSoft flags extras and never removes them.
	MirrorSoft MirrorPolicy = "soft"
	// MirrorHard deletes extras, silently and unattended, BY DESIGN. The
	// confirmation happened when the medium was armed (ADR-0008). Adding one at
	// use time is a bug, not a safety improvement — see AGENTS.md principle 5.
	MirrorHard MirrorPolicy = "hard"
)

// MediumKind is what a medium physically IS.
//
// It exists because "three copies" and "three ways of failing" are not the same
// thing, and only the second is what protects a photo. Three USB sticks from
// one batch die of the same thing; a stick, a disc and a sheet of paper do not.
// An item can ask for its copies to be spread across kinds, and that is
// impossible unless media say which kind they are.
//
// It is declared, never inferred. A USB-attached hard disk is not a USB stick,
// and nothing the OS reports tells the two apart in a way worth betting a
// photograph on.
type MediumKind string

const (
	KindUSB     MediumKind = "usb"     // flash stick
	KindHDD     MediumKind = "hdd"     // spinning disk, internal or portable
	KindSSD     MediumKind = "ssd"     // solid state drive
	KindOptical MediumKind = "optical" // CD, DVD, BD-R
	KindTape    MediumKind = "tape"
	KindPaper   MediumKind = "paper"   // printed. Read-only by definition; recorded, never written
	KindNetwork MediumKind = "network" // a NAS or a mount that is somebody else's disk
	KindOther   MediumKind = "other"
)

// MediumKinds is the closed set, in the order a chooser should offer them.
var MediumKinds = []MediumKind{
	KindUSB, KindHDD, KindSSD, KindOptical, KindTape, KindPaper, KindNetwork, KindOther,
}

// ManifestScope is how much of the pantry a replica's snapshot describes.
type ManifestScope string

const (
	// ScopeGlobal describes the whole pantry. The default, because the value of
	// carrying a ledger is knowing what you do NOT have with you (ADR-0011).
	ScopeGlobal ManifestScope = "global"
	// ScopeLocal describes only what is on this medium.
	ScopeLocal ManifestScope = "local"
)

// Accepts is what a target will take: hand-applied labels, and rules over item
// fields. Both compose — spec.md §5, Q10.
type Accepts struct {
	Labels []string `yaml:"labels,omitempty"`
	Where  string   `yaml:"where,omitempty"`
}

// Marker is one medium's self-description.
//
// Every field here came off removable media. Treat it accordingly.
type Marker struct {
	// SchemaVersion is the marker format. Absent means 1: markers written
	// before the field existed are valid, and are not rewritten just to gain a
	// number.
	SchemaVersion int `yaml:"schema_version,omitempty"`

	CID   string `yaml:"cid"`
	ID    string `yaml:"id"`
	Label string `yaml:"label,omitempty"`

	// Created is the date this medium became a target, and never changes.
	// Updated is the last time anything rewrote this file. WrittenBy is the
	// code-pantry version that did.
	//
	// The maintainer asked for all three on 2026-08-30. They cost nothing and they
	// answer the question a drive in a drawer always raises: how old is this,
	// and what made it? A marker reading `written_by: v0.1.0-rc1` and
	// `updated: 2026-03-04` tells you how much to trust its policy fields
	// before you plug it into anything.
	Created   string `yaml:"created,omitempty"`
	Updated   string `yaml:"updated,omitempty"`
	WrittenBy string `yaml:"written_by,omitempty"`

	CapacityHint string `yaml:"capacity_hint,omitempty"`

	// MediumKind is what this thing physically is, and Location is where it
	// normally lives — "home-desk", "go-bag", "mum's house". Both are written
	// by a human when the medium is armed and neither is inferred.
	//
	// They exist to make `spread` answerable: three copies that share a kind
	// die of the same batch, and three that share a location die of the same
	// fire. Location is free text on purpose — nobody can enumerate the places
	// somebody keeps a drive, and a wrong closed set would just be worked
	// around with "other".
	MediumKind MediumKind `yaml:"medium_kind,omitempty"`
	Location   string     `yaml:"location,omitempty"`

	Role          Role          `yaml:"role,omitempty"`
	ManifestScope ManifestScope `yaml:"manifest_scope,omitempty"`

	Accepts Accepts `yaml:"accepts,omitempty"`

	Mode         Mode         `yaml:"mode,omitempty"`
	Fill         Fill         `yaml:"fill,omitempty"`
	MirrorPolicy MirrorPolicy `yaml:"mirror_policy,omitempty"`
	Reserve      string       `yaml:"reserve,omitempty"`

	// rule is Accepts.Where, compiled. Parsed during Validate so that a broken
	// rule is an error when the marker is READ, not a silent non-match later.
	// A rule that quietly accepted nothing would leave a medium looking
	// configured and discovered empty on the day it was needed.
	rule rule.Rule

	// Root is where this marker was read from on THIS machine, at THIS moment.
	// It is not part of the file and is never persisted as identity: the same
	// stick is /media/user/UNTITLED here and /run/media/j/UNTITLED there, and
	// a ledger keyed on that would invent a new medium every time someone
	// plugged the drive into a different laptop (spec.md §5, AC #6).
	Root string `yaml:"-"`
}

// idPattern is deliberately narrow. An id ends up in ledger keys, in report
// output and in messages a human reads under pressure; and a value arriving
// from removable media that could contain "..", a slash or a NUL is a value
// that could one day be joined onto a path. Refusing early is cheaper than
// auditing every use.
var idPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// ErrNoMarker is returned when a medium does not describe itself. It is a
// normal answer, not a failure: most directories are not targets.
var ErrNoMarker = errors.New("no " + MarkerName + " — this medium is not a code-pantry target")

// ValidID reports whether an id is safe to use as an identity and in messages.
func ValidID(id string) bool {
	if !idPattern.MatchString(id) {
		return false
	}
	// "." and ".." pass the character class and are path traversal waiting to
	// happen the first time someone joins an id onto a directory.
	return id != "." && id != ".."
}

// Validate checks a marker against the closed sets of legal values, filling the
// defaults that spec.md §5 gives. It is called on every read.
//
// An unrecognised value is REFUSED, never defaulted. Defaulting an unknown role
// to "pantry" would let a corrupt or hostile marker claim authority (ADR-0011);
// defaulting an unknown mode to "auto" would let one claim the right to write
// unattended. When this file stops making sense, the safe answer is to stop.
func (m *Marker) Validate() error {
	// Schema first: if this file is from a version that knows things this one
	// does not, nothing below is trustworthy enough to act on.
	if m.SchemaVersion == 0 {
		m.SchemaVersion = 1
	}
	if m.SchemaVersion < 0 {
		return fmt.Errorf("schema_version %d is not a version", m.SchemaVersion)
	}
	if m.SchemaVersion > SchemaVersion {
		return fmt.Errorf(
			"this marker is schema_version %d and this build understands %d — "+
				"it was written by a newer code-pantry (%s) and may carry rules this build "+
				"would ignore. Refusing to act on it rather than guessing",
			m.SchemaVersion, SchemaVersion, orUnknown(m.WrittenBy))
	}
	if !ValidID(m.ID) {
		return fmt.Errorf("id %q is not a valid target id "+
			"(lower-case letters, digits, dot, dash and underscore; up to 64 characters)", m.ID)
	}
	if m.CID == "" {
		return fmt.Errorf("target %q has no cid — a cid is forever and is never minted on read", m.ID)
	}
	if strings.ContainsAny(m.Label, "\n\r\x00") {
		return fmt.Errorf("target %q has a label containing control characters", m.ID)
	}

	if m.Role == "" {
		m.Role = RoleReplica
	}
	switch m.Role {
	case RolePantry, RoleReplica:
	default:
		return fmt.Errorf("target %q: role %q must be pantry or replica", m.ID, m.Role)
	}

	if m.MediumKind == "" {
		m.MediumKind = KindOther
	}
	if !validKind(m.MediumKind) {
		return fmt.Errorf("target %q: medium_kind %q must be one of %s",
			m.ID, m.MediumKind, kindList())
	}
	if strings.ContainsAny(m.Location, "\n\r\x00") {
		return fmt.Errorf("target %q has a location containing control characters", m.ID)
	}

	if m.ManifestScope == "" {
		m.ManifestScope = ScopeGlobal
	}
	switch m.ManifestScope {
	case ScopeGlobal, ScopeLocal:
	default:
		return fmt.Errorf("target %q: manifest_scope %q must be global or local", m.ID, m.ManifestScope)
	}

	if m.Mode == "" {
		m.Mode = ModeManual
	}
	switch m.Mode {
	case ModeAuto, ModePrompt, ModeManual, ModeReport, ModeFrozen:
	default:
		return fmt.Errorf("target %q: mode %q must be one of auto, prompt, manual, report, frozen", m.ID, m.Mode)
	}

	if m.Fill == "" {
		m.Fill = FillPolicy
	}
	switch m.Fill {
	case FillPolicy, FillTopUp, FillMirror:
	default:
		return fmt.Errorf("target %q: fill %q must be one of policy, top-up, mirror", m.ID, m.Fill)
	}

	switch m.MirrorPolicy {
	case "":
	case MirrorSoft, MirrorHard:
		if m.Fill != FillMirror {
			return fmt.Errorf("target %q: mirror_policy is only meaningful with fill: mirror, and fill is %q",
				m.ID, m.Fill)
		}
	default:
		return fmt.Errorf("target %q: mirror_policy %q must be soft or hard", m.ID, m.MirrorPolicy)
	}
	if m.Fill == FillMirror && m.MirrorPolicy == "" {
		// The safe half of a destructive pair. An armed hard mirror must be
		// something someone wrote down deliberately.
		m.MirrorPolicy = MirrorSoft
	}

	if _, err := ParseSize(m.CapacityHint); err != nil {
		return fmt.Errorf("target %q: capacity_hint: %w", m.ID, err)
	}
	if _, err := ParseSize(m.Reserve); err != nil {
		return fmt.Errorf("target %q: reserve: %w", m.ID, err)
	}
	for _, l := range m.Accepts.Labels {
		if l == "" || strings.ContainsAny(l, "\n\r\x00") {
			return fmt.Errorf("target %q: accepts.labels contains an empty or unprintable label", m.ID)
		}
	}
	// Last, so that a marker with this error has nothing else wrong with it.
	r, err := rule.Parse(m.Accepts.Where)
	if err != nil {
		return ruleError{fmt.Errorf("target %q: %w", m.ID, err)}
	}
	m.rule = r
	return nil
}

// Rule is the compiled accepts.where expression. Empty when the target names
// no rule, which is different from a rule that matches nothing.
func (m Marker) Rule() rule.Rule { return m.rule }

// Accepts reports whether this target wants an item: by hand-applied label, or
// by rule. The two compose — spec.md §5, Q10 — and either is sufficient.
//
// A target with neither labels nor a rule accepts nothing by policy. It can
// still be written to by an explicit pin, which is how "and specifically here"
// stays possible for a medium that has no general policy at all.
func (m Marker) AcceptsItem(it rule.Item, labels []string) bool {
	for _, want := range m.Accepts.Labels {
		for _, has := range labels {
			if want == has {
				return true
			}
		}
	}
	if m.rule.Empty() {
		return false
	}
	return m.rule.Match(it)
}

func validKind(k MediumKind) bool {
	for _, v := range MediumKinds {
		if v == k {
			return true
		}
	}
	return false
}

func kindList() string {
	out := make([]string, 0, len(MediumKinds))
	for _, k := range MediumKinds {
		out = append(out, string(k))
	}
	return strings.Join(out, ", ")
}

// SpreadValue returns what this medium counts as for one spread field, so that
// two media sharing a value cannot both satisfy a spread constraint.
func (m Marker) SpreadValue(field string) (string, bool) {
	switch field {
	case "medium_kind":
		return string(m.MediumKind), true
	case "location":
		// An unset location is not "the same place as every other unset one" —
		// it is unknown, and treating unknown as a shared value would silently
		// collapse three unlabelled drives into one failure mode.
		if m.Location == "" {
			return "", false
		}
		return m.Location, true
	}
	return "", false
}

// SpreadFields are the marker fields an item may ask its copies to differ on.
var SpreadFields = []string{"medium_kind", "location"}

func orUnknown(s string) string {
	if s == "" {
		return "version not recorded"
	}
	return s
}

// Armed reports whether this medium is configured to delete without asking.
// The one place in the program that removes data checks this, and it is
// answered by the medium's own marker file — never by a flag, never by a
// prompt (ADR-0008, AGENTS.md principles 4 and 5).
func (m Marker) Armed() bool {
	return m.Fill == FillMirror && m.MirrorPolicy == MirrorHard
}

// Writable reports whether this target may be written to at all.
func (m Marker) Writable() bool { return m.Mode != ModeFrozen && m.Mode != ModeReport }

// MarkerPath is where the marker lives on a medium mounted at root.
func MarkerPath(root string) string { return filepath.Join(root, MarkerName) }

// Read loads the marker at the root of a medium.
//
// A missing marker returns ErrNoMarker, which callers distinguish from a
// corrupt one: "this is not a target" and "this is a target and something is
// wrong with it" want very different responses.
func Read(root string) (Marker, error) {
	b, err := os.ReadFile(MarkerPath(root))
	return parse(b, err, root)
}

// ReadIn is Read through a medium that has already been opened. What it says
// holds for everything done through r: a path can come to mean another disk, or
// the empty folder one was mounted on, and an open root cannot.
func ReadIn(r *os.Root) (Marker, error) {
	b, err := r.ReadFile(MarkerName)
	return parse(b, err, r.Name())
}

func parse(b []byte, err error, root string) (Marker, error) {
	var m Marker
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return m, ErrNoMarker
		}
		return m, err
	}
	// Refuse unknown fields. A marker is how a medium says what may be done to
	// it, and a misspelled `mirror_polcy:` silently ignored means falling back
	// to a default the person writing the file did not choose.
	dec := yaml.NewDecoder(strings.NewReader(string(b)))
	dec.KnownFields(true)
	if err := dec.Decode(&m); err != nil {
		return m, fmt.Errorf("%s: %w", MarkerPath(root), err)
	}
	m.Root = root
	if err := m.Validate(); err != nil {
		if errors.As(err, new(ruleError)) {
			return m, fmt.Errorf("%s: %w. Nothing is written to it or removed from it until that is put right: "+
				"code-pantry target set %s -where '…'", MarkerPath(root), err, ShellQuote(root))
		}
		return m, fmt.Errorf("%s: %w", MarkerPath(root), err)
	}
	return m, nil
}

// ruleError is a rule that cannot be read, in a marker that is otherwise sound.
type ruleError struct{ error }

func (e ruleError) Unwrap() error { return e.error }

// ReadToChange is Read for a marker that is about to be given another policy. A
// rule that cannot be read is no error here, or there would be no way to replace
// it. Whatever is written in the end is checked in full.
func ReadToChange(root string) (Marker, error) {
	m, err := Read(root)
	if errors.As(err, new(ruleError)) {
		err = nil
	}
	return m, err
}

// Require returns the marker for a medium about to be written to, or an error.
//
// THE SAFETY PROPERTY, in one function. Every write path calls this. There is
// no flag to skip it and no prompt to override it: a drive plugged in for some
// other reason must never be fillable by this tool, and an override is exactly
// how that guarantee gets spent on a busy afternoon.
func Require(root string) (Marker, error) {
	m, err := Read(root)
	return writable(m, err, root)
}

// RequireIn is Require for a medium that has already been opened.
func RequireIn(r *os.Root) (Marker, error) {
	m, err := ReadIn(r)
	return writable(m, err, r.Name())
}

func writable(m Marker, err error, root string) (Marker, error) {
	if err != nil {
		if errors.Is(err, ErrNoMarker) {
			return m, fmt.Errorf("refusing to write to %s: %w.\n"+
				"        If this really is a pantry medium, run: code-pantry target add %s",
				root, err, root)
		}
		return m, err
	}
	if !m.Writable() {
		return m, fmt.Errorf("refusing to write to %s: target %q is mode %q", root, m.ID, m.Mode)
	}
	return m, nil
}

// IsMarked reports whether a medium describes itself, without caring what it
// says. Used to decide whether a mounted volume is one of ours at all.
func IsMarked(root string) bool {
	_, err := os.Stat(MarkerPath(root))
	return err == nil
}

// Write creates a marker on a medium.
//
// It refuses to overwrite. A marker carries a cid, and a cid is forever
// (ADR-0008): rewriting one would mint a second identity for a medium that
// already had one, and every presence record naming the old id would become a
// copy the ledger believes exists on a drive that no longer answers to that
// name.
func Write(root string, m Marker) error {
	path := MarkerPath(root)
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("%s already exists — a medium keeps the identity it was given (docs/adr/0008)", path)
	}
	if m.Created == "" {
		m.Created = today()
	}
	return writeMarker(path, m)
}

// Update rewrites an existing marker, keeping everything that is identity and
// refreshing everything that is provenance.
//
// The cid and the created date are taken from the file on the medium, not from
// the caller: a cid is forever (AGENTS.md principle 10), and "when did this
// become a target" is not a thing a later write gets to revise. Everything else
// — policy, labels, rules — is the caller's to change, which is the point.
func Update(root string, m Marker) error {
	existing, err := ReadToChange(root)
	if err != nil {
		return err
	}
	m.CID = existing.CID
	m.Created = existing.Created
	if m.Created == "" {
		m.Created = today()
	}
	if m.ID == "" {
		m.ID = existing.ID
	}
	if m.ID != existing.ID {
		return fmt.Errorf(
			"refusing to rename target %q to %q in place: every presence record names the old id. "+
				"Edit %s by hand if you mean it",
			existing.ID, m.ID, MarkerPath(root))
	}
	return writeMarker(MarkerPath(root), m)
}

func today() string { return time.Now().UTC().Format("2006-01-02") }

func writeMarker(path string, m Marker) error {
	// Provenance is stamped here rather than by each caller, so there is no way
	// to write a marker that does not say what made it or when.
	m.SchemaVersion = SchemaVersion
	m.Updated = today()
	m.WrittenBy = Version

	if err := m.Validate(); err != nil {
		return err
	}
	body, err := yaml.Marshal(m)
	if err != nil {
		return err
	}
	header := "# This medium is a code-pantry target.\n" +
		"#\n" +
		"# The marker IS the identity. Mount path is irrelevant: plug this into any\n" +
		"# machine, at any path, and code-pantry knows what it is holding.\n" +
		"#\n" +
		"# A medium with no marker is never written to. That is the safety property:\n" +
		"# a drive plugged in for some other reason cannot be filled by this tool.\n" +
		"#\n" +
		"# mode          when it may be written: auto | prompt | manual | report | frozen\n" +
		"# fill          how much:               policy | top-up | mirror\n" +
		"# mirror_policy under fill: mirror:     soft (flag extras) | hard (delete them)\n" +
		"#\n" +
		"# mode: auto + fill: mirror + mirror_policy: hard DELETES WITHOUT ASKING,\n" +
		"# unattended, by design. Arming it is the decision; using it is not. If that\n" +
		"# is not what you want, this file is where you say so.\n" +
		"#\n" +
		"# medium_kind and location are what let an item ask for its copies to be\n" +
		"# SPREAD rather than merely counted. Three usb sticks are three copies but\n" +
		"# one failure mode; a stick, a disc and a printout are three of both.\n" +
		"#\n" +
		"# created / updated / written_by / schema_version say how old this file is and\n" +
		"# what made it. A newer code-pantry can read an older marker; an OLDER one\n" +
		"# refuses a newer schema rather than acting on rules it cannot see.\n" +
		"\n"
	return os.WriteFile(path, append([]byte(header), body...), 0o644)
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
