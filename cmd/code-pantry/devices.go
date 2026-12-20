package main

import (
	"os"

	"github.com/gostega/code-pantry/internal/app"
	"github.com/gostega/code-pantry/internal/render"
)

// cmdDevices prints each medium's space, banded (TASK-28's terminal form).
//
// It reads and measures; it changes nothing except the ledger's last-known
// space figures, which are a recording of what statfs just said. An offline
// medium prints its last-known shape with the date — absent is not missing.
func cmdDevices(p *app.Pantry) error {
	spaces, err := p.Spaces()
	if err != nil {
		return err
	}
	views, err := p.Targets()
	if err != nil {
		return err
	}
	policy := map[string]string{}
	lastSeen := map[string]string{}
	for _, v := range views {
		policy[v.ID] = v.Policy()
		if !v.LastSeen.IsZero() {
			lastSeen[v.ID] = v.LastSeen.Format("2006-01-02")
		}
	}

	rows := make([]render.DeviceRow, 0, len(spaces))
	for _, d := range spaces {
		r := render.DeviceRow{
			ID:            d.TargetID,
			Policy:        policy[d.TargetID],
			Online:        d.Online,
			LastSeen:      lastSeen[d.TargetID],
			CapacityBytes: d.CapacityBytes,
			FreeBytes:     d.FreeBytes,

			ProtectBytes: d.Protect.Bytes, ProtectItems: int64(d.Protect.Items),
			KeepBytes: d.Keep.Bytes, KeepItems: int64(d.Keep.Items),
			DisposableBytes: d.Disposable.Bytes, DisposableItems: int64(d.Disposable.Items),
			WaitingBytes: d.Waiting.Bytes, WaitingItems: int64(d.Waiting.Items),
			NeverReviewed: int64(d.NeverReviewed),
			IgnoredBytes:  d.Ignored.Bytes, IgnoredItems: int64(d.Ignored.Items),
			OutsideBytes: d.OutsideBytes,

			SoleItems: int64(d.SoleItems), SoleBytes: d.SoleBytes,
			NeverVerified: int64(d.NeverVerified),
			OverdueVerify: int64(d.OverdueVerify),
		}
		if !d.Measured.IsZero() {
			r.Measured = d.Measured.Format("2006-01-02")
		}
		rows = append(rows, r)
	}
	render.Devices(os.Stdout, rows)
	return p.Flush()
}
