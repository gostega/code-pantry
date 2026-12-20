package model

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// The five recoverability values are a public interface. app-install's
// helpers/record-app.sh validates against them BY NAME and stages artifacts
// into this pantry accordingly. If this test fails, a tool already in the field
// is broken — fix the rename, do not update the test.
func TestRecoverabilityNamesAreTheAppInstallContract(t *testing.T) {
	contract := []string{
		"fully_recoverable_offline",
		"recoverable_with_cached_toolchain",
		"source_available_but_not_verified",
		"not_recoverable_offline",
		"unknown",
	}
	if len(Recoverabilities) != len(contract) {
		t.Fatalf("expected exactly %d recoverability classes, got %d", len(contract), len(Recoverabilities))
	}
	for i, want := range contract {
		if string(Recoverabilities[i]) != want {
			t.Errorf("recoverability[%d] = %q, want %q", i, Recoverabilities[i], want)
		}
	}
}

// Same contract, checked against an external script that validates the
// values by name, so drift on either side is caught. Set
// CODE_PANTRY_RECORD_APP_SCRIPT to its path to run this; skipped otherwise,
// which is the case in CI.
func TestRecoverabilityMatchesTheRecordAppScript(t *testing.T) {
	path := os.Getenv("CODE_PANTRY_RECORD_APP_SCRIPT")
	if path == "" {
		t.Skip("CODE_PANTRY_RECORD_APP_SCRIPT not set")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("CODE_PANTRY_RECORD_APP_SCRIPT=%s: %v", path, err)
	}
	script := string(b)
	for _, r := range Recoverabilities {
		if !strings.Contains(script, string(r)) {
			t.Errorf("record-app.sh does not accept %q — the contract has drifted", r)
		}
	}
}

func TestDisposabilityOrdering(t *testing.T) {
	// fully recoverable goes first; not_recoverable goes last; unknown is NOT
	// treated as disposable — the rule is "investigate before relying on it".
	if FullyRecoverable.Disposability() >= NotRecoverable.Disposability() {
		t.Error("fully_recoverable_offline must be more disposable than not_recoverable_offline")
	}
	if RecoverabilityUnknown.Disposability() <= SourceNotVerified.Disposability() {
		t.Error("unknown must not sort as more disposable than a verified-source item")
	}
	if RecoverabilityUnknown.Disposability() >= NotRecoverable.Disposability() {
		t.Error("unknown must still rank ahead of a known-irreplaceable item")
	}
	if !NotRecoverable.Protected() || RecoverabilityUnknown.Protected() {
		t.Error("only not_recoverable_offline is Protected")
	}
}

func TestDeriveStorageClassMirrorsAppInstall(t *testing.T) {
	// record-app.sh: dest=assets; [[ $recover == not_recoverable_offline ]] && dest=critical_assets
	if got := DeriveStorageClass(NotRecoverable, KindISO); got != ClassCritical {
		t.Errorf("not_recoverable_offline must derive critical_assets, got %q", got)
	}
	if got := DeriveStorageClass(FullyRecoverable, KindRelease); got != ClassAssets {
		t.Errorf("a rebuildable release belongs in assets, got %q", got)
	}
	if got := DeriveStorageClass(SourceNotVerified, KindSource); got != ClassSource {
		t.Errorf("a source repo belongs in source, got %q", got)
	}
}

func TestCriticalClassDirUsesHyphenButYAMLKeepsUnderscore(t *testing.T) {
	// app-install writes destination: critical_assets into its manifests, while
	// the directory tree uses critical-assets. Both must stay true.
	if ClassCritical != "critical_assets" {
		t.Errorf("YAML value must stay critical_assets for app-install compatibility, got %q", ClassCritical)
	}
	if ClassCritical.Dir() != "critical-assets" {
		t.Errorf("directory must be critical-assets, got %q", ClassCritical.Dir())
	}
}

