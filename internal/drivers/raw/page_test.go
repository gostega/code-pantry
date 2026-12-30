package raw

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A page where a file was expected is refused, and nothing of it is kept.
func TestAWebPageIsNotKeptAsTheFile(t *testing.T) {
	page := []byte("<!doctype html><title>Download</title>")
	mux := http.NewServeMux()
	serve := func(at, kind string, body []byte) {
		mux.HandleFunc(at, func(w http.ResponseWriter, r *http.Request) {
			w.Header()["Content-Type"] = []string{kind}
			w.Write(body)
		})
	}
	serve("/watch", "text/html; charset=utf-8", page)
	serve("/odd", "Text/HTML;;", page)
	serve("/x", "application/xhtml+xml", page)
	serve("/login", "text/html", page)
	serve("/manual.html", "text/html", page)
	serve("/notes.txt", "text/plain", []byte("notes"))
	serve("/disk.iso", "text/html", []byte("really an iso"))
	mux.HandleFunc("/tool.iso", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/login?token=1", http.StatusFound)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	for name, tc := range map[string]struct {
		path, checksum string
		kept           string // the file that should be there, or none
		says           string
	}{
		"a video page":                     {path: "/watch?v=abc", says: "/watch?v=abc is a web page, not a file"},
		"a header that will not parse":     {path: "/odd", says: "is a web page"},
		"xhtml":                            {path: "/x", says: "is a web page"},
		"a login in the way":               {path: "/tool.iso", says: "it led to " + srv.URL + "/login"},
		"a page that is wanted":            {path: "/manual.html", kept: "manual.html"},
		"not a page":                       {path: "/notes.txt", kept: "notes.txt"},
		"mislabelled, with its checksum":   {path: "/disk.iso", checksum: sum([]byte("really an iso")), kept: "disk.iso"},
		"a page, with a checksum it fails": {path: "/watch", checksum: sum([]byte("the file")), says: "checksum mismatch"},
	} {
		t.Run(name, func(t *testing.T) {
			dest := filepath.Join(t.TempDir(), "item")
			res := Driver{}.Sync(context.Background(), Request{Name: "item", URL: srv.URL + tc.path, Checksum: tc.checksum}, dest)
			var on []string
			entries, _ := os.ReadDir(dest)
			for _, e := range entries {
				on = append(on, e.Name())
			}
			if tc.kept != "" {
				if res.Err != nil || len(on) != 1 || on[0] != tc.kept {
					t.Errorf("%+v, holding %q", res, on)
				}
				return
			}
			if res.Action != "failed" || res.Err == nil || !strings.Contains(res.Err.Error(), tc.says) {
				t.Errorf("%+v", res)
			}
			if len(on) != 0 {
				t.Errorf("left %q behind", on)
			}
		})
	}
}

// What was already on the shelf survives the address going bad.
func TestAPageDoesNotDisturbAnEarlierDownload(t *testing.T) {
	kind := "application/octet-stream"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", kind)
		w.Write([]byte("whole"))
	}))
	defer srv.Close()
	dest := t.TempDir()
	d := Driver{}
	if res := d.Sync(context.Background(), Request{Name: "a", URL: srv.URL + "/a-1.bin"}, dest); res.Err != nil {
		t.Fatal(res.Err)
	}
	// A download that was cut short, whose address is now a page.
	os.WriteFile(filepath.Join(dest, "a-2.bin.part"), []byte("wh"), 0o644)
	kind = "text/html"
	if res := d.Sync(context.Background(), Request{Name: "a", URL: srv.URL + "/a-2.bin"}, dest); res.Err == nil {
		t.Errorf("%+v", res)
	}
	for name, want := range map[string]string{"a-1.bin": "whole", "a-2.bin.part": "wh"} {
		if b, err := os.ReadFile(filepath.Join(dest, name)); err != nil || string(b) != want {
			t.Errorf("%s: %q, %v", name, b, err)
		}
	}
}
