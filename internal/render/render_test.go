package render

import (
	"bytes"
	"strings"
	"testing"

	"github.com/gostega/code-pantry/internal/ledger"
	"github.com/gostega/code-pantry/internal/model"
)

func row(name string, r model.Recoverability, size int64, copies ...ledger.Presence) ledger.Row {
	it := model.Item{Name: name, Recoverability: r}
	it.Normalise()
	for i := range copies {
		copies[i].SizeBytes = size
	}
	return ledger.Row{Item: it, Copies: copies}
}

func TestBytes(t *testing.T) {
	for in, want := range map[int64]string{
		0: "0 B", 512: "512 B", 1024: "1.0 KiB", 1536: "1.5 KiB",
		20 * 1024: "20 KiB", 1_500_000_000: "1.4 GiB",
	} {
		if got := Bytes(in); got != want {
			t.Errorf("Bytes(%d) = %q, want %q", in, got, want)
		}
	}
}

func TestStatusLeadsWithUnknownRecoverability(t *testing.T) {
	rows := []ledger.Row{
		row("mystery.iso", model.RecoverabilityUnknown, 4_700_000_000,
			ledger.Presence{TargetID: "local", TargetOnline: true}),
		row("docs.tgz", model.FullyRecoverable, 12_000_000,
			ledger.Presence{TargetID: "local", TargetOnline: true}),
	}
	var b bytes.Buffer
	Status(&b, rows, ledger.Summarise(rows), nil, 3)
	out := b.String()

	if !strings.Contains(out, "unknown recoverability") {
		t.Error("the headline must name unknown recoverability")
	}
	// It must come before the item table, or it is not a headline.
	if strings.Index(out, "unknown recoverability") > strings.Index(out, "ACTION") {
		t.Error("the unknown-recoverability figure must appear above the item list")
	}
	if !strings.Contains(out, "INVESTIGATE") {
		t.Error("an unknown item must be actioned INVESTIGATE, never DISPOSABLE")
	}
	if strings.Contains(out, "ledger generation 3") == false {
		t.Error("status should report the ledger generation")
	}
}

func TestStatusOrdersByWhatYouWouldLose(t *testing.T) {
	rows := []ledger.Row{
		row("cheap", model.FullyRecoverable, 1, ledger.Presence{TargetID: "l", TargetOnline: true}),
		row("precious", model.NotRecoverable, 1, ledger.Presence{TargetID: "l", TargetOnline: true}),
		row("mystery", model.RecoverabilityUnknown, 1, ledger.Presence{TargetID: "l", TargetOnline: true}),
	}
	var b bytes.Buffer
	Status(&b, rows, ledger.Summarise(rows), nil, 1)
	out := b.String()
	pi, mi, ci := strings.Index(out, "precious"), strings.Index(out, "mystery"), strings.Index(out, "cheap")
	if !(pi < mi && mi < ci) {
		t.Errorf("order should be irreplaceable, then unknown, then disposable; got precious=%d mystery=%d cheap=%d", pi, mi, ci)
	}
}

func TestOfflineCopyReadsAsHeldNotLost(t *testing.T) {
	// AGENTS.md principle 3 — the distinction the whole media model rests on.
	r := row("proxmox.iso", model.NotRecoverable, 1_500_000_000,
		ledger.Presence{TargetID: "portable-hdd-1", TargetOnline: false})
	var b bytes.Buffer
	Status(&b, []ledger.Row{r}, ledger.Summarise([]ledger.Row{r}), nil, 1)
	out := b.String()
	if !strings.Contains(out, "portable-hdd-1 (elsewhere") {
		t.Errorf("an offline copy must name its medium and say where it is:\n%s", out)
	}
	if strings.Contains(out, "not held anywhere") {
		t.Error("an item on an unplugged drive must not read as missing")
	}
	// AC #4: the summary must separate the two states, not merge them into one
	// "you do not have this" figure.
	if !strings.Contains(out, "present elsewhere") {
		t.Errorf("status should count what is held only on media not attached:\n%s", out)
	}
}

func TestItemWithNoCopyReadsAsWanted(t *testing.T) {
	r := row("never-fetched", model.NotRecoverable, 0)
	var b bytes.Buffer
	Status(&b, []ledger.Row{r}, ledger.Summarise([]ledger.Row{r}), nil, 1)
	out := b.String()
	if !strings.Contains(out, "not held anywhere") {
		t.Error("an item with no copy anywhere must say so plainly")
	}
	if !strings.Contains(out, "wanted, not held") {
		t.Error("the summary must distinguish wanted from lost")
	}
}

func TestDriftReportSaysTheToolWillNotFixIt(t *testing.T) {
	var b bytes.Buffer
	Drift(&b, []model.Drift{{Item: "ventoy", Field: "destination", Old: "source", New: "storage_class"}})
	out := b.String()
	if !strings.Contains(out, "does not rewrite inventory.yaml") {
		t.Error("the drift report must say the tool will not edit the file")
	}
	if !strings.Contains(out, "ventoy") || !strings.Contains(out, "destination") {
		t.Error("the drift report must name the item and field")
	}
}

