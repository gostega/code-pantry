package tui

import (
	"fmt"
	"io"
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/gostega/code-pantry/internal/app"
)

// Interactive reports whether both ends of the terminal are real.
//
// BOTH ends, deliberately. `code-pantry | less` has a terminal on stdin and a
// pipe on stdout, and starting a full-screen UI into a pipe produces garbage
// rather than an error. Under a systemd timer neither is a terminal, which is
// the case this exists to get right: ADR-0010 says a run under a timer must
// complete, and the way that guarantee is kept is by never entering the loop
// at all rather than by hoping nothing asks for input once inside it.
func Interactive() bool { return isTTY(os.Stdin) && isTTY(os.Stdout) }

func isTTY(f *os.File) bool {
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}

// Run starts the TUI. It returns immediately with ErrNotInteractive if there is
// no terminal, so the caller can fall back rather than block.
func Run(p *app.Pantry, version string) error {
	if !Interactive() {
		return ErrNotInteractive
	}
	err := start(New(p, version))
	if err == nil {
		// The sign-off, printed onto the ordinary screen after the alternate
		// one folds away — the way a machine of the era told you it had
		// stopped, rather than simply going dark.
		// Through this writer, which leaves out the colours the terminal doesn't have.
		w := colorprofile.Writer{Forward: os.Stdout, Profile: colours()}
		fmt.Fprintln(&w, styMuted.Render("SYSTEM HALTED. THE SHELF KEEPS WHAT YOU GAVE IT."))
	}
	return err
}

// RunReview starts the TUI on the Review screen — the promote loop with the
// walking already done for you. Same refusal without a terminal.
func RunReview(p *app.Pantry, version string) error {
	if !Interactive() {
		return ErrNotInteractive
	}
	m := New(p, version)
	m.view = viewReview
	return start(m)
}

func start(m Model) error {
	paint(colours())
	_, err := tea.NewProgram(m, tea.WithColorProfile(colours())).Run()
	return err
}

// colours is how many the terminal has, or none when NO_COLOR is set to anything
// at all. The library only takes "1" or "true" for an answer.
func colours() colorprofile.Profile {
	p := colorprofile.Detect(os.Stdout, os.Environ())
	if os.Getenv("NO_COLOR") != "" && p > colorprofile.ASCII {
		return colorprofile.ASCII
	}
	return p
}

// Fragments is `review` with no terminal: every unreviewed discovery,
// largest first, each with its ready-to-paste YAML fragment. Printing instead
// of hanging is ADR-0010's rule; printing the FRAGMENTS rather than a count
// is what makes the fallback a review you can actually do — over ssh with a
// dumb pipe, or into a file to work through later.
//
// It writes nothing anywhere: the fragments go to w, and inventory.yaml is
// yours to edit (ADR-0003).
func Fragments(w io.Writer, p *app.Pantry) error {
	pending, err := p.Pending()
	if err != nil {
		return err
	}
	if len(pending) == 0 {
		fmt.Fprintln(w, "Nothing unreviewed. Every commitment of disk space has been ruled on.")
		return nil
	}
	fmt.Fprintf(w, "%d unreviewed discover%s, largest first. Each block below is ready to\n",
		len(pending), pluralIES(len(pending)))
	fmt.Fprintln(w, "paste into inventory.yaml under `assets:` — code-pantry does not write")
	fmt.Fprintln(w, "that file. The recoverability line is the one that matters.")
	for _, pd := range pending {
		fmt.Fprintf(w, "\n# %s — %s on %s\n", pd.Path, bytesOf(pd.SizeBytes), pd.TargetID)
		fmt.Fprint(w, p.AdoptFragment(pd))
	}
	return nil
}

func pluralIES(n int) string {
	if n == 1 {
		return "y"
	}
	return "ies"
}

// ErrNotInteractive means there is no terminal to draw on. It is a normal
// answer, not a failure: the caller prints the non-interactive equivalent.
var ErrNotInteractive = errNotInteractive{}

type errNotInteractive struct{}

func (errNotInteractive) Error() string { return "no terminal: nothing to draw on" }

// Summary is what a bare invocation prints when there is no terminal.
//
// The non-interactive equivalent is chosen automatically, never by a flag: the
// punishment for forgetting a flag is a job that hangs forever, and a survival
// tool that hangs in cron is worse than one that was never installed.
func Summary(w io.Writer, p *app.Pantry, version string) error {
	rows, sum, err := p.Rows()
	if err != nil {
		return err
	}
	counts, err := p.ReviewCounts()
	if err != nil {
		return err
	}
	targets, err := p.Targets()
	if err != nil {
		return err
	}
	online := 0
	var away []string
	for _, t := range targets {
		if t.Online {
			online++
		} else if t.AlwaysConnected {
			away = append(away, t.ID)
		}
	}

	fmt.Fprintf(w, "code-pantry %s\n\n", version)
	fmt.Fprintf(w, "  %d items, %s tracked\n", sum.TotalItems, bytesOf(sum.TotalBytes))
	fmt.Fprintf(w, "  %d medium/media, %d attached\n", len(targets), online)
	if len(away) > 0 {
		fmt.Fprintf(w, "  ✗ NOT CONNECTED, and should always be: %s\n", strings.Join(away, ", "))
	}
	fmt.Fprintf(w, "  %d unreviewed (%s), %d snoozed, %d ignored\n",
		counts.Pending, bytesOf(counts.PendingBytes), counts.Snoozed, counts.Ignored)
	if sum.UnknownRecoverability.Count > 0 {
		fmt.Fprintf(w, "  %s of unknown recoverability — decide these before you need to\n",
			bytesOf(sum.UnknownRecoverability.Bytes))
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "  No terminal here, so this is the printed form. On a terminal, bare")
	fmt.Fprintln(w, "  `code-pantry` opens the interactive view. `code-pantry help` lists commands.")
	_ = rows
	return nil
}