func TestDeferredDriversAreLegalButNotImplemented(t *testing.T) {
	// ADR-0005: naming a deferred driver is a roadmap entry, not a typo. It
	// must validate, and it must report as unimplemented.
	for _, d := range []Driver{DriverOCI, DriverAPT, DriverPip, DriverGo} {
		if err := d.Valid(); err != nil {
			t.Errorf("driver %q must be a legal schema value: %v", d, err)
		}
		if d.Implemented() {
			t.Errorf("driver %q is not implemented in this build but claims to be", d)
		}
	}
	for _, d := range []Driver{DriverGit, DriverRaw} {
		if !d.Implemented() {
			t.Errorf("M1 must implement driver %q", d)
		}
	}
	if err := Driver("gti").Valid(); err == nil {
		t.Error("an actual typo must be rejected, not treated as deferred")
	}
}

func TestNormaliseFillsBlanksWithoutOverridingChoices(t *testing.T) {
	it := &Item{Name: "ventoy", Source: Source{URL: "https://github.com/ventoy/Ventoy.git"}}
	it.Normalise()
	if it.Driver != DriverGit || it.Kind != KindSource {
		t.Errorf("a .git URL should infer source/git, got %s/%s", it.Kind, it.Driver)
	}
	if it.CID == "" {
		t.Error("Normalise must mint a cid")
	}
	if it.Recoverability != RecoverabilityUnknown {
		t.Errorf("a blank recoverability must become unknown, not be guessed: got %q", it.Recoverability)
	}
	if it.Classification != Managed {
		t.Errorf("an item from inventory.yaml is managed, got %q", it.Classification)
	}

	// An explicit choice always wins, because a human may have a reason the
	// tool cannot see.
	chosen := &Item{
		Name: "ventoy-tarball", Kind: KindRelease, Driver: DriverRaw,
		Recoverability: NotRecoverable, StorageClass: ClassAssets,
	}
	chosen.Normalise()
	if chosen.StorageClass != ClassAssets {
		t.Errorf("an explicit storage_class must survive Normalise, got %q", chosen.StorageClass)
	}
}

func TestNormaliseIsIdempotent(t *testing.T) {
	it := &Item{Name: "x", Source: Source{URL: "https://example.com/x.git"}}
	it.Normalise()
	first := fmt.Sprintf("%+v", *it)
	firstCID := it.CID
	it.Normalise()
	if it.CID != firstCID {
		t.Error("Normalise must not remint a cid — ADR-0008 says a cid is forever")
	}
	if got := fmt.Sprintf("%+v", *it); got != first {
		t.Errorf("Normalise must be idempotent:\n first: %s\nsecond: %s", first, got)
	}
}

func TestValidateReportsEveryProblemAtOnce(t *testing.T) {
	it := &Item{Name: "", Kind: "nonsense", Driver: "nonsense", Recoverability: "nope"}
	err := it.Validate()
	if err == nil {
		t.Fatal("expected validation to fail")
	}
	for _, want := range []string{"name is required", "kind", "driver", "recoverability"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error should mention %q, got: %v", want, err)
		}
	}
}

func TestRelPath(t *testing.T) {
	git := &Item{Name: "ventoy", Group: "infra/boot-media", StorageClass: ClassSource, Driver: DriverGit}
	if got := git.RelPath(); got != "source/infra/boot-media/ventoy.git" {
		t.Errorf("git mirror path = %q", got)
	}
	iso := &Item{Name: "proxmox-ve-iso", StorageClass: ClassCritical, Driver: DriverRaw}
	if got := iso.RelPath(); got != "critical-assets/proxmox-ve-iso" {
		t.Errorf("critical asset path = %q", got)
	}
}

// A cid must never be regenerated. The cheapest way to keep that true is to
// make sure nothing in the package writes to Item.CID except Normalise's
// blank-fill, so grep for it.
func TestNothingReassignsAnExistingCID(t *testing.T) {
	out, err := exec.Command("grep", "-rn", `\.CID = `, ".").Output()
	if err != nil && len(out) == 0 {
		return // no matches at all
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line == "" || strings.Contains(line, "_test.go") {
			continue
		}
		if !strings.Contains(line, "item.go") {
			t.Errorf("cid assigned outside item.go, which risks breaking ADR-0008: %s", line)
		}
	}
}