func TestHTMLIsSelfContained(t *testing.T) {
	// The survival surface. It must open from the drive with no server, no
	// network and no code-pantry binary. Any external reference breaks that.
	rows := []ledger.Row{
		row("proxmox.iso", model.NotRecoverable, 1_500_000_000,
			ledger.Presence{TargetID: "flashusb-a", TargetOnline: false}),
		row("mystery.iso", model.RecoverabilityUnknown, 4_700_000_000,
			ledger.Presence{TargetID: "local", TargetOnline: true}),
	}
	var b bytes.Buffer
	if err := HTML(&b, rows, ledger.Summarise(rows), 7); err != nil {
		t.Fatal(err)
	}
	out := b.String()

	for _, forbidden := range []string{
		"http://", "https://", "src=", "<script", "@import", "url(",
	} {
		if strings.Contains(out, forbidden) {
			t.Errorf("the static index must not contain %q — it has to work with no network", forbidden)
		}
	}
	for _, want := range []string{
		"proxmox.iso", "mystery.iso", "PROTECT", "INVESTIGATE",
		"unknown recoverability", "flashusb-a (elsewhere",
		"no internet connection",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the static index is missing %q", want)
		}
	}
}

func TestHTMLNamesTheBuildThatWroteIt(t *testing.T) {
	// house conventions §1. The static index is read off a drive with nothing
	// else plugged in, so the page itself is the only place the build can be
	// named — there is no chrome, no terminal and no binary to ask.
	SetVersion("v0.2.0-rc1")
	t.Cleanup(func() { Version = "dev" })

	rows := []ledger.Row{
		row("proxmox.iso", model.NotRecoverable, 1_500_000_000,
			ledger.Presence{TargetID: "local", TargetOnline: true}),
	}
	var b bytes.Buffer
	if err := HTML(&b, rows, ledger.Summarise(rows), 3); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "code-pantry v0.2.0-rc1") {
		t.Error("the static index does not say which build wrote it")
	}
}

func TestHTMLEscapesItemNames(t *testing.T) {
	// Item names can come from filenames on removable media, which is untrusted
	// input (ADR-0004).
	r := row(`<script>alert(1)</script>`, model.RecoverabilityUnknown, 1,
		ledger.Presence{TargetID: "l", TargetOnline: true})
	var b bytes.Buffer
	if err := HTML(&b, []ledger.Row{r}, ledger.Summarise([]ledger.Row{r}), 1); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(b.String(), "<script>alert") {
		t.Error("item names must be escaped in the static index")
	}
}

func TestDiscoveriesSaysProposalsNotDecisions(t *testing.T) {
	var b bytes.Buffer
	Discoveries(&b, []DiscoveryView{{
		RelPath: "critical-assets/mystery.iso", SizeBytes: 4_700_000_000,
		DetectedKind: model.KindISO, SuggestedClass: model.ClassCritical,
		SuggestedRec: model.NotRecoverable,
	}})
	out := b.String()
	if !strings.Contains(out, "proposals, not decisions") {
		t.Error("the discovery report must not present suggestions as decisions")
	}
	if !strings.Contains(out, "unknown commitments of disk space") {
		t.Error("Q7's framing should be what the report leads with")
	}
}

func TestIgnoredDiscoveriesAreCountedNotListed(t *testing.T) {
	var b bytes.Buffer
	Discoveries(&b, []DiscoveryView{
		{RelPath: "a.iso", SizeBytes: 100, DetectedKind: model.KindISO},
		{RelPath: "tmp/scratch.img", SizeBytes: 900, Ignored: true},
	})
	out := b.String()
	if strings.Contains(out, "scratch.img") {
		t.Error("an ignored file must not be listed — that is what ignoring means")
	}
	if !strings.Contains(out, "1 further item") {
		t.Error("but it must still be counted, so nothing is silently forgotten")
	}
}

// TASK-28 AC #14: the devices printout carries its bands in distinct
// characters with no colour at all, so it survives a pipe, a dumb terminal
// and a monochrome console unchanged.
func TestDevicesPrintsBandsAsCharacters(t *testing.T) {
	var b strings.Builder
	Devices(&b, []DeviceRow{
		{
			ID: "linux-2tb", Policy: "archive / fill / hard", Online: true,
			CapacityBytes: 100 << 30, FreeBytes: 40 << 30, Measured: "2026-09-01",
			ProtectBytes: 20 << 30, ProtectItems: 4,
			WaitingBytes: 10 << 30, WaitingItems: 3, NeverReviewed: 2,
			OutsideBytes: 30 << 30,
			SoleItems:    1, SoleBytes: 5 << 30,
		},
		{
			ID: "flashusb-a", Online: false, LastSeen: "2026-08-11",
			CapacityBytes: 100 << 30, FreeBytes: 90 << 30, Measured: "2026-08-11",
		},
		{ID: "never-seen", Online: false},
	})
	out := b.String()

	for _, want := range []string{"█", "▓", "▒", "·", "waiting on you", "← 2 never reviewed",
		"outside the pantry", "1 item here exists on no other medium",
		"figures are last-known (2026-08-11), not current",
		"never measured — attach it once to learn its shape"} {
		if !strings.Contains(out, want) {
			t.Errorf("devices output should carry %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "\x1b[") {
		t.Error("the printed form must carry no colour escapes at all")
	}
}
