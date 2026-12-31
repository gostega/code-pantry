package rule

import (
	"strings"
	"testing"
)

// fake is an item with the fields a rule may ask about.
type fake struct {
	rec, boot, kind, class, name, group, prio string
	labels                                    []string
	size                                      int64
	hasSize                                   bool
}

var recRank = map[string]int{
	"fully_recoverable_offline":         0,
	"recoverable_with_cached_toolchain": 1,
	"source_available_but_not_verified": 2,
	"unknown":                           3,
	"not_recoverable_offline":           4,
}
var bootRank = map[string]int{"optional": 0, "useful": 1, "essential": 2}

func (f fake) Field(n string) (Value, bool) {
	switch n {
	case "recoverability":
		return Ranked(f.rec, recRank[f.rec]), true
	case "bootstrap_role":
		return Ranked(f.boot, bootRank[f.boot]), true
	case "kind":
		return String(f.kind), true
	case "class", "storage_class":
		return String(f.class), true
	case "name":
		return String(f.name), true
	case "group":
		return String(f.group), true
	case "priority":
		return String(f.prio), true
	case "labels":
		return Set(f.labels), true
	case "size":
		if !f.hasSize {
			return Value{}, false
		}
		return Number(f.size), true
	}
	return Value{}, false
}

func mustParse(t *testing.T, src string) Rule {
	t.Helper()
	r, err := Parse(src)
	if err != nil {
		t.Fatalf("Parse(%q): %v", src, err)
	}
	return r
}

// AC #1, in the form spec.md §5 actually prints it.
func TestTheSpecExampleRule(t *testing.T) {
	r := mustParse(t, "recoverability == not_recoverable_offline && size < 5G")

	iso := fake{rec: "not_recoverable_offline", size: 4 << 30, hasSize: true}
	if !r.Match(iso) {
		t.Error("a 4G irreplaceable item should match")
	}
	big := fake{rec: "not_recoverable_offline", size: 6 << 30, hasSize: true}
	if r.Match(big) {
		t.Error("a 6G item is over the limit")
	}
	cheap := fake{rec: "fully_recoverable_offline", size: 1 << 30, hasSize: true}
	if r.Match(cheap) {
		t.Error("recoverability does not match")
	}
}

func TestComparisonsOnEveryDocumentedField(t *testing.T) {
	f := fake{
		rec: "source_available_but_not_verified", boot: "essential",
		kind: "iso", class: "critical_assets", name: "proxmox", group: "hypervisors",
		prio: "high", labels: []string{"bootstrap", "critical-doc"},
		size: 2 << 30, hasSize: true,
	}
	yes := []string{
		`kind == iso`,
		`kind != model`,
		`class == critical_assets`,
		`storage_class == critical_assets`,
		`bootstrap_role == essential`,
		`name == proxmox`,
		`group == hypervisors`,
		`priority == high`,
		`size > 1G`,
		`size >= 2G`,
		`size <= 2G`,
		`labels == bootstrap`,
		`"critical-doc" in labels`,
		`recoverability >= source_available_but_not_verified`,
		`bootstrap_role > useful`,
		`kind == iso && size < 5G`,
		`kind == model || kind == iso`,
		`(kind == model || kind == iso) && bootstrap_role == essential`,
		`!(kind == model)`,
	}
	for _, src := range yes {
		if !mustParse(t, src).Match(f) {
			t.Errorf("%q should match", src)
		}
	}
	no := []string{
		`kind == model`,
		`size > 5G`,
		`"nope" in labels`,
		`recoverability > source_available_but_not_verified`,
		`bootstrap_role < useful`,
		`kind == iso && size > 5G`,
	}
	for _, src := range no {
		if mustParse(t, src).Match(f) {
			t.Errorf("%q should not match", src)
		}
	}
}

