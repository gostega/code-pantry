package tui

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"github.com/gostega/code-pantry/internal/app"
)

const inv = `assets:
  - name: proxmox-iso
    kind: iso
    driver: raw
    storage_class: critical_assets
    recoverability: not_recoverable_offline
    source:
      url: https://example.invalid/proxmox.iso
`

func testPantry(t *testing.T) (*app.Pantry, string) {
	t.Helper()
	base := t.TempDir()
	path := filepath.Join(base, "inv.yaml")
	if err := os.WriteFile(path, []byte(inv), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := app.Open(app.Options{
		Base:          base,
		InventoryPath: path,
		ConfigPath:    filepath.Join(t.TempDir(), "settings.yaml"),
		CreateDirs:    true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close() })
	if _, err := p.Init(); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Reconcile(); err != nil {
		t.Fatal(err)
	}
	return p, base
}

// loaded drives the model to the state it reaches after its initial load, the
// way the runtime would.
func loaded(t *testing.T, p *app.Pantry) Model {
	t.Helper()
	m := New(p, "v0-test")
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m = next.(Model)
	msg := m.reload()()
	next, _ = m.Update(msg)
	m = next.(Model)
	if m.lastErr != nil {
		t.Fatalf("initial load failed: %v", m.lastErr)
	}
	return m
}

// shown is the screen as it is read, without its colours.
func shown(m Model) string { return ansi.Strip(m.View().Content) }

func press(t *testing.T, m Model, keys ...string) Model {
	t.Helper()
	for _, k := range keys {
		var msg tea.KeyPressMsg
		switch k {
		case "enter":
			msg.Code = tea.KeyEnter
		case "esc":
			msg.Code = tea.KeyEscape
		case "backspace":
			msg.Code = tea.KeyBackspace
		case "space":
			msg.Code, msg.Text = tea.KeySpace, " "
		case "down":
			msg.Code = tea.KeyDown
		default:
			msg.Code, msg.Text = []rune(k)[0], k
		}
		next, cmd := m.Update(msg)
		m = next.(Model)
		// Run whatever the keypress started, synchronously, and feed the
		// result back — which is what the runtime does, just not on this
		// goroutine.
		if cmd != nil {
			if out := cmd(); out != nil {
				next, _ = m.Update(out)
				m = next.(Model)
			}
		}
	}
	return m
}

// AC #5. The maintainer asked for this explicitly: "I also would like to execute certain
// things from the TUI." Every action here must actually start real work.
func TestTheTUICanStartRealWork(t *testing.T) {
	p, _ := testPantry(t)
	m := loaded(t, p)

	for _, tc := range []struct{ key, action string }{
		{"s", "scan"},
		{"R", "replicate"},
		{"e", "export"},
	} {
		got := press(t, m, tc.key)
		if got.lastErr != nil {
			t.Errorf("%s (%s) failed: %v", tc.key, tc.action, got.lastErr)
			continue
		}
		if !strings.HasPrefix(got.lastMsg, tc.action+":") {
			t.Errorf("%s should have run %s, got last message %q", tc.key, tc.action, got.lastMsg)
		}
		if got.busy != "" {
			t.Errorf("%s left the model busy after completing: %q", tc.key, got.busy)
		}
	}

	// export in particular must have produced the survival surface.
	if _, err := os.Stat(p.IndexHTML()); err != nil {
		t.Errorf("export from the TUI did not write the static index: %v", err)
	}
}

// AC #6, and the reason ADR-0010 exists. Nothing an action starts may read
// stdin, so a run cannot depend on someone being in front of it.
func TestNoActionReadsStdin(t *testing.T) {
	p, _ := testPantry(t)
	m := loaded(t, p)

	// Take stdin away entirely. Anything that tried to read it would fail or
	// block; the actions must neither.
	old := os.Stdin
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	w.Close() // an immediately-EOF stdin: a read returns, a blocker would spin
	os.Stdin = r
	t.Cleanup(func() { os.Stdin = old; r.Close() })

	done := make(chan Model, 1)
	go func() { done <- press(t, m, "s", "R", "e") }()

	select {
	case got := <-done:
		if got.lastErr != nil {
			t.Errorf("actions must complete with no stdin: %v", got.lastErr)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("an action blocked with stdin closed — this is the failure ADR-0010 forbids")
	}
}

// AC #2. Detection, not a flag: forgetting a flag must never hang a job.
func TestNonInteractiveFallbackPrintsInsteadOfDrawing(t *testing.T) {
	p, _ := testPantry(t)

	if Run(p, "v0-test") != ErrNotInteractive {
		t.Fatal("Run must refuse to draw when there is no terminal, so the caller can fall back")
	}
	var b bytes.Buffer
	if err := Summary(&b, p, "v0-test"); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{"code-pantry", "items", "unreviewed"} {
		if !strings.Contains(out, want) {
			t.Errorf("the printed form should carry %q:\n%s", want, out)
		}
	}
}

// AC #3, at the level that actually matters: the real binary, run the way a
// systemd timer runs it, exits rather than waiting for a keypress.
func TestBareInvocationUnderATimerExits(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "code-pantry")
	build := exec.Command("go", "build", "-o", bin, "../../cmd/code-pantry")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	base, cfg := t.TempDir(), filepath.Join(t.TempDir(), "settings.yaml")

	cmd := exec.Command(bin, "-config", cfg, "-base", base)
	cmd.Stdin = nil // exactly what a timer gives it
	cmd.Env = append(os.Environ(), "HOME="+t.TempDir())

	done := make(chan error, 1)
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { done <- cmd.Wait() }()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("bare invocation failed under a timer: %v\n%s", err, buf.String())
		}
		if !strings.Contains(buf.String(), "code-pantry") {
			t.Errorf("expected the printed summary, got:\n%s", buf.String())
		}
	case <-time.After(30 * time.Second):
		cmd.Process.Kill()
		t.Fatal("bare invocation HUNG with no terminal — the exact failure ADR-0010 forbids")
	}
}

