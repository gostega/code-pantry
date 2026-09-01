package config

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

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
	//
	// This is the single-pantry shorthand, and after Select it also holds the
	// ACTIVE pantry's base, so everything downstream keeps reading one field.
	Base string `yaml:"base,omitempty"`

	// Pantries names more than one shelf. The maintainer said yes to multiple pantries
	// on 2026-08-30, which makes this a feature rather than something merely
	// left unforeclosed: profiles have to exist in the model from the start,
	// because retrofitting them around a single implied pantry means changing
	// every path that assumed there was only ever one.
	Pantries map[string]PantryConfig `yaml:"pantries,omitempty"`

	// DefaultPantry is which of them is used when no -pantry is given.
	DefaultPantry string `yaml:"default_pantry,omitempty"`

	Audit     AuditSettings     `yaml:"audit"`
	Placement PlacementSettings `yaml:"placement"`
	Scan      ScanSettings      `yaml:"scan"`
	Review    ReviewSettings    `yaml:"review"`

	// active is the name of the pantry Select chose. Empty means the
	// single-pantry shorthand was used and there is no name to report.
	active string `yaml:"-"`
}

// PantryConfig is one named shelf.
type PantryConfig struct {
	// Base is the pantry root.
	Base string `yaml:"base"`

	// Label is for a human reading the file or the status output — "the 2TB
	// internal", "the go-bag drive". Never used as identity: that is the base
	// path here, and the medium's own marker file out on the media (ADR-0004).
	Label string `yaml:"label,omitempty"`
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

// ReviewSettings tunes the promote loop (ADR-0003's reviewing half).
type ReviewSettings struct {
	// SnoozeDays is how long "not now" lasts. It is a period, not a policy:
	// however long it is, a snooze never marks anything ignored.
	SnoozeDays int `yaml:"snooze_days"`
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
		Review: ReviewSettings{SnoozeDays: 30},
	}
}