// Ranked scales compare by rank, not by spelling. "not_recoverable_offline"
// sorts before "unknown" alphabetically and after it by severity, and severity
// is the only ordering anyone means.
func TestRankedScalesCompareBySeverityNotAlphabetically(t *testing.T) {
	r := mustParse(t, "recoverability > unknown")
	if !r.Match(fake{rec: "not_recoverable_offline"}) {
		t.Error("not_recoverable_offline is worse than unknown")
	}
	if r.Match(fake{rec: "fully_recoverable_offline"}) {
		t.Error("fully_recoverable_offline is not worse than unknown")
	}
}

// AC #2. The failure this guards against is specific and nasty: a rule that
// silently matches nothing leaves a medium looking configured and discovered
// empty on the day it was needed.
func TestUnparseableRulesFailLoudly(t *testing.T) {
	bad := map[string]string{
		"recoverability = not_recoverable_offline": "==",
		"recoverabilty == unknown":                 "unknown field",
		"size <":                                   "",
		"size < 5G &&":                             "",
		"(size < 5G":                               "parenthesis",
		"size < 5G)":                               "unexpected",
		"&& kind == iso":                           "",
		"kind":                                     "comparison",
		"kind iso":                                 "comparison",
		`"bootstrap"`:                              "field ==",
		`"bootstrap" in nonsense`:                  "unknown field",
		"recoverability == nonsense":               "not a valid recoverability",
		"bootstrap_role == vital":                  "not a valid bootstrap_role",
		`kind == isoo || name == "notes.txt"`:      "not a valid kind",
		"kind != isoo":                             "not a valid kind",
		`"isoo" in kind`:                           "not a valid kind",
		"class == critical-assets":                 "not a valid class",
		"storage_class == asset":                   "not a valid storage_class",
		`"nonsense" in recoverability`:             "not a valid recoverability",
		"recoverability == 0":                      "not a valid recoverability",
		"kind == 5":                                "not a valid kind",
		"size < bigg":                              "compared with a number",
		`size < "5G"`:                              "compared with a number",
		"size < 5Q":                                "",
		"kind == iso & size < 5G":                  "",
		`kind == "unterminated`:                    "unterminated",
	}
	for src, wantIn := range bad {
		r, err := Parse(src)
		if err == nil {
			t.Errorf("Parse(%q) should have failed, got rule matching=%v", src, r.Match(fake{}))
			continue
		}
		if wantIn != "" && !strings.Contains(err.Error(), wantIn) {
			t.Errorf("Parse(%q) error %q should mention %q", src, err, wantIn)
		}
		// The error must quote the rule, or nobody can find which marker to fix.
		if !strings.Contains(err.Error(), src) && !strings.Contains(err.Error(), "where") {
			t.Errorf("Parse(%q) error should name the rule: %v", src, err)
		}
	}
}

// An empty where is no rule at all, which is different from a rule matching
// nothing — the target simply has no rule-based policy.
func TestEmptyRuleIsEmptyNotFalse(t *testing.T) {
	r, err := Parse("")
	if err != nil {
		t.Fatal(err)
	}
	if !r.Empty() {
		t.Error("an empty where should be Empty()")
	}
	if r.Match(fake{}) {
		t.Error("an empty rule matches nothing when asked directly")
	}
	if !mustParse(t, "kind == iso").Empty() == false {
		t.Error("a real rule is not empty")
	}
}

// A rule mentioning size against an item whose size is unknown must not match.
// Reporting 0 would make `size < 5G` quietly true for everything the ledger has
// never seen, which on a new pantry is everything.
func TestUnknownSizeDoesNotMatch(t *testing.T) {
	r := mustParse(t, "size < 5G")
	if r.Match(fake{hasSize: false}) {
		t.Error("an item with no known size must not satisfy a size rule")
	}
}

func TestSizeSuffixes(t *testing.T) {
	for _, src := range []string{"size == 1024", "size == 1K", "size == 1KiB", "size == 1 KiB"} {
		if !mustParse(t, src).Match(fake{size: 1024, hasSize: true}) {
			t.Errorf("%q should match 1024 bytes", src)
		}
	}
}

func TestSourceIsReportedBack(t *testing.T) {
	const src = "kind == iso && size < 5G"
	if got := mustParse(t, src).Source(); got != src {
		t.Errorf("Source() = %q, want %q", got, src)
	}
}