// AC #7. The TUI is a front end to the commands. If it grew its own copy of the
// place or mirror rules it would be a second thing to keep correct, and the one
// that got fixed second.
func TestTheTUIHoldsNoLogicOfItsOwn(t *testing.T) {
	out, _ := exec.Command("grep", "-rn", "-e", "os.Remove", "-e", "os.RemoveAll",
		"-e", "io.Copy", "-e", "os.Create", "-e", "filepath.Walk", ".").Output()
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line == "" || strings.Contains(line, "_test.go") {
			continue
		}
		t.Errorf("the TUI must not move or delete files itself — call internal/app: %s", line)
	}
}

// ADR-0003 and AGENTS.md principle 1, from the surface most likely to break it:
// adopting shows you YAML to paste. It does not write the curated inventory.
func TestAdoptShowsAFragmentAndWritesNothing(t *testing.T) {
	p, base := testPantry(t)

	// A discovery to review.
	dir := filepath.Join(base, "critical-assets", "mystery")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "blob.bin"), make([]byte, 1<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Scan(); err != nil {
		t.Fatal(err)
	}

	invPath := filepath.Join(base, "inv.yaml")
	before, err := os.ReadFile(invPath)
	if err != nil {
		t.Fatal(err)
	}

	m := loaded(t, p)
	if len(m.pending) == 0 {
		t.Fatal("expected an unreviewed discovery")
	}
	m = press(t, m, "3") // Review
	m = press(t, m, "a") // Adopt
	if m.adopting == "" {
		t.Fatal("adopt should show a fragment")
	}
	for _, want := range []string{"cid:", "recoverability:", "storage_class:"} {
		if !strings.Contains(m.adopting, want) {
			t.Errorf("the fragment should carry %q:\n%s", want, m.adopting)
		}
	}
	if !strings.Contains(shown(m), "does not write") {
		t.Error("the adopt view should say the tool does not write inventory.yaml")
	}

	after, err := os.ReadFile(invPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Error("inventory.yaml must be byte-identical after adopting (ADR-0003)")
	}
}

