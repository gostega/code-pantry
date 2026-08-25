package config

import (
	"fmt"
	"os"

	"gopkg.in/yaml.v3"
)

// Settings is how the tool should behave, kept deliberately separate from
// inventory.yaml (what matters) — intent about content and preferences about
// behaviour change on different schedules and for different reasons (ADR-0003).
//
// The maintainer asked for this file by name at Q8: "I guess we should start maintaining
// a 'settings.json' too for all this config". YAML rather than JSON so it can
// carry comments, which the rest of the pantry's files rely on heavily.
type Settings struct {
	// Base is the pantry root — the identifiable folder on the disk (Q14).
	Base string `yaml:"base"`

	Audit     AuditSettings     `yaml:"audit"`
	Placement PlacementSettings `yaml:"placement"`
	Scan      ScanSettings      `yaml:"scan"`
}

// AuditSettings controls how hard the tool pushes back on your own
// classifications. ADR-0006.
type AuditSettings struct {
	// Mode is "report" (default) or "downgrade".
	//
	// The default is report because a tool that silently overrides a human's
	// considered judgement stops being trusted. You opt into letting it argue
	// back.
	Mode string `yaml:"mode"`

	// OnUnmetRequirement is "ignore", "register" (default) or "fetch".
	// "fetch" needs drivers and is inert until M5; it is legal now so the
	// preference does not change shape later.
	OnUnmetRequirement string `yaml:"on_unmet_requirement"`
}

// PlacementSettings controls what rides along when an item is placed.
type PlacementSettings struct {
	// IncludeDependencies pulls an item's requirements onto the same target.
	// Default false: placing a thing places that thing.
	IncludeDependencies bool `yaml:"include_dependencies"`
}

// ScanSettings tunes discovery.
type ScanSettings struct {
	// HashLimitBytes skips checksumming files larger than this during a
	// routine scan. 0 means hash everything. Hashing 1.8T on every run is not
	// something anyone will wait for, so the default samples large files and
	// `verify --deep` does the full pass.
	HashLimitBytes int64 `yaml:"hash_limit_bytes"`

	// MinSizeBytes ignores trivia. A pantry is made of large artifacts; a
	// discovery report listing every .gitignore is noise that buries the
	// 4.7 GB file you actually needed to see.
	MinSizeBytes int64 `yaml:"min_size_bytes"`
}

// Defaults returns the settings a fresh install runs with.
func Defaults() Settings {
	return Settings{
		Base: "/mnt/data/code-pantry",
		Audit: AuditSettings{
			Mode:               "report",
			OnUnmetRequirement: "register",
		},
		Placement: PlacementSettings{IncludeDependencies: false},
		Scan: ScanSettings{
			HashLimitBytes: 2 << 30, // 2 GiB
			MinSizeBytes:   4 << 10, // 4 KiB
		},
	}
}

func (s *Settings) applyDefaults() {
	d := Defaults()
	if s.Base == "" {
		s.Base = d.Base
	}
	if s.Audit.Mode == "" {
		s.Audit.Mode = d.Audit.Mode
	}
	if s.Audit.OnUnmetRequirement == "" {
		s.Audit.OnUnmetRequirement = d.Audit.OnUnmetRequirement
	}
	if s.Scan.HashLimitBytes == 0 {
		s.Scan.HashLimitBytes = d.Scan.HashLimitBytes
	}
	if s.Scan.MinSizeBytes == 0 {
		s.Scan.MinSizeBytes = d.Scan.MinSizeBytes
	}
}

func (s *Settings) Validate() error {
	switch s.Audit.Mode {
	case "report", "downgrade":
	default:
		return fmt.Errorf("audit.mode %q must be report or downgrade", s.Audit.Mode)
	}
	switch s.Audit.OnUnmetRequirement {
	case "ignore", "register", "fetch":
	default:
		return fmt.Errorf("audit.on_unmet_requirement %q must be ignore, register or fetch", s.Audit.OnUnmetRequirement)
	}
	return nil
}

// LoadSettings reads settings.yaml, falling back to defaults when it does not
// exist. A missing settings file is a normal state, not an error — the tool has
// to work before anyone has configured it.
func LoadSettings(path string) (Settings, error) {
	s := Settings{}
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Defaults(), nil
		}
		return s, err
	}
	dec := yaml.Unmarshal
	if err := dec(b, &s); err != nil {
		return s, fmt.Errorf("%s: %w", path, err)
	}
	s.applyDefaults()
	if err := s.Validate(); err != nil {
		return s, fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}
