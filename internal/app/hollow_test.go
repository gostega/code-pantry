package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gostega/code-pantry/internal/ledger"
)

// The folder a failed download leaves is not a copy. Listed as one, the item
// looks like something that is on hand on the day it is needed.
func TestADownloadThatFailedIsNotHeld(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	p := pantry(t, "assets:\n  - name: guide\n    url: "+srv.URL+"/guide.pdf\n")
	if _, err := p.Reconcile(); err != nil {
		t.Fatal(err)
	}
	cid, _ := p.Store.FindByName("guide")
	held := func(when string, want bool) {
		t.Helper()
		if _, err := p.Scan(); err != nil {
			t.Fatal(err)
		}
		if _, ok := p.Store.PresenceAt(cid, p.LocalTargetID); ok != want {
			t.Errorf("%s: held %v, want %v", when, ok, want)
		}
	}
	if got := p.Sync(context.Background(), "").Results; len(got) != 1 || got[0].Err == nil {
		t.Fatalf("%+v", got)
	}
	held("after a download that failed", false)

	// As a pantry from an older build has it on record.
	p.Store.RecordPresence(ledger.Presence{CID: cid, TargetID: p.LocalTargetID, Path: "assets/guide"})
	held("recorded by an older build", false)

	dir := filepath.Join(p.Settings.Base, "assets", "guide")
	os.WriteFile(filepath.Join(dir, "guide.pdf.part"), []byte("%PDF"), 0o644)
	held("half a download", false)
	os.Rename(filepath.Join(dir, "guide.pdf.part"), filepath.Join(dir, "guide.pdf"))
	held("the file itself", true)
}

func TestAFolderEmptiedOnADriveIsNotACopy(t *testing.T) {
	p, _ := placePantry(t)
	dir := addMedium(t, p, "stick", AddTargetOptions{Where: everything})
	place(t, p)
	if err := os.Remove(filepath.Join(dir, "critical-assets", "proxmox-iso", "blob")); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Sweep(); err != nil {
		t.Fatal(err)
	}
	cid, _ := p.Store.FindByName("proxmox-iso")
	if _, ok := p.Store.PresenceAt(cid, "stick"); ok {
		t.Error("an empty folder is still on record as a copy")
	}
	place(t, p)
	if _, err := os.Stat(filepath.Join(dir, "critical-assets", "proxmox-iso", "blob")); err != nil {
		t.Errorf("place did not put it back: %v", err)
	}
}
