package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/gostega/code-pantry/internal/app"
	"github.com/gostega/code-pantry/internal/target"
)

// findAttached reads the marker of what was plugged in. mine is false when there
// is none: that is most drives, and it is not an error.
func findAttached(ctx context.Context, where string) (m target.Marker, mine bool, err error) {
	if where == "" {
		return m, false, fmt.Errorf("attach needs the folder or the device that was plugged in")
	}
	m, err = app.FindMedium(ctx, where)
	switch {
	case errors.Is(err, target.ErrNoMarker):
		fmt.Printf("%s is not a pantry medium — left alone\n", where)
		return m, false, nil
	case errors.Is(err, app.ErrNotMounted):
		fmt.Printf("%s was not mounted — nothing to do\n", where)
		return m, false, nil
	}
	return m, err == nil, err
}

// cmdAttach does what a medium's own mode says to do when it is plugged in.
//
// Like place it asks nothing, in any mode: most often there is nobody to ask
// (ADR-0009, ADR-0010). A medium in mode prompt is told what it lacks and how to
// get it, and running that is the answer.
func cmdAttach(ctx context.Context, p *app.Pantry, m target.Marker, notify bool) error {
	name := mediumName(m)
	id := 0
	tell := func(urgent bool, title, body string) {
		if notify {
			id, _ = tellDesktop(id, urgent, title, body)
		}
	}
	if err := p.Attach(m); err != nil {
		var not app.NotOurs
		if errors.As(err, &not) {
			fmt.Printf("%s: %s\n", name, not.Why)
			return nil
		}
		tell(true, name+" was not filled", err.Error())
		return err
	}
	fmt.Printf("%s is at %s, mode %s\n", name, m.Root, m.Mode)
	checkConnectedSoon(p, m.ID)

	switch m.Mode {
	case target.ModeAuto:
		tell(false, "Filling "+name, "Leave it plugged in until this says it is finished.")
		if _, err := p.Reconcile(); err != nil {
			return err
		}
		rep, ok, err := placeNow(ctx, p, m.ID)
		if err != nil {
			tell(true, name+" is not finished", err.Error())
			return err
		}
		if !ok {
			tell(true, name+" is not complete", outcome(rep)+". The log says what went wrong.")
			return somethingWrong
		}
		if len(p.Inventory.Mistakes()) > 0 {
			tell(true, name+" may not be complete", outcome(rep)+". There is a mistake in the inventory. The log says which.")
			return nil // the caller reports it
		}
		tell(false, name+" is finished", outcome(rep)+". Eject it before you unplug it.")
		return nil

	case target.ModePrompt:
		if _, err := p.Reconcile(); err != nil {
			return err
		}
		if err := placeDryRun(ctx, p, m.ID); err != nil {
			return err
		}
		if err := p.Flush(); err != nil {
			return err
		}
		fmt.Printf("\nTo fill it: code-pantry place -id %s\n", m.ID)
		if pl, err := p.PlacePlan(m.ID); err == nil {
			if n := len(pl.Deficits()); n > 0 {
				tell(false, name+" lacks "+things(n), "To fill it: code-pantry place -id "+m.ID)
			}
		}
		return nil
	}
	return p.Flush()
}

func mediumName(m target.Marker) string {
	if m.Label != "" {
		return m.Label
	}
	return m.ID
}

func things(n int) string {
	if n == 1 {
		return "1 item"
	}
	return fmt.Sprintf("%d items", n)
}

// outcome is a run in one line, for a notification.
func outcome(rep app.PlaceReport) string {
	var parts []string
	for _, a := range []struct{ action, words string }{
		{"copied", "copied"}, {"updated", "updated"}, {"removed", "removed"},
		{"no-room", "without room"}, {"failed", "failed"}, {"not-removed", "could not be removed"},
	} {
		if n := rep.Count(a.action); n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, a.words))
		}
	}
	if len(parts) == 0 {
		return "Nothing had changed"
	}
	return strings.Join(parts, ", ")
}

// tellDesktop shows a notification in place of the one with id replaces. It
// returns its id, and whether a desktop took it. busctl comes with systemd, which is what started us;
// notify-send is a package that may not be there. A machine with no desktop has
// the log, so a failure here is not worth a word.
func tellDesktop(replaces int, urgent bool, title, body string) (id int, ok bool) {
	level, stay := "1", "-1"
	if urgent {
		level, stay = "2", "0" // until it is dismissed
	}
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	// The body is markup to some desktops.
	body = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(body)
	out, err := exec.CommandContext(ctx, "busctl", "--user", "call", "--",
		"org.freedesktop.Notifications", "/org/freedesktop/Notifications", "org.freedesktop.Notifications",
		"Notify", "susssasa{sv}i", "code-pantry", strconv.Itoa(replaces), "drive-removable-media",
		title, body, "0", "1", "urgency", "y", level, stay).Output()
	if f := strings.Fields(string(out)); err == nil && len(f) == 2 {
		if id, err := strconv.Atoi(f[1]); err == nil {
			return id, true
		}
	}
	return replaces, false
}

// closeOnDesktop takes a notification down. One that has been dismissed already
// is an error to the desktop and not to us.
func closeOnDesktop(id int) {
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	_ = exec.CommandContext(ctx, "busctl", "--user", "call", "--",
		"org.freedesktop.Notifications", "/org/freedesktop/Notifications", "org.freedesktop.Notifications",
		"CloseNotification", "u", strconv.Itoa(id)).Run()
}