// An ignore with no reason is indistinguishable from an oversight the moment
// you have forgotten writing it.
func TestIgnoreRefusesWithoutAReason(t *testing.T) {
	p, base := testPantry(t)
	dir := filepath.Join(base, "assets", "junk")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "x.bin"), make([]byte, 1<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Scan(); err != nil {
		t.Fatal(err)
	}

	m := loaded(t, p)
	m = press(t, m, "3", "i")
	if !m.ignoring {
		t.Fatal("i should open the reason prompt")
	}
	m = press(t, m, "enter") // empty
	if m.lastErr == nil {
		t.Error("an empty reason must be refused")
	}
	if !m.ignoring {
		t.Error("the prompt should stay open until a reason is given")
	}

	before := len(m.pending)
	m = press(t, m, "b", "u", "i", "l", "d", "space", "j", "u", "n", "k", "enter")
	if m.ignoring {
		t.Fatal("a reason should have been accepted")
	}
	if m.lastErr != nil {
		t.Fatalf("ignore failed: %v", m.lastErr)
	}
	if len(m.pending) >= before {
		t.Error("an ignored item should leave the pending list")
	}
}

// Snooze is "not now", not a permanent claim. Collapsing it into ignore would
// mean the only way to clear today's noise is to assert something about a thing
// you have not looked at.
func TestSnoozeSuppressesWithoutIgnoring(t *testing.T) {
	p, base := testPantry(t)
	dir := filepath.Join(base, "assets", "later")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "x.bin"), make([]byte, 1<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Scan(); err != nil {
		t.Fatal(err)
	}

	m := loaded(t, p)
	m = press(t, m, "3", "z")
	if m.lastErr != nil {
		t.Fatalf("snooze failed: %v", m.lastErr)
	}
	if len(m.pending) != 0 {
		t.Error("a snoozed item should drop out of the pending list")
	}
	counts, err := p.ReviewCounts()
	if err != nil {
		t.Fatal(err)
	}
	if counts.Snoozed != 1 {
		t.Errorf("expected 1 snoozed, got %+v", counts)
	}
	if counts.Ignored != 0 {
		t.Error("a snooze must not mark the item ignored")
	}
}

// Where the terminal tells keys apart, a held shift and the number pad have names of
// their own. They still type what is on them.
func TestShiftAndTheNumberPadStillType(t *testing.T) {
	p, _ := testPantry(t)
	m := press(t, loaded(t, p), ":")
	for _, k := range []tea.KeyPressMsg{
		{Code: 'a', ShiftedCode: 'A', Text: "A", Mod: tea.ModShift}, {Code: tea.KeySpace, Text: " ", Mod: tea.ModShift},
		{Code: tea.KeyKp1}, {Code: tea.KeyKpDecimal}, {Code: 'x', Text: "x"}, {Code: tea.KeyBackspace, Mod: tea.ModShift},
	} {
		next, _ := m.Update(k)
		m = next.(Model)
	}
	if m.cmdText != "A 1." {
		t.Errorf("typed %q", m.cmdText)
	}
	next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModShift})
	if next.(Model).cmdMode {
		t.Error("enter with shift held does nothing")
	}
}

// On a terminal too short for the screen, the last lines are the ones to keep:
// what is being typed, and what went wrong.
func TestAShortTerminalKeepsTheCommandLine(t *testing.T) {
	p, _ := testPantry(t)
	next, _ := loaded(t, p).Update(tea.WindowSizeMsg{Width: 80, Height: 6})
	m := press(t, next.(Model), ":", "s", "y", "n")
	got := shown(m)
	if n := strings.Count(got, "\n") + 1; n != 6 {
		t.Errorf("%d lines on a terminal of 6", n)
	}
	if !strings.Contains(got, "> syn") {
		t.Errorf("the command line is off the screen:\n%s", got)
	}
}

