// Package raw implements the `raw` driver: download, checksum, store, verify,
// retain.
//
// ADR-0005 calls this the escape hatch — code-pantry does not understand the
// dependency semantics of the thing, it knows how to fetch the bytes and prove
// they are the bytes. It covers ISOs, release binaries, model weights, ZIM files
// and firmware: the bulk of what a pantry actually holds.
//
// A raw item is a DIRECTORY holding its files under their upstream names. That
// is the only layout Item.RelPath can produce without asking the network what a
// release is called this week, and it keeps the version visible in the filename
// for whoever is reading the drive with no binary to hand (spec.md §9).
package raw

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/gostega/code-pantry/internal/digest"
	"github.com/gostega/code-pantry/internal/drivers"
	"github.com/gostega/code-pantry/internal/model"
)

// Request is one item's worth of instruction, lifted out of the inventory.
type Request struct {
	Name string
	// URL is the release listing, the repository, or a file. Blank means the
	// caller could not resolve one and the item is skipped, never failed.
	URL string
	// FilePattern is a glob matched against the names of a GitHub release's
	// assets. Files is a list of exact asset names. Either may be set; both
	// require a GitHub release URL, because matching a pattern needs a listing
	// and code-pantry does not scrape HTML to invent one.
	FilePattern string
	Files       []string
	// Checksum is the curator's declared sha256, "sha256:<hex>" or bare hex.
	// It applies to an item that resolves to exactly one file.
	Checksum string
}

// Driver fetches raw items. The zero value works; the fields exist so tests can
// run against a local server and never touch the network.
type Driver struct {
	HTTPClient *http.Client
	// APIBase is where GitHub's REST API lives. Defaults to the real one.
	APIBase string
	// Token, when set, is sent as a bearer token. Unauthenticated GitHub allows
	// sixty API calls an hour, which a pantry with a few dozen release-tracking
	// items can exhaust on a single sync.
	Token string
}

// asset is one file to fetch.
type asset struct {
	Name string
	URL  string
	// Size is what the listing says the file should be, or 0 when unknown. A
	// download that ends at a different length is truncated, however cleanly the
	// connection closed.
	Size int64
}

func (d Driver) client() *http.Client {
	if d.HTTPClient != nil {
		return d.HTTPClient
	}
	// No overall client timeout: a 4 GB ISO on a slow line is not a hung
	// request, and cancelling it at some arbitrary minute mark would make large
	// items — the ones that matter most — permanently unfetchable. The context
	// carries SIGINT, and a server that accepts a connection then says nothing
	// is caught by the header timeout.
	return &http.Client{Transport: &http.Transport{
		ResponseHeaderTimeout: 30 * time.Second,
		Proxy:                 http.ProxyFromEnvironment,
	}}
}

