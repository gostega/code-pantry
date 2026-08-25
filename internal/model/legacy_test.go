package model

import "testing"

func TestOldRebuildStatusValuesTranslate(t *testing.T) {
	// The rebuild_status → recoverability rename. The maintainer's curated
	// inventory.yaml still carries theoretically_buildable, so this is not
	// hypothetical.
	for old, want := range map[string]Recoverability{
		"buildable_from_cached_source":     FullyRecoverable,
		"buildable_if_toolchain_available": RecoverableWithToolchain,
		"theoretically_buildable":          SourceNotVerified,
		"cannot_build_locally":             NotRecoverable,
	} {
		it := &Item{Name: "x", Recoverability: Recoverability(old)}
		drift := it.Normalise()
		if it.Recoverability != want {
			t.Errorf("%q → %q, want %q", old, it.Recoverability, want)
		}
		if err := it.Recoverability.Valid(); err != nil {
			t.Errorf("%q translated to something invalid: %v", old, err)
		}
		if len(drift) == 0 {
			t.Errorf("%q translated silently — drift must be reported", old)
		}
	}
}

func TestLegacyKindAndClassBecomeKindAndDriver(t *testing.T) {
	repo := &Item{Name: "ventoy", Kind: "source_repo", Legacy: LegacyFields{
		Destination: "source", URL: "https://github.com/ventoy/Ventoy.git",
	}}
	repo.Normalise()
	if repo.Kind != KindSource || repo.Driver != DriverGit {
		t.Errorf("source_repo → %s/%s, want source/git", repo.Kind, repo.Driver)
	}
	if repo.StorageClass != ClassSource {
		t.Errorf("destination: source → %q", repo.StorageClass)
	}
	if repo.Source.URL == "" {
		t.Error("a top-level url must fold into source.url")
	}

	iso := &Item{Name: "livecd", Kind: "asset", Legacy: LegacyFields{Class: "iso", Destination: "assets"}}
	iso.Normalise()
	if iso.Kind != KindISO || iso.Driver != DriverRaw {
		t.Errorf("class: iso → %s/%s, want iso/raw", iso.Kind, iso.Driver)
	}

	img := &Item{Name: "mirror", Kind: "asset", Legacy: LegacyFields{
		Class: "docker_image", Image: "ghcr.io/netbootxyz/netbootxyz:latest",
	}}
	img.Normalise()
	if img.Kind != KindImageSet || img.Driver != DriverOCI {
		t.Errorf("class: docker_image → %s/%s, want image-set/oci", img.Kind, img.Driver)
	}
	if img.Driver.Implemented() {
		t.Error("oci is deferred and must not claim to be implemented")
	}
}

func TestModernFieldsBeatLegacyOnes(t *testing.T) {
	// If a curator wrote both, they meant the modern one.
	it := &Item{
		Name: "x", StorageClass: ClassCritical, Kind: KindRelease, Driver: DriverRaw,
		Source: Source{URL: "https://new"},
		Legacy: LegacyFields{Destination: "assets", Class: "iso", URL: "https://old"},
	}
	it.Normalise()
	if it.StorageClass != ClassCritical {
		t.Errorf("modern storage_class lost to legacy destination: %q", it.StorageClass)
	}
	if it.Kind != KindRelease {
		t.Errorf("modern kind lost to legacy class: %q", it.Kind)
	}
	if it.Source.URL != "https://new" {
		t.Errorf("modern source.url lost: %q", it.Source.URL)
	}
}

func TestLegacyReasonBecomesNotes(t *testing.T) {
	it := &Item{Name: "x", Legacy: LegacyFields{Reason: "needed to bootstrap"}}
	it.Normalise()
	if it.Notes != "needed to bootstrap" {
		t.Errorf("legacy reason should fold into notes, got %q", it.Notes)
	}
}