// A bare Linux console has 16 colours, and left to itself the library shows
// caution and alarm there in the same red.
func TestCautionIsNotAlarmInSixteenColours(t *testing.T) {
	paint(colorprofile.ANSI)
	defer paint(colorprofile.TrueColor)
	for name, sty := range map[string]lipgloss.Style{"alarm": styAlarm, "not to be remade": styBandProtect} {
		if sty.GetForeground() != lipgloss.ANSIColor(9) {
			t.Errorf("%s is %v, and not red", name, sty.GetForeground())
		}
	}
	for name, sty := range map[string]lipgloss.Style{"caution": styWait, "waiting on you": styBandWaiting} {
		if got := colorprofile.ANSI.Convert(sty.GetForeground()); got == ansi.BasicColor(9) {
			t.Errorf("%s is the red of an alarm", name)
		}
	}
}

// The views must render without panicking at any size, including absurd ones —
// a TUI that crashes on a narrow terminal is a TUI that crashes on a phone
// SSH session, which is exactly where this might get read.
func TestEveryViewRenders(t *testing.T) {
	p, _ := testPantry(t)
	m := loaded(t, p)
	for _, size := range []tea.WindowSizeMsg{{Width: 120, Height: 40}, {Width: 40, Height: 10}, {Width: 1, Height: 1}} {
		next, _ := m.Update(size)
		mm := next.(Model)
		for _, v := range []string{"1", "2", "3", "4"} {
			got := press(t, mm, v)
			if shown(got) == "" {
				t.Errorf("view %s rendered empty at %dx%d", v, size.Width, size.Height)
			}
		}
	}
}

// TASK-28 AC #7/#14: the media screen carries each medium's space as a bar of
// distinct characters, so the picture survives colour being stripped away.
func TestMediaScreenDrawsTheSpaceBar(t *testing.T) {
	p, base := testPantry(t)

	// Something on the shelf, so the local medium has a managed band.
	dir := filepath.Join(base, "critical-assets", "proxmox-iso")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "proxmox.iso"), make([]byte, 1<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Scan(); err != nil {
		t.Fatal(err)
	}

	m := loaded(t, p)
	m = press(t, m, "2")
	got := shown(m)
	for _, want := range []string{"[", "]", "FREE", "SELECTED:"} {
		if !strings.Contains(got, want) {
			t.Errorf("the media screen should carry %q:\n%s", want, got)
		}
	}
	if !strings.Contains(got, "█") && !strings.Contains(got, "▓") {
		t.Error("the space bar must use distinct band characters, not colour alone")
	}
}

// TASK-29 AC #13: enter on a medium previews what attach would change, and the
// preview is a modal reading — esc puts the screen back.
func TestEnterOnAMediumOpensTheAttachPreview(t *testing.T) {
	p, _ := testPantry(t)
	m := loaded(t, p)
	m = press(t, m, "2", "enter")
	if m.preview == nil {
		t.Fatal("enter on the media screen should open the attach preview")
	}
	if !strings.Contains(shown(m), "ATTACH PREVIEW") {
		t.Error("the preview modal should render")
	}
	if !strings.Contains(shown(m), "esc to go back") {
		t.Error("the preview must say how to leave it")
	}
	m = press(t, m, "esc")
	if m.preview != nil {
		t.Error("esc should close the preview")
	}
}

// The command line runs the same actions the hotkeys run — no second
// implementation — and refuses what it does not know, loudly.
func TestTheCommandLineRunsRealCommands(t *testing.T) {
	p, _ := testPantry(t)
	m := loaded(t, p)

	m = press(t, m, ":", "s", "c", "a", "n", "enter")
	if m.lastErr != nil {
		t.Fatalf(":scan failed: %v", m.lastErr)
	}
	if !strings.HasPrefix(m.lastMsg, "scan:") {
		t.Errorf(":scan should have run the real scan, got %q", m.lastMsg)
	}

	m = press(t, m, ":", "f", "r", "o", "b", "enter")
	if m.lastErr == nil || !strings.Contains(m.lastErr.Error(), "NOT A COMMAND") {
		t.Errorf("an unknown command must be refused plainly, got %v", m.lastErr)
	}
}

// Three words from 1976. They must never collide with the working keys —
// which is why they live behind the command line, not on bare keystrokes.
func TestTheMagicWordsAnswerQuietly(t *testing.T) {
	p, _ := testPantry(t)
	m := loaded(t, p)

	m = press(t, m, ":", "x", "y", "z", "z", "y", "enter")
	if m.lastMsg != "NOTHING HAPPENS." {
		t.Errorf("xyzzy should do exactly nothing, audibly; got %q", m.lastMsg)
	}
	if m.busy != "" {
		t.Error("a magic word must not start real work")
	}
}

