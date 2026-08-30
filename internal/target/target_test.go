package target

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(MarkerPath(dir), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestReadsTheSpecExample(t *testing.T) {
	// The marker as spec.md §5 prints it, so the documented file and the parser
	// cannot drift apart without this failing.
	dir := write(t, `
cid: 01JQ8ZM4P8QRST5UVWXYZ0124
id: flashusb-a
label: "blue Sandisk 128G"
created: 2026-08-25
capacity_hint: 128G

role: replica
manifest_scope: global

accepts:
  labels: [critical-doc, bootstrap]
  where: recoverability == not_recoverable_offline && size < 5G

mode: auto
fill: mirror
mirror_policy: hard
reserve: 8G
`)
	m, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	if m.ID != "flashusb-a" || m.Label != "blue Sandisk 128G" {
		t.Errorf("identity fields wrong: %+v", m)
	}
	if m.Mode != ModeAuto || m.Fill != FillMirror || m.MirrorPolicy != MirrorHard {
		t.Errorf("policy fields wrong: %+v", m)
	}
	if !m.Armed() {
		t.Error("auto + mirror + hard is the armed configuration")
	}
	if len(m.Accepts.Labels) != 2 || m.Accepts.Where == "" {
		t.Errorf("accepts not read: %+v", m.Accepts)
	}
	if m.Root != dir {
		t.Errorf("Root should record where it was read from, got %q", m.Root)
	}
}

// THE SAFETY PROPERTY. Nothing else in this package matters if this fails.
func TestUnmarkedMediumIsRefusedForWrites(t *testing.T) {
	dir := t.TempDir()

	if IsMarked(dir) {
		t.Fatal("an empty directory is not a target")
	}
	if _, err := Read(dir); !errors.Is(err, ErrNoMarker) {
		t.Fatalf("want ErrNoMarker, got %v", err)
	}
	_, err := Require(dir)
	if err == nil {
		t.Fatal("an unmarked medium must be refused for writes")
	}
	// The message has to be actionable: someone hitting this is holding a
	// drive and wondering what to do with it.
	if !strings.Contains(err.Error(), "target add") {
		t.Errorf("the refusal should say how to make it a target: %v", err)
	}
}

func TestFrozenAndReportTargetsRefuseWrites(t *testing.T) {
	for _, mode := range []Mode{ModeFrozen, ModeReport} {
		dir := write(t, "cid: 01JQ8ZM4P8QRST5UVWXYZ0124\nid: t\nmode: "+string(mode)+"\n")
		if _, err := Require(dir); err == nil {
			t.Errorf("mode %q must refuse writes", mode)
		}
	}
}

// AC #5. A marker is untrusted input: it lives on removable media and may have
// been written by anyone. None of it may ever become a path.
func TestHostileMarkerCannotEscapeTheTargetRoot(t *testing.T) {
	hostile := []string{
		"../../../../etc/cron.d/x",
		"/etc/passwd",
		"..",
		".",
		"a/b",
		`c:\windows`,
		"has space",
		"NUL\x00byte",
		"UPPER",
		strings.Repeat("x", 65),
		"-starts-with-dash",
		"..%2f..%2fetc",
	}
	for _, id := range hostile {
		if ValidID(id) {
			t.Errorf("id %q must be refused", id)
		}
		dir := write(t, "cid: 01JQ8ZM4P8QRST5UVWXYZ0124\nid: "+strconvQuote(id)+"\n")
		if _, err := Read(dir); err == nil {
			t.Errorf("a marker with id %q must not parse", id)
		}
		// And the refusal must happen before anything is written anywhere.
		if _, err := os.Stat(filepath.Join(dir, "..", "escaped")); err == nil {
			t.Fatalf("id %q caused a write outside the target root", id)
		}
	}
}

// strconvQuote is a local YAML-safe quoter: several of the hostile ids above
// are not valid bare YAML scalars, and the test is about the id reaching
// validation, not about how it was spelled in the file.
func strconvQuote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case 0:
			b.WriteString(`\0`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// An unrecognised value is refused, never defaulted. Defaulting an unknown role
// to "pantry" would let a corrupt marker claim authority (ADR-0011); an unknown
// mode defaulting to "auto" would let one claim the right to write unattended.
func TestUnknownValuesAreRefusedNotDefaulted(t *testing.T) {
	base := "cid: 01JQ8ZM4P8QRST5UVWXYZ0124\nid: t\n"
	for _, line := range []string{
		"role: authoritative\n",
		"mode: whenever\n",
		"fill: everything\n",
		"fill: mirror\nmirror_policy: aggressive\n",
		"manifest_scope: partial\n",
		"capacity_hint: some\n",
		"reserve: lots\n",
	} {
		if _, err := Read(write(t, base+line)); err == nil {
			t.Errorf("%q must be refused", strings.TrimSpace(line))
		}
	}
}

// A misspelled key silently ignored means falling back to a default the person
// writing the file did not choose — on the file that says what may be deleted.
func TestMisspelledKeyIsRefused(t *testing.T) {
	dir := write(t, "cid: 01JQ8ZM4P8QRST5UVWXYZ0124\nid: t\nmirror_polcy: soft\n")
	if _, err := Read(dir); err == nil {
		t.Fatal("an unknown key in a marker must be an error")
	}
}

// mirror_policy without fill: mirror is a marker whose author believed they had
// configured something they had not.
func TestMirrorPolicyWithoutMirrorFillIsRefused(t *testing.T) {
	dir := write(t, "cid: 01JQ8ZM4P8QRST5UVWXYZ0124\nid: t\nfill: policy\nmirror_policy: hard\n")
	if _, err := Read(dir); err == nil {
		t.Fatal("mirror_policy is only meaningful with fill: mirror")
	}
}

// Defaults are the cautious end of every axis: a marker that says only what it
// is must not thereby arm anything.
func TestDefaultsAreTheSafeOnes(t *testing.T) {
	m, err := Read(write(t, "cid: 01JQ8ZM4P8QRST5UVWXYZ0124\nid: t\n"))
	if err != nil {
		t.Fatal(err)
	}
	if m.Mode != ModeManual || m.Fill != FillPolicy || m.Role != RoleReplica {
		t.Errorf("unsafe defaults: %+v", m)
	}
	if m.ManifestScope != ScopeGlobal {
		t.Errorf("manifest_scope should default to global (ADR-0011), got %q", m.ManifestScope)
	}
	if m.Armed() {
		t.Error("a minimal marker must not be armed")
	}
	// fill: mirror alone defaults to soft — deleting is never the default.
	m, err = Read(write(t, "cid: 01JQ8ZM4P8QRST5UVWXYZ0124\nid: t\nfill: mirror\n"))
	if err != nil {
		t.Fatal(err)
	}
	if m.MirrorPolicy != MirrorSoft || m.Armed() {
		t.Errorf("fill: mirror alone must default to soft, got %q", m.MirrorPolicy)
	}
}

func TestMarkerNeedsACID(t *testing.T) {
	if _, err := Read(write(t, "id: t\n")); err == nil {
		t.Fatal("a marker with no cid must be refused, not given one on read")
	}
}

// A cid is forever (AGENTS.md principle 10). Rewriting a marker would mint a
// second identity for a medium that already had one, and every presence record
// naming the old id would become a claim about a drive that no longer answers.
func TestWriteRefusesToOverwrite(t *testing.T) {
	dir := t.TempDir()
	m := Marker{CID: "01JQ8ZM4P8QRST5UVWXYZ0124", ID: "flashusb-a"}
	if err := Write(dir, m); err != nil {
		t.Fatal(err)
	}
	if err := Write(dir, Marker{CID: "01JQ8ZM4P8QRST5UVWXYZ0125", ID: "flashusb-a"}); err == nil {
		t.Fatal("Write must refuse to replace an existing marker")
	}
	back, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	if back.CID != m.CID {
		t.Errorf("the original cid must survive: got %q", back.CID)
	}
	b, _ := os.ReadFile(MarkerPath(dir))
	if !strings.Contains(string(b), "DELETES WITHOUT ASKING") {
		t.Error("the written marker should explain, in the file, what arming it means")
	}
	if Write(dir+"-missing", m) == nil {
		t.Error("writing to a nonexistent directory should fail")
	}
}

func TestParseSize(t *testing.T) {
	cases := map[string]int64{
		"":      0,
		"0":     0,
		"512":   512,
		"4K":    4 << 10,
		"8G":    8 << 30,
		"8 GiB": 8 << 30,
		"128G":  128 << 30,
		"1.5T":  1536 << 30,
		"2TB":   2 << 40,
		"100M":  100 << 20,
	}
	for in, want := range cases {
		got, err := ParseSize(in)
		if err != nil {
			t.Errorf("ParseSize(%q): %v", in, err)
			continue
		}
		if got != want {
			t.Errorf("ParseSize(%q) = %d, want %d", in, got, want)
		}
	}
	for _, bad := range []string{"lots", "-5G", "G", "1.2.3", "∞"} {
		if _, err := ParseSize(bad); err == nil {
			t.Errorf("ParseSize(%q) should fail", bad)
		}
	}
}

// The maintainer, 2026-08-30: "a marker should include the schema version and
// code-pantry version it was made with, and the date first written and last
// written, etc". A drive in a drawer always raises the same question — how old
// is this, and what made it — and the file should answer it.
func TestMarkerRecordsItsOwnProvenance(t *testing.T) {
	SetVersion("v0.2.0-rc1")
	t.Cleanup(func() { Version = "dev" })

	dir := t.TempDir()
	if err := Write(dir, Marker{CID: "01JQ8ZM4P8QRST5UVWXYZ0124", ID: "flashusb-a"}); err != nil {
		t.Fatal(err)
	}
	m, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	if m.SchemaVersion != SchemaVersion {
		t.Errorf("schema_version = %d, want %d", m.SchemaVersion, SchemaVersion)
	}
	if m.WrittenBy != "v0.2.0-rc1" {
		t.Errorf("written_by = %q, want the running version", m.WrittenBy)
	}
	if m.Created == "" || m.Updated == "" {
		t.Errorf("created and updated must both be stamped: %+v", m)
	}
	if m.Created != m.Updated {
		t.Errorf("on first write the two dates are the same: %q vs %q", m.Created, m.Updated)
	}
}

// Update refreshes provenance and policy while identity stays put. The cid and
// the created date come off the medium, not from the caller: a cid is forever,
// and "when did this become a target" is not a thing a later write revises.
func TestUpdateKeepsIdentityAndRefreshesProvenance(t *testing.T) {
	SetVersion("v0.1.0")
	t.Cleanup(func() { Version = "dev" })

	dir := t.TempDir()
	if err := Write(dir, Marker{CID: "01JQ8ZM4P8QRST5UVWXYZ0124", ID: "flashusb-a", Created: "2026-01-01"}); err != nil {
		t.Fatal(err)
	}

	SetVersion("v0.3.0")
	if err := Update(dir, Marker{ID: "flashusb-a", Label: "relabelled", Mode: ModeFrozen}); err != nil {
		t.Fatal(err)
	}
	m, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	if m.CID != "01JQ8ZM4P8QRST5UVWXYZ0124" {
		t.Errorf("a cid is forever; Update changed it to %q", m.CID)
	}
	if m.Created != "2026-01-01" {
		t.Errorf("created must survive an update, got %q", m.Created)
	}
	if m.WrittenBy != "v0.3.0" {
		t.Errorf("written_by should name the build that rewrote it, got %q", m.WrittenBy)
	}
	if m.Label != "relabelled" || m.Mode != ModeFrozen {
		t.Errorf("policy fields are the caller's to change: %+v", m)
	}

	// Renaming in place is refused: every presence record names the old id.
	if err := Update(dir, Marker{ID: "something-else"}); err == nil {
		t.Error("Update must refuse to rename a target in place")
	}
	// Update on an unmarked medium is not a way to create one.
	if err := Update(t.TempDir(), Marker{ID: "x"}); err == nil {
		t.Error("Update must not create a marker where there is none")
	}
}

// A marker outlives the binary that wrote it. These files sit on drives for
// years and get read by whatever version is to hand — which, for a tool whose
// premise is surviving an outage, may be much older than the one that wrote
// them. A NEWER schema is refused rather than read with old semantics, because
// the fields here decide what may be deleted.
func TestANewerSchemaIsRefusedNotGuessedAt(t *testing.T) {
	dir := write(t, "schema_version: 99\ncid: 01JQ8ZM4P8QRST5UVWXYZ0124\nid: t\nwritten_by: v9.9.9\n")
	_, err := Read(dir)
	if err == nil {
		t.Fatal("a marker from a newer schema must be refused")
	}
	if !strings.Contains(err.Error(), "99") || !strings.Contains(err.Error(), "v9.9.9") {
		t.Errorf("the refusal should name the schema and the build that wrote it: %v", err)
	}
	// And it must be refused for WRITES too, not merely reported.
	if _, err := Require(dir); err == nil {
		t.Error("a medium whose marker cannot be understood must not be written to")
	}
}

// A marker written before the field existed is valid and keeps working. Older
// files are read; newer ones are refused. The asymmetry is the point.
func TestAMarkerWithNoSchemaVersionIsSchemaOne(t *testing.T) {
	m, err := Read(write(t, "cid: 01JQ8ZM4P8QRST5UVWXYZ0124\nid: t\n"))
	if err != nil {
		t.Fatalf("a marker predating schema_version must still be read: %v", err)
	}
	if m.SchemaVersion != 1 {
		t.Errorf("an absent schema_version means 1, got %d", m.SchemaVersion)
	}
}
