package render

import (
	"fmt"
	"io"
	"strings"

	"github.com/gostega/code-pantry/internal/model"
)

// DeviceRow is one medium's space, flattened for printing (TASK-28's terminal
// form). The caller does the measuring; this only draws.
type DeviceRow struct {
	ID       string
	Policy   string
	Online   bool
	LastSeen string // human date for offline media; ignored when online

	CapacityBytes int64
	FreeBytes     int64
	Measured      string // human date; "" means never measured

	ProtectBytes, ProtectItems       int64
	KeepBytes, KeepItems             int64
	DisposableBytes, DisposableItems int64
	WaitingBytes, WaitingItems       int64
	NeverReviewed                    int64
	IgnoredBytes, IgnoredItems       int64
	OutsideBytes                     int64 // -1: unknowable

	SoleItems, SoleBytes int64
	NeverVerified        int64
	OverdueVerify        int64
}

// Devices prints each medium's space as a bar of distinct characters:
//
//	█ managed · ▓ waiting on you · ▒ outside the pantry · · free
//
// Plain bytes on stdout, no colour: this is the form that survives a pipe, a
// dumb terminal and a monochrome console (TASK-28 AC #14), and the characters
// alone carry the bands. The interactive TUI adds colour on top of the same
// alphabet; it does not replace it.
func Devices(w io.Writer, rows []DeviceRow) {
	const barWidth = 40

	for i, d := range rows {
		if i > 0 {
			fmt.Fprintln(w)
		}
		state := "offline"
		if d.Online {
			state = "online"
		} else if d.LastSeen != "" {
			state = "offline  last seen " + d.LastSeen
		}
		fmt.Fprintf(w, "%-18s %9s  %s  %s\n", d.ID, model.Bytes(d.CapacityBytes), state, d.Policy)

		if d.Measured == "" {
			fmt.Fprintf(w, "  [ never measured — attach it once to learn its shape ]\n")
			continue
		}

		managed := d.ProtectBytes + d.KeepBytes + d.DisposableBytes
		waiting := d.WaitingBytes + d.IgnoredBytes
		outside := d.OutsideBytes
		if outside < 0 {
			outside = 0
		}
		fmt.Fprintf(w, "  [%s]\n", bar(barWidth, d.CapacityBytes, []bandSlice{
			{managed, '█'}, {waiting, '▓'}, {outside, '▒'},
		}))

		band := func(ch, label string, bytes, items int64, note string) {
			if bytes == 0 && items == 0 {
				return
			}
			line := fmt.Sprintf("   %s %-24s %9s", ch, label, model.Bytes(bytes))
			if items > 0 {
				line += fmt.Sprintf("  %3d %s", items, plural(int(items)))
			}
			if note != "" {
				line += "  " + note
			}
			fmt.Fprintln(w, line)
		}
		band("█", "cannot be remade", d.ProtectBytes, d.ProtectItems, "")
		band("█", "keep if possible", d.KeepBytes, d.KeepItems, "")
		band("█", "safe to discard first", d.DisposableBytes, d.DisposableItems, "")
		note := ""
		if d.NeverReviewed > 0 {
			note = fmt.Sprintf("← %d never reviewed", d.NeverReviewed)
		}
		band("▓", "waiting on you", d.WaitingBytes, d.WaitingItems, note)
		band("▓", "ignored, with reasons", d.IgnoredBytes, d.IgnoredItems, "")
		if d.OutsideBytes > 0 {
			fmt.Fprintf(w, "   ▒ %-24s %9s  not ours; never walked\n", "outside the pantry", model.Bytes(d.OutsideBytes))
		}
		fmt.Fprintf(w, "   · %-24s %9s\n", "free", model.Bytes(d.FreeBytes))

		if d.SoleItems > 0 {
			verb := "exist"
			if d.SoleItems == 1 {
				verb = "exists"
			}
			fmt.Fprintf(w, "\n   ! %d %s here %s on no other media (%s)\n",
				d.SoleItems, plural(int(d.SoleItems)), verb, model.Bytes(d.SoleBytes))
		}
		if d.NeverVerified > 0 {
			fmt.Fprintf(w, "   ! %d %s never verified — code-pantry verify checks them\n",
				d.NeverVerified, plural(int(d.NeverVerified)))
		}
		if d.OverdueVerify > 0 {
			fmt.Fprintf(w, "   ! %d %s last verified over 6 months ago\n",
				d.OverdueVerify, plural(int(d.OverdueVerify)))
		}
		if !d.Online {
			fmt.Fprintf(w, "   figures are last-known (%s), not current\n", d.Measured)
		}
	}
}

type bandSlice struct {
	bytes int64
	ch    rune
}

// bar shares out width proportionally, guaranteeing any non-empty band at
// least one cell: a byte-thin band still exists, and a picture that hides it
// is a picture that lies.
func bar(width int, capacity int64, bands []bandSlice) string {
	if capacity <= 0 {
		return strings.Repeat("·", width)
	}
	var b strings.Builder
	used := 0
	for _, s := range bands {
		n := int(float64(width) * float64(s.bytes) / float64(capacity))
		if s.bytes > 0 && n == 0 {
			n = 1
		}
		if used+n > width {
			n = width - used
		}
		b.WriteString(strings.Repeat(string(s.ch), n))
		used += n
	}
	if used < width {
		b.WriteString(strings.Repeat("·", width-used))
	}
	return b.String()
}