// Sync brings one raw item's directory up to date and reports what it did.
//
// It never removes a file it did not just write. A release that has moved on
// leaves the previous version in place: for a pantry that is correct — the old
// known-good copy is exactly what you want when the new one turns out to be
// broken — and spec.md §8 already ranks "old patch versions" as the first thing
// pressure-plan offers to delete.
func (d Driver) Sync(ctx context.Context, req Request, dest string) drivers.Result {
	start := time.Now()
	res := drivers.Result{Name: req.Name, Path: dest}
	finish := func() drivers.Result {
		res.Duration = time.Since(start)
		return res
	}

	if req.URL == "" {
		// An item with no source is one the pantry holds but cannot fetch:
		// the staged copy of this tool, a file someone placed by hand. Held,
		// it is present, and sync says so rather than failing on every run.
		if size := dirSize(dest); size > 0 {
			res.Action, res.SizeBytes = "present", size
			res.Note = "no source url: kept as it is, never fetched"
			return finish()
		}
		res.Action, res.Err = "skipped", errors.New("no source url")
		return finish()
	}

	want, err := digest.Normalise(req.Checksum)
	if err != nil {
		res.Action, res.Err = "failed", err
		return finish()
	}

	assets, version, err := d.resolve(ctx, req)
	if err != nil {
		// Resolution failing — GitHub unreachable, rate-limited, a release
		// retagged — must not disturb what is already on the disk. Whatever is
		// there is still there, and is reported as present.
		res.Action, res.Err = "failed", err
		res.SizeBytes = dirSize(dest)
		return finish()
	}
	if want != "" && len(assets) != 1 {
		res.Action = "failed"
		res.Err = fmt.Errorf("checksum declared but the source resolves to %d files; "+
			"a single sha256 cannot describe them", len(assets))
		return finish()
	}

	if err := os.MkdirAll(dest, 0o755); err != nil {
		res.Action, res.Err = "failed", err
		return finish()
	}

	var (
		sums       []digest.NamedSum
		problems   []error
		downloaded int
	)
	for _, a := range assets {
		sum, action, err := d.fetch(ctx, a, dest, want)
		if err != nil {
			// One file never fails the item, and one item never fails the run
			// (AGENTS.md principle 7). Everything else in this directory that
			// did arrive is still good and still reported.
			problems = append(problems, fmt.Errorf("%s: %w", a.Name, err))
			continue
		}
		if action == "downloaded" {
			downloaded++
		}
		if sum != "" {
			sums = append(sums, digest.NamedSum{Name: a.Name, SHA256: sum})
		}
	}

	res.SizeBytes = dirSize(dest)
	res.SHA256 = itemDigest(dest, assets, sums)

	if len(problems) == 0 {
		// Only a whole release is that version. Half of one is not.
		res.Version = version
	}

	switch {
	case len(problems) > 0:
		res.Action, res.Err = "failed", errors.Join(problems...)
	case downloaded > 0:
		res.Action = "downloaded"
	default:
		// Every file was already on the shelf. A pantry retains; it does not
		// re-fetch what it already holds.
		res.Action = "present"
	}
	return finish()
}

// itemDigest returns the item's checksum, or empty when it cannot be stated
// honestly.
//
// A digest is only reported when the directory holds exactly the files this run
// accounted for and every one of their sums is known. The alternative — hashing
// whatever is on disk to be sure — would re-read every byte of the pantry on
// every sync, which for the archive this tool is built for means terabytes to
// report a number that has not changed. An empty result leaves the ledger's
// last-known-good checksum alone rather than overwriting it with a guess.
func itemDigest(dest string, assets []asset, sums []digest.NamedSum) string {
	if len(sums) != len(assets) {
		return ""
	}
	onDisk, err := contentNames(dest)
	if err != nil || len(onDisk) != len(assets) {
		return ""
	}
	for _, a := range assets {
		if !onDisk[a.Name] {
			return ""
		}
	}
	return digest.OfFiles(sums)
}

func contentNames(dir string) (map[string]bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, e := range entries {
		if e.IsDir() || digest.IsPartial(e.Name()) {
			continue
		}
		out[e.Name()] = true
	}
	return out, nil
}

// fetch places one asset, returning its sha256 when that is known this run.
//
// A file already on the shelf is left alone and NOT re-hashed: verifying every
// byte of the archive on every sync is `verify --deep`'s job, not a routine
// sync's. The one exception is a declared checksum, which is checked precisely
// because someone wrote it down to be checked.
func (d Driver) fetch(ctx context.Context, a asset, dest, want string) (sum, action string, err error) {
	final := filepath.Join(dest, a.Name)

	if fi, err := os.Stat(final); err == nil && fi.Mode().IsRegular() {
		if want == "" {
			return "", "present", nil
		}
		got, err := digest.File(final)
		if err != nil {
			return "", "", err
		}
		if got != want {
			// Reported, never repaired. Principle 4: one code path in this
			// program removes data and it is not this one. A file whose checksum
			// is wrong may still be the only copy of something, and deciding
			// what to do about it is the curator's call.
			return "", "", fmt.Errorf("checksum mismatch on the copy already here: "+
				"declared %s, on disk %s — left untouched", want, got)
		}
		return got, "present", nil
	}

	part := final + digest.PartialSuffix
	// A checksum somebody wrote down settles what the bytes are, whatever the
	// server calls them.
	if err := d.download(ctx, a, part, want != "" || isPageName(a.Name)); err != nil {
		return "", "", err
	}

	fi, err := os.Stat(part)
	if err != nil {
		return "", "", err
	}
	if a.Size > 0 && fi.Size() != a.Size {
		os.Remove(part)
		return "", "", fmt.Errorf("expected %d bytes, got %d — truncated", a.Size, fi.Size())
	}

	got, err := digest.File(part)
	if err != nil {
		return "", "", err
	}
	if want != "" && got != want {
		// This partial has never been a good copy of anything, and leaving it
		// would make the next run resume a byte range from bytes known to be
		// wrong. The git driver discards a half-written clone for the same
		// reason. Nothing that was ever valid is being removed.
		os.Remove(part)
		return "", "", fmt.Errorf("checksum mismatch: declared %s, downloaded %s — not placed", want, got)
	}

	// Rename last, and only now. Everything above this line happened to a file
	// with a .part suffix, so the item's real path never held a fragment that a
	// scan could mistake for the finished article.
	if err := os.Rename(part, final); err != nil {
		return "", "", err
	}
	syncDir(dest)
	return got, "downloaded", nil
}