// TASK-2 AC #5: the snooze period is configuration, not a constant — and
// however long it is, it never marks anything ignored.
func TestSnoozePeriodIsConfigurable(t *testing.T) {
	p, base := testPantry(t)
	dir := filepath.Join(base, "assets", "later")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "x.bin"), make([]byte, 1<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Scan(); err != nil {
		t.Fatal(err)
	}
	p.Settings.Review.SnoozeDays = 7

	m := loaded(t, p)
	if !strings.Contains(shown(m), "") { // render sanity
		t.Fatal("unreachable")
	}
	m = press(t, m, "3", "z")
	if m.lastErr != nil {
		t.Fatalf("snooze failed: %v", m.lastErr)
	}
	if !strings.Contains(m.lastMsg, "7 days") {
		t.Errorf("the snooze should honour the configured period, got %q", m.lastMsg)
	}
	counts, err := p.ReviewCounts()
	if err != nil {
		t.Fatal(err)
	}
	if counts.Snoozed != 1 || counts.Ignored != 0 {
		t.Errorf("a configured snooze is still a snooze, got %+v", counts)
	}
}

// TASK-2 AC #1 (walking largest-first) and the V verdict-support view: the
// metadata modal shows everything the ledger knows, and decides nothing.
func TestViewMetadataShowsTheDiscovery(t *testing.T) {
	p, base := testPantry(t)
	dir := filepath.Join(base, "assets", "mystery")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "blob.bin"), make([]byte, 1<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Scan(); err != nil {
		t.Fatal(err)
	}

	m := loaded(t, p)
	m = press(t, m, "3", "v")
	if !m.inspecting {
		t.Fatal("v should open the metadata view")
	}
	got := shown(m)
	for _, want := range []string{"DISCOVERY —", "PATH", "SIZE", "SHA256", "MEDIUM", "FIRST SEEN"} {
		if !strings.Contains(got, want) {
			t.Errorf("the metadata view should carry %q", want)
		}
	}
	m = press(t, m, "esc")
	if m.inspecting {
		t.Error("esc should close the metadata view")
	}
	if len(m.pending) == 0 {
		t.Error("viewing metadata must decide nothing")
	}
}

// TASK-2 AC #6: with no terminal, review prints the fragments largest-first
// rather than hanging — a review you can do over a dumb pipe.
func TestReviewWithoutATerminalPrintsFragments(t *testing.T) {
	p, base := testPantry(t)
	for name, size := range map[string]int{"small": 1 << 20, "large": 4 << 20} {
		dir := filepath.Join(base, "assets", name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name+".bin"), make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := p.Scan(); err != nil {
		t.Fatal(err)
	}

	if RunReview(p, "v0-test") != ErrNotInteractive {
		t.Fatal("review must refuse to draw with no terminal, so the caller can fall back")
	}
	var b bytes.Buffer
	if err := Fragments(&b, p); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{"cid:", "recoverability:", "does not write"} {
		if !strings.Contains(out, want) {
			t.Errorf("the printed review should carry %q:\n%s", want, out)
		}
	}
	if li, si := strings.Index(out, "large"), strings.Index(out, "small"); li < 0 || si < 0 || li > si {
		t.Errorf("fragments must print largest first (large at %d, small at %d)", li, si)
	}
}

func TestAMistakeInTheInventoryIsOnEveryScreen(t *testing.T) {
	p, _ := testPantry(t)
	if strings.Contains(shown(loaded(t, p)), "MISTAKE") {
		t.Error("there is no mistake yet")
	}
	p.Inventory.Assets[0].Recoverability = "not_recoverable_ofline"
	m := loaded(t, p)
	for _, key := range []string{"1", "2", "3", "4"} {
		if m = press(t, m, key); !strings.Contains(shown(m), "1 MISTAKE IN THE INVENTORY") {
			t.Errorf("screen %s does not say so", key)
		}
	}
}
