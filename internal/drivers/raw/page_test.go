package raw

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A page where a file was expected is refused, and nothing of it is kept.
func TestAWebPageIsNotKeptAsTheFile(t *testing.T) {
	page := []byte("<!doctype html><title>Download</title>")
	mux := http.NewServeMux()
	serve := func(at, kind string, body []byte) {
		mux.HandleFunc(at, func(w http.ResponseWriter, r *http.Request) {
			w.Header()["Content-Type"] = nil // or Go works it out from the body
			if kind != "" {
				w.Header().Set("Content-Type", kind)
			}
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
	serve("/binary.iso", "text/html", []byte("\x00\x01CD001"))
	serve("/a.zip", "application/octet-stream", append([]byte("\xef\xbb\xbf\n "), page...))
	serve("/b.zip", "", []byte("<HTML lang=en>"))
	serve("/f.zip", "application/octet-stream", []byte("<?xml version='1.0'?>\n<!-- saved -->\n<!DOCTYPE html>"))
	serve("/g.svg", "image/svg+xml", []byte("<?xml version='1.0'?><!-- a <html> --><svg/>"))
	serve("/c.md", "text/plain; charset=utf-8", []byte("<h1 align=center>Tool</h1>"))
	serve("/d.md", "application/octet-stream", []byte("<h1 align=center>Tool</h1>"))
	serve("/e.tmpl", "text/plain", page)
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
		"a login in the way":               {path: "/tool.iso", says: "it led to " + srv.URL + "/login)"},
		"a page that is wanted":            {path: "/manual.html", kept: "manual.html"},
		"not a page":                       {path: "/notes.txt", kept: "notes.txt"},
		"mislabelled, with its checksum":   {path: "/disk.iso", checksum: sum([]byte("really an iso")), kept: "disk.iso"},
		"mislabelled, and plainly no page": {path: "/binary.iso", kept: "binary.iso"},
		"a page labelled as a file":        {path: "/a.zip", says: "is a web page"},
		"a page with no label":             {path: "/b.zip", says: "is a web page"},
		"a page after a declaration":       {path: "/f.zip", says: "is a web page"},
		"another kind of xml":              {path: "/g.svg", kept: "g.svg"},
		"a readme that opens with a tag":   {path: "/c.md", kept: "c.md"},
		"the same, with a vague label":     {path: "/d.md", kept: "d.md"},
		"a page's source, labelled text":   {path: "/e.tmpl", kept: "e.tmpl"},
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

// The rest of a file can begin with anything at all.
func TestResumingInFrontOfATagIsNotAPage(t *testing.T) {
	whole := "PK<html> inside an archive"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/zip")
		http.ServeContent(w, r, "", time.Time{}, strings.NewReader(whole))
	}))
	defer srv.Close()
	dest := t.TempDir()
	os.WriteFile(filepath.Join(dest, "a.zip.part"), []byte("PK"), 0o644)
	res := Driver{}.Sync(context.Background(), Request{Name: "a", URL: srv.URL + "/a.zip"}, dest)
	if b, _ := os.ReadFile(filepath.Join(dest, "a.zip")); res.Err != nil || string(b) != whole {
		t.Errorf("%+v, %q", res, b)
	}
}

func TestAPasswordInAnAddressIsNotPrinted(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/gone.iso" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte("<html>"))
	}))
	defer srv.Close()
	at := strings.Replace(srv.URL, "://", "://me:hunter2@", 1)
	for _, path := range []string{"/gone.iso", "/page.iso?v=abc"} {
		res := Driver{}.Sync(context.Background(), Request{Name: "a", URL: at + path}, t.TempDir())
		if res.Err == nil || strings.Contains(res.Err.Error(), "hunter2") || !strings.Contains(res.Err.Error(), path) {
			t.Errorf("%s: %v", path, res.Err)
		}
	}
}