// download writes the asset to part, resuming an interrupted attempt when the
// server allows it and starting again cleanly when it does not. A web page is
// refused before anything is written, unless pageOK.
func (d Driver) download(ctx context.Context, a asset, part string, pageOK bool) error {
	return d.downloadFrom(ctx, a, part, pageOK, true)
}

func (d Driver) downloadFrom(ctx context.Context, a asset, part string, pageOK, resume bool) error {
	var have int64
	if fi, err := os.Stat(part); err == nil && resume && fi.Mode().IsRegular() {
		have = fi.Size()
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.URL, nil)
	if err != nil {
		return err
	}
	if have > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", have))
	}
	resp, err := d.client().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	append_ := false
	switch resp.StatusCode {
	case http.StatusPartialContent:
		if have == 0 {
			// Part of a file nobody asked for a part of. There is no saying which.
			return fmt.Errorf("%s: the server sent only part of the file, unasked", masked(a.URL))
		}
		append_ = true
	case http.StatusOK:
		// The server ignored the range and is sending the whole file. Start
		// again rather than appending a second copy onto the first attempt.
		append_ = false
	case http.StatusRequestedRangeNotSatisfiable:
		// The partial is at least as long as the file — a leftover from a
		// different version, or a corrupt resume. Throw it away and refetch on
		// the next pass rather than guessing which bytes are real.
		os.Remove(part)
		return errors.New("the partial download no longer matches the file upstream; discarded, retry")
	default:
		return fmt.Errorf("%s: %s", masked(a.URL), resp.Status)
	}

	body := bufio.NewReaderSize(resp.Body, 512)
	if !pageOK {
		// An error here comes back from the copy below, which says it better.
		head, _ := body.Peek(512)
		if isPage(resp.Header.Get("Content-Type"), head, !append_) {
			if append_ {
				// The rest of a file with the wrong label, or of a page that has
				// taken its place? Only the beginning can tell. What is here
				// already is kept until that has been seen.
				resp.Body.Close()
				return d.downloadFrom(ctx, a, part, pageOK, false)
			}
			return pageError(a.URL, resp.Request.URL)
		}
	}

	flags := os.O_CREATE | os.O_WRONLY
	if append_ {
		flags |= os.O_APPEND
	} else {
		flags |= os.O_TRUNC
	}
	f, err := os.OpenFile(part, flags, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, body); err != nil {
		f.Close()
		// The partial stays: those bytes are good as far as they go, and the
		// next run resumes from them.
		//
		// A full disk is the exception worth explaining rather than deleting
		// for. Keeping the fragment is still right — free space elsewhere and
		// the resume is worth having — but it is also now the thing occupying
		// the last of the disk, and nothing else in the pantry can proceed until
		// somebody deals with it. Principle 4 says this program does not remove
		// data to tidy up, so it says exactly what is there and what the two
		// ways out are.
		return outOfSpace(err, part)
	}
	// Flush before the rename that follows. A survival tool that leaves a
	// zero-length file under the item's real name after a power cut has told a
	// lie that only shows up on the day it matters.
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// isPage reports whether a server is sending a web page. That is what comes back
// from the page a download link is on, from a video site, and from a login that
// got in the way, all with 200 OK. Kept under the item's name, it would be
// recorded as held. head is the first of what it sends, and start is whether
// that is also the first of the file.
//
// Neither the label nor the bytes settle it alone. Servers label files as HTML,
// so what is plainly not text is let through. A README may well begin with an
// HTML tag, so anything labelled as some other text is what it says, and with no
// such label only the opening of a whole HTML document counts.
func isPage(contentType string, head []byte, start bool) bool {
	kind, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		kind, _, _ = strings.Cut(contentType, ";")
		kind = strings.ToLower(strings.TrimSpace(kind))
	}
	if kind == "text/html" || kind == "application/xhtml+xml" {
		return strings.HasPrefix(http.DetectContentType(head), "text/")
	}
	if !start || strings.HasPrefix(kind, "text/") {
		return false
	}
	opening := bytes.ToLower(bytes.TrimSpace(bytes.TrimPrefix(head, []byte("\xef\xbb\xbf"))))
	// A declaration and comments may come first.
	for _, skip := range [][2]string{{"<?xml", "?>"}, {"<!--", "-->"}, {"<!--", "-->"}, {"<!--", "-->"}} {
		if bytes.HasPrefix(opening, []byte(skip[0])) {
			_, opening, _ = bytes.Cut(opening, []byte(skip[1]))
			opening = bytes.TrimSpace(opening)
		}
	}
	if bytes.HasPrefix(opening, []byte("<!doctype html")) {
		return true
	}
	rest, found := bytes.CutPrefix(opening, []byte("<html"))
	return found && (len(rest) == 0 || strings.IndexByte("> \t\r\n/", rest[0]) >= 0) // and not <html-config>
}