func (s *Settings) applyDefaults() {
	d := Defaults()
	// Only the single-pantry shorthand gets a default base. A file that names
	// pantries has said where its shelves are, and quietly adding an unnamed
	// fourth one at /mnt/data would be a pantry nobody configured.
	if s.Base == "" && len(s.Pantries) == 0 {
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
	if s.Review.SnoozeDays == 0 {
		s.Review.SnoozeDays = d.Review.SnoozeDays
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
	// base: and pantries: are two ways to say the same thing, and a file
	// carrying both leaves "which shelf am I writing to?" as a precedence
	// puzzle. Refusing is cheap; guessing wrong writes terabytes somewhere
	// surprising.
	if len(s.Pantries) > 0 && s.Base != "" {
		return fmt.Errorf("settings has both base: and pantries: — use one. " +
			"base: is the single-pantry shorthand; move it under pantries: to name it")
	}
	for name, pc := range s.Pantries {
		if name == "" {
			return fmt.Errorf("a pantry under pantries: has no name")
		}
		if pc.Base == "" {
			return fmt.Errorf("pantry %q has no base", name)
		}
	}
	if s.DefaultPantry != "" {
		if _, ok := s.Pantries[s.DefaultPantry]; !ok {
			return fmt.Errorf("default_pantry %q is not one of %s",
				s.DefaultPantry, strings.Join(s.PantryNames(), ", "))
		}
	}
	return nil
}

// PantryNames lists the configured pantries in a stable order, for messages a
// human is meant to act on.
func (s Settings) PantryNames() []string {
	out := make([]string, 0, len(s.Pantries))
	for k := range s.Pantries {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ActivePantry is the name Select chose, or "" when the single-pantry
// shorthand is in play and there is no name to report.
func (s Settings) ActivePantry() string { return s.active }

// Select resolves which pantry this run works against and folds its base into
// Base, so every caller downstream keeps reading one field.
//
// want is the -pantry flag, empty when not given. Order: the flag, then
// default_pantry, then — if there is exactly one — that one. A file with
// several pantries and no default is not guessed at: picking alphabetically
// would mean the shelf you write to changes when you add one.
func (s Settings) Select(want string) (Settings, error) {
	if len(s.Pantries) == 0 {
		if want != "" {
			return s, fmt.Errorf("no pantries are configured, so there is no %q to select", want)
		}
		return s, nil
	}
	name := want
	if name == "" {
		name = s.DefaultPantry
	}
	if name == "" {
		if len(s.Pantries) == 1 {
			name = s.PantryNames()[0]
		} else {
			return s, fmt.Errorf("several pantries are configured (%s) and none is the default: "+
				"pass -pantry <name> or set default_pantry",
				strings.Join(s.PantryNames(), ", "))
		}
	}
	pc, ok := s.Pantries[name]
	if !ok {
		return s, fmt.Errorf("no pantry named %q; configured: %s",
			name, strings.Join(s.PantryNames(), ", "))
	}
	s.Base = pc.Base
	s.active = name
	return s, nil
}

// ConfigEnv is the environment variable that names a settings file.
const ConfigEnv = "CODE_PANTRY_CONFIG"

// Source says which rung of the resolution ladder chose the settings path. It
// is reported by `status`, because "which config file is actually in play" is
// the question behind most of an afternoon lost to a setting that appeared not
// to take effect.
type Source string

const (
	SourceFlag     Source = "-config flag"
	SourceEnv      Source = ConfigEnv
	SourceXDG      Source = "XDG config directory"
	SourceDefaults Source = "built-in defaults"
)

// ResolveSettingsPath picks the settings file for this run:
//
//	-config flag  →  $CODE_PANTRY_CONFIG  →  $XDG_CONFIG_HOME/code-pantry/settings.yaml
//
// The returned path is where settings WOULD be read from; it need not exist.
// A missing file at any rung is a normal state — the tool has to work before
// anyone has configured it — so the ladder is about precedence, not presence,
// and it does not fall through to the next rung just because a file is absent.
// Falling through would mean an explicit -config pointing at a typo silently
// picking up somebody else's settings.
//
// It never returns an error: with no HOME and no XDG variable there is simply
// nowhere a config could live, which is SourceDefaults rather than a failure.
func ResolveSettingsPath(flagPath string) (string, Source) {
	if flagPath != "" {
		return flagPath, SourceFlag
	}
	if env := os.Getenv(ConfigEnv); env != "" {
		return env, SourceEnv
	}
	if dir := xdgConfigHome(); dir != "" {
		return filepath.Join(dir, "code-pantry", "settings.yaml"), SourceXDG
	}
	return "", SourceDefaults
}

// xdgConfigHome follows the basedir spec: $XDG_CONFIG_HOME when set to an
// absolute path, else $HOME/.config. A relative XDG_CONFIG_HOME is invalid per
// the spec and is ignored rather than resolved against the working directory,
// which would make the config in play depend on where you happened to cd.
func xdgConfigHome() string {
	if v := os.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(v) {
		return v
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".config")
	}
	return ""
}

// LoadSettings reads settings.yaml, falling back to defaults when it does not
// exist. A missing settings file is a normal state, not an error — the tool has
// to work before anyone has configured it.
func LoadSettings(path string) (Settings, error) {
	s := Settings{}
	if path == "" {
		return Defaults(), nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Defaults(), nil
		}
		return s, err
	}
	dec := yaml.NewDecoder(strings.NewReader(string(b)))
	dec.KnownFields(true)
	if err := dec.Decode(&s); err != nil {
		return s, fmt.Errorf("%s: %w", path, err)
	}
	s.applyDefaults()
	if err := s.Validate(); err != nil {
		return s, fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

// WriteSettings creates a settings file at path, with the directories above it.
//
// This is the one file the tool DOES write — unlike inventory.yaml, which
// ADR-0003 keeps it out of. Settings are preferences about behaviour, not a
// decision record with reasons in it, so nothing is lost by a tool that
// rewrites them. It refuses to overwrite: a settings file may have been
// hand-edited, and `init` run twice must not be how you discover that.
func WriteSettings(path string, s Settings) error {
	if path == "" {
		return fmt.Errorf("no settings path to write to")
	}
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("%s already exists — edit it, or pass -config to write elsewhere", path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	body, err := yaml.Marshal(s)
	if err != nil {
		return err
	}
	header := "# code-pantry settings — how the tool behaves.\n" +
		"#\n" +
		"# This is NOT inventory.yaml. That file is your decision record and the\n" +
		"# tool never writes it (docs/adr/0003). This one is preferences, and the\n" +
		"# tool may rewrite it.\n" +
		"#\n" +
		"# The ledger is not listed here and cannot be moved: it lives at\n" +
		"# <base>/manifests so that whoever is holding the disk can read it\n" +
		"# without this file, or this machine (docs/adr/0002).\n" +
		"#\n" +
		"# Several shelves? Replace base: with:\n" +
		"#\n" +
		"#   default_pantry: home\n" +
		"#   pantries:\n" +
		"#     home:   { base: /mnt/data/code-pantry, label: \"the 2TB internal\" }\n" +
		"#     go-bag: { base: /media/user/UNTITLED/code-pantry }\n" +
		"\n"
	return os.WriteFile(path, append([]byte(header), body...), 0o644)
}
