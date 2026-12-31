package main

import (
	"context"
	"fmt"
	"os"
	"sort"
	"time"

	"github.com/gostega/code-pantry/internal/app"
	"github.com/gostega/code-pantry/internal/ledger"
	"github.com/gostega/code-pantry/internal/render"
)

func cmdVerify(ctx context.Context, p *app.Pantry, deep bool, item string) error {
	if _, err := p.Reconcile(); err != nil {
		return err
	}

	// Progress goes to stderr so `verify | grep` still gets a clean report,
	// and only when there is a terminal to draw it on — a systemd timer's log
	// does not want a line per file.
	var progress func(int, int, string, int64)
	if isTTY(os.Stderr) {
		last := time.Now()
		progress = func(done, total int, name string, size int64) {
			// Every file, but at most a few times a second: hashing a 40 GB
			// item is minutes of silence otherwise, and silence is
			// indistinguishable from a wedged process.
			if done == total || time.Since(last) > 200*time.Millisecond {
				fmt.Fprintf(os.Stderr, "\r\033[K  [%d/%d] %s (%s)…",
					done, total, name, render.Bytes(size))
				last = time.Now()
			}
		}
	}

	rep, err := p.Verify(ctx, app.VerifyOptions{Deep: deep, Item: item, Progress: progress})
	if err != nil {
		return err
	}
	if progress != nil {
		fmt.Fprint(os.Stderr, "\r\033[K")
	}

	mode := "verify"
	if deep {
		mode = "verify --deep"
	}
	fmt.Printf("%s — %d copy/copies checked, %d ok, %d skipped\n",
		mode, rep.Checked, rep.OK, rep.Skipped)

	if len(rep.SkipReason) > 0 {
		reasons := make([]string, 0, len(rep.SkipReason))
		for r := range rep.SkipReason {
			reasons = append(reasons, r)
		}
		sort.Strings(reasons)
		for _, r := range reasons {
			fmt.Printf("  %4d  %s\n", rep.SkipReason[r], r)
		}
	}

	for _, e := range rep.Errors {
		fmt.Fprintln(os.Stderr, "  ! ", e)
	}

	if rep.Interrupted {
		fmt.Println("  stopped before the end. What was checked is recorded")
	}

	if len(rep.Bad) == 0 {
		fmt.Println()
		if rep.Interrupted {
			if err := flushAndReport(p, "", false); err != nil {
				return err
			}
			return exitCode(130)
		}
		if len(rep.Errors) > 0 {
			fmt.Println("What could be checked matches what the ledger recorded.")
			if err := flushAndReport(p, "", false); err != nil {
				return err
			}
			return somethingWrong
		} else if rep.Checked == 0 {
			fmt.Println("Nothing was due. `verify --deep` checks everything regardless of tier.")
		} else {
			fmt.Println("Everything checked matches what the ledger recorded.")
		}
		return flushAndReport(p, "", true)
	}

	// Loud, and deliberately not a one-liner. This is the output that means
	// something you were relying on is not what you think it is.
	fmt.Println()
	fmt.Printf("  ✗ %d COPY/COPIES DO NOT MATCH THE LEDGER\n\n", len(rep.Bad))
	for _, d := range rep.Bad {
		fmt.Printf("  %-10s %s\n", string(d.Result), d.Item)
		fmt.Printf("             on %s at %s\n", d.TargetID, d.Path)
		switch d.Result {
		case ledger.VerifyMismatch:
			if d.Err != nil {
				fmt.Printf("             %v\n", d.Err)
				fmt.Println(mendHint(p, d))
				break
			}
			fmt.Printf("             ledger says  %s\n", d.Recorded)
			fmt.Printf("             disk says    %s\n", d.Found)
		case ledger.VerifyMissing:
			fmt.Println("             the ledger says it is here and it is not")
		case ledger.VerifyUnreadable:
			fmt.Printf("             present but could not be read: %v\n", d.Err)
		}
		fmt.Println()
	}
	fmt.Println("  Nothing has been re-downloaded, repaired or overwritten, and nothing will")
	fmt.Println("  be: the ledger keeps what it recorded, because the disagreement is the")
	fmt.Println("  information. Check whether another medium holds a good copy —")
	fmt.Println("  `code-pantry status` shows where else each item lives.")
	if err := flushAndReport(p, "", false); err != nil {
		return err
	}
	// A non-zero exit so a timer or a CI step notices. The report above is for
	// a human; this is for everything else.
	return somethingWrong
}

// mendHint says how a damaged mirror gets better. There is no checksum to look
// for elsewhere, but every other copy can be asked the same question.
func mendHint(p *app.Pantry, d app.Discrepancy) string {
	if d.TargetID == p.LocalTargetID {
		return "             No drive is given this copy. If the project is still online, move the\n" +
			"             folder away and `sync` again. If not, a drive may have a sound one."
	}
	return "             `place` mends it from the pantry's copy. If it is still reported after\n" +
		"             that, delete the folder from the drive and place it again."
}