// isPageName reports whether a file is meant to be a web page.
func isPageName(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".html", ".htm", ".xhtml", ".shtml", ".mhtml":
		return true
	}
	return false
}

func pageError(asked string, got *url.URL) error {
	where := ""
	if got != nil && got.String() != asked {
		// Only where it is: what follows is often a token, and this gets logged.
		at := url.URL{Scheme: got.Scheme, Host: got.Host, Path: got.Path}
		where = " (it led to " + at.String() + ")"
	}
	return fmt.Errorf("%s is a web page, not a file%s. Nothing was kept. "+
		"Use the address the download link on that page points to", masked(asked), where)
}

// masked is an address from the inventory without the password in it, if it has
// one. The rest is what the owner wrote, and what tells one link from another.
func masked(address string) string {
	if u, err := url.Parse(address); err == nil && u.User != nil {
		return u.Redacted()
	}
	return address
}

// outOfSpace turns ENOSPC into something worth reading on a bad day.
//
// "no space left on device" alone leaves an operator hunting for a file they do
// not know exists, on a disk with no room to do anything else.
func outOfSpace(err error, part string) error {
	if !errors.Is(err, syscall.ENOSPC) {
		return err
	}
	held := "the partial download"
	if fi, statErr := os.Stat(part); statErr == nil {
		held = model.Bytes(fi.Size()) + " of partial download"
	}
	return fmt.Errorf("no space left on device: %s is held at %s — "+
		"delete it to reclaim that space, or free space elsewhere and sync again to resume it",
		held, part)
}

// syncDir flushes a directory entry so a rename survives a power cut. Failure is
// not reported: some filesystems refuse to open a directory for this, and the
// rename has already happened.
func syncDir(dir string) {
	if f, err := os.Open(dir); err == nil {
		f.Sync()
		f.Close()
	}
}

func dirSize(dir string) int64 {
	var total int64
	filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() || digest.IsPartial(path) {
			return nil
		}
		if info, err := e.Info(); err == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}

// safeName rejects anything a remote listing could use to write outside the
// item's own directory. Asset names come from a server; they are data, not
// instructions about where to put things.
func safeName(name string) (string, error) {
	if name == "" || name == "." || name == ".." ||
		strings.ContainsAny(name, `/\`) || strings.HasPrefix(name, ".") {
		return "", fmt.Errorf("asset name %q is not a plain filename", name)
	}
	if digest.IsPartial(name) {
		return "", fmt.Errorf("asset name %q collides with a partial download marker", name)
	}
	return name, nil
}

// urlFilename derives a filename from a URL path.
//
// Deliberately not Content-Disposition: that lets the server choose where its
// bytes land, and this tool writes to a pantry, not to wherever a redirect
// suggests.
func urlFilename(raw, fallback string) string {
	if u, err := url.Parse(raw); err == nil {
		if base := path.Base(u.Path); base != "" && base != "." && base != "/" {
			if name, err := safeName(base); err == nil {
				return name
			}
		}
	}
	return fallback
}
