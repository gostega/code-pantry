package raw

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// Nothing in this file reaches the network. A driver test that quietly hit
// github.com would be slow, flaky, and would stop proving anything the day the
// release it happened to pick moved on.

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// server is a stand-in for GitHub: a release listing and the assets it names.
type server struct {
	*httptest.Server
	mu sync.Mutex
	// rangeRequests counts how many GETs arrived asking to resume.
	rangeRequests int
	// ignoreRange makes the server answer 200 with the whole body even when a
	// range was asked for — plenty of real servers and proxies do.
	ignoreRange bool
	// truncateAt, when positive, closes the connection after that many bytes.
	truncateAt int
	// fail makes every request return 500.
	fail bool
	// failAsset makes one named asset unfetchable while the rest still work.
	failAsset map[string]bool
	// sizeOverride makes the listing report a size the download does not
	// deliver, which is how a truncation looks when the connection closes
	// cleanly and only the numbers disagree.
	sizeOverride map[string]int64
	// assets maps a filename to its bytes.
	assets map[string][]byte
	// tag is the release name reported.
	tag string
}

func newServer(t *testing.T, assets map[string][]byte) *server {
	t.Helper()
	s := &server{
		assets:       assets,
		tag:          "v1.2.3",
		failAsset:    map[string]bool{},
		sizeOverride: map[string]int64{},
	}
	mux := http.NewServeMux()

	mux.HandleFunc("/repos/", func(w http.ResponseWriter, r *http.Request) {
		if s.fail {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		rel := ghRelease{TagName: s.tag}
		for name, body := range s.assets {
			size := int64(len(body))
			if override, ok := s.sizeOverride[name]; ok {
				size = override
			}
			rel.Assets = append(rel.Assets, ghAsset{
				Name: name, Size: size, URL: s.URL + "/dl/" + name,
			})
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(rel)
	})

	mux.HandleFunc("/dl/", func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/dl/")
		body, ok := s.assets[name]
		if !ok {
			http.NotFound(w, r)
			return
		}
		s.mu.Lock()
		if r.Header.Get("Range") != "" {
			s.rangeRequests++
		}
		ignore, truncate := s.ignoreRange, s.truncateAt
		fail := s.fail || s.failAsset[name]
		s.mu.Unlock()

		if fail {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if truncate > 0 {
			// Promise the whole file, deliver part of it, then hang up. This is
			// what an interrupted download actually looks like from the client.
			w.Header().Set("Content-Length", fmt.Sprint(len(body)))
			w.WriteHeader(http.StatusOK)
			w.Write(body[:truncate])
			http.NewResponseController(w).Flush()
			return
		}
		if ignore {
			w.Header().Set("Content-Length", fmt.Sprint(len(body)))
			w.Write(body)
			return
		}
		// ServeContent gives us honest Range handling for free.
		http.ServeContent(w, r, name, time.Unix(0, 0), strings.NewReader(string(body)))
	})

	s.Server = httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

func (s *server) driver() Driver { return Driver{APIBase: s.URL} }

func read(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}
	return b
}

// ---------------------------------------------------------------- AC#1, AC#2

func TestPlainURLLandsUnderTheItemPathWithItsChecksumRecorded(t *testing.T) {
	body := []byte("a proxmox iso, if you squint")
	s := newServer(t, map[string][]byte{"proxmox-ve.iso": body})
	dest := filepath.Join(t.TempDir(), "critical-assets", "proxmox-ve-iso")

	r := s.driver().Sync(context.Background(), Request{
		Name: "proxmox-ve-iso",
		URL:  s.URL + "/dl/proxmox-ve.iso",
	}, dest)

	if r.Err != nil || r.Action != "downloaded" {
		t.Fatalf("Sync = %s, %v", r.Action, r.Err)
	}
	// The upstream filename survives, which is what someone reading the drive
	// with no binary has to go on.
	if got := read(t, filepath.Join(dest, "proxmox-ve.iso")); string(got) != string(body) {
		t.Errorf("file content = %q", got)
	}
	if r.SHA256 != sum(body) {
		t.Errorf("SHA256 = %q, want the file's own sum %q", r.SHA256, sum(body))
	}
	if r.SizeBytes != int64(len(body)) {
		t.Errorf("SizeBytes = %d, want %d", r.SizeBytes, len(body))
	}
}

// ---------------------------------------------------------------------- AC#3

func TestDeclaredChecksumMismatchFailsTheItemAndPlacesNothing(t *testing.T) {
	body := []byte("not what was promised")
	s := newServer(t, map[string][]byte{"thing.bin": body})
	dest := filepath.Join(t.TempDir(), "thing")

	r := s.driver().Sync(context.Background(), Request{
		Name:     "thing",
		URL:      s.URL + "/dl/thing.bin",
		Checksum: "sha256:" + sum([]byte("what was promised")),
	}, dest)

	if r.Err == nil {
		t.Fatal("a checksum mismatch was accepted")
	}
	if r.Action != "failed" {
		t.Errorf("action = %q, want failed", r.Action)
	}
	// The unverified bytes must never occupy the item's real path.
	if _, err := os.Stat(filepath.Join(dest, "thing.bin")); err == nil {
		t.Error("a file that failed its checksum was placed anyway")
	}
}

func TestDeclaredChecksumMatchIsAccepted(t *testing.T) {
	body := []byte("exactly right")
	s := newServer(t, map[string][]byte{"thing.bin": body})
	dest := filepath.Join(t.TempDir(), "thing")

	r := s.driver().Sync(context.Background(), Request{
		Name: "thing", URL: s.URL + "/dl/thing.bin", Checksum: sum(body),
	}, dest)
	if r.Err != nil {
		t.Fatalf("a matching checksum was rejected: %v", r.Err)
	}
	if r.SHA256 != sum(body) {
		t.Errorf("SHA256 = %q", r.SHA256)
	}
}

func TestChecksumMismatchOnTheCopyAlreadyHereDoesNotDeleteIt(t *testing.T) {
	// AGENTS.md principle 4: one code path in this program removes data, and it
	// is armed hard-mirror. A file whose checksum is wrong may still be the only
	// copy of something in existence.
	body := []byte("whatever this is")
	s := newServer(t, map[string][]byte{"thing.bin": body})
	dest := t.TempDir()
	onDisk := filepath.Join(dest, "thing.bin")
	os.WriteFile(onDisk, []byte("something else entirely"), 0o644)

	r := s.driver().Sync(context.Background(), Request{
		Name: "thing", URL: s.URL + "/dl/thing.bin", Checksum: sum(body),
	}, dest)

	if r.Err == nil {
		t.Fatal("the mismatch was not reported")
	}
	if got := read(t, onDisk); string(got) != "something else entirely" {
		t.Error("the tool removed or overwrote a file that failed its checksum")
	}
}

func TestASingleChecksumCannotDescribeAMultiFileItem(t *testing.T) {
	s := newServer(t, map[string][]byte{"a.efi": []byte("a"), "b.img": []byte("b")})
	dest := t.TempDir()

	r := s.driver().Sync(context.Background(), Request{
		Name:     "boot-artifacts",
		URL:      "https://github.com/o/r/releases/latest",
		Files:    []string{"a.efi", "b.img"},
		Checksum: sum([]byte("a")),
	}, dest)

	if r.Err == nil {
		t.Fatal("a single declared checksum was accepted for a two-file item")
	}
	if !strings.Contains(r.Err.Error(), "2 files") {
		t.Errorf("the error should say how many files it found: %v", r.Err)
	}
}

// ---------------------------------------------------------------------- AC#4

func TestAnInterruptedDownloadResumes(t *testing.T) {
	body := []byte(strings.Repeat("mirror-worthy bytes. ", 200))
	s := newServer(t, map[string][]byte{"big.iso": body})
	dest := t.TempDir()

	// A previous run got a third of the way and stopped.
	part := filepath.Join(dest, "big.iso.part")
	os.WriteFile(part, body[:len(body)/3], 0o644)

	r := s.driver().Sync(context.Background(), Request{
		Name: "big", URL: s.URL + "/dl/big.iso",
	}, dest)
	if r.Err != nil {
		t.Fatalf("resume failed: %v", r.Err)
	}
	if s.rangeRequests == 0 {
		t.Error("the leftover partial was ignored — the whole file was refetched")
	}
	if got := read(t, filepath.Join(dest, "big.iso")); string(got) != string(body) {
		t.Errorf("resumed file is %d bytes, want %d", len(got), len(body))
	}
	if r.SHA256 != sum(body) {
		t.Errorf("SHA256 = %q, want %q — the resumed prefix was not hashed", r.SHA256, sum(body))
	}
	if _, err := os.Stat(part); err == nil {
		t.Error("the .part file outlived the download")
	}
}

func TestAServerThatIgnoresRangeRestartsCleanlyRatherThanDoublingUp(t *testing.T) {
	body := []byte(strings.Repeat("xyz", 300))
	s := newServer(t, map[string][]byte{"big.iso": body})
	s.ignoreRange = true
	dest := t.TempDir()
	os.WriteFile(filepath.Join(dest, "big.iso.part"), body[:100], 0o644)

	r := s.driver().Sync(context.Background(), Request{
		Name: "big", URL: s.URL + "/dl/big.iso",
	}, dest)
	if r.Err != nil {
		t.Fatalf("restart failed: %v", r.Err)
	}
	// The failure this guards against is appending a whole second copy onto the
	// leftover prefix and calling the result a download.
	if got := read(t, filepath.Join(dest, "big.iso")); string(got) != string(body) {
		t.Errorf("restarted file is %d bytes, want %d", len(got), len(body))
	}
}

func TestATruncatedTransferNeverOccupiesTheItemPath(t *testing.T) {
	// The hazard this whole .part dance exists for: a scan finding a half-written
	// ISO at the item's real path, hashing it, and recording in the ledger that
	// the item is present — with a checksum that can never match.
	body := []byte(strings.Repeat("data", 500))
	s := newServer(t, map[string][]byte{"big.iso": body})
	s.truncateAt = 400
	dest := t.TempDir()

	r := s.driver().Sync(context.Background(), Request{
		Name: "big", URL: s.URL + "/dl/big.iso",
	}, dest)
	if r.Err == nil {
		t.Fatal("a truncated transfer was reported as success")
	}
	if _, err := os.Stat(filepath.Join(dest, "big.iso")); err == nil {
		t.Fatal("a truncated file is sitting at the item's real path")
	}
	// The fragment is kept, under a name nothing mistakes for content, so the
	// next run can resume from it.
	if fi, err := os.Stat(filepath.Join(dest, "big.iso.part")); err != nil {
		t.Error("the partial was discarded; the next run has to start over")
	} else if fi.Size() != 400 {
		t.Errorf("partial is %d bytes, want the 400 that arrived", fi.Size())
	}
}

func TestAShortFileIsRejectedEvenWhenTheTransferEndsCleanly(t *testing.T) {
	// A listing that says 900 bytes against a body that stops at 400 is
	// truncated, however politely the connection closed. Only the numbers
	// disagree, so nothing but the size check catches it.
	s := newServer(t, map[string][]byte{"big.iso": []byte(strings.Repeat("data", 100))})
	s.sizeOverride["big.iso"] = 900
	dest := t.TempDir()

	r := s.driver().Sync(context.Background(), Request{
		Name: "big", URL: "https://github.com/o/r/releases/latest",
		Files: []string{"big.iso"},
	}, dest)

	if r.Err == nil || !strings.Contains(r.Err.Error(), "truncated") {
		t.Fatalf("a short file was accepted: %s, %v", r.Action, r.Err)
	}
	if _, err := os.Stat(filepath.Join(dest, "big.iso")); err == nil {
		t.Error("the short file was placed at the item path")
	}
}

// ---------------------------------------------------------------------- AC#5

func TestFilePatternResolvesAgainstAGitHubRelease(t *testing.T) {
	// The shape the curated inventory actually uses: ventoy-*-linux.tar.gz
	// against https://github.com/ventoy/Ventoy/releases/latest.
	want := []byte("the actual usable ventoy")
	s := newServer(t, map[string][]byte{
		"ventoy-1.1.17-linux.tar.gz": want,
		"ventoy-1.1.17-windows.zip":  []byte("wrong platform"),
		"ventoy-1.1.17-livecd.iso":   []byte("wrong artifact"),
	})
	dest := t.TempDir()

	r := s.driver().Sync(context.Background(), Request{
		Name:        "ventoy-linux-tarball",
		URL:         "https://github.com/ventoy/Ventoy/releases/latest",
		FilePattern: "ventoy-*-linux.tar.gz",
	}, dest)

	if r.Err != nil {
		t.Fatalf("Sync: %v", r.Err)
	}
	if got := read(t, filepath.Join(dest, "ventoy-1.1.17-linux.tar.gz")); string(got) != string(want) {
		t.Errorf("content = %q", got)
	}
	// The version stays in the filename. It is how a human holding the drive
	// knows which Ventoy they have.
	entries, _ := os.ReadDir(dest)
	if len(entries) != 1 {
		t.Errorf("the pattern pulled in %d files, want just the linux tarball", len(entries))
	}
}

func TestAnAssetWithNoURLOfItsOwnResolvesThroughItsRepo(t *testing.T) {
	// ventoy-livecd-iso carries a file_pattern and no url; the caller passes the
	// repo's clone URL, and a bare repository URL means "the latest release".
	want := []byte("live cd")
	s := newServer(t, map[string][]byte{"ventoy-1.1.17-livecd.iso": want})
	dest := t.TempDir()

	r := s.driver().Sync(context.Background(), Request{
		Name:        "ventoy-livecd-iso",
		URL:         "https://github.com/ventoy/Ventoy.git",
		FilePattern: "ventoy-*-livecd.iso",
	}, dest)
	if r.Err != nil {
		t.Fatalf("a .git clone URL did not resolve to a release: %v", r.Err)
	}
	if got := read(t, filepath.Join(dest, "ventoy-1.1.17-livecd.iso")); string(got) != string(want) {
		t.Errorf("content = %q", got)
	}
}

func TestFilesListResolvesEveryNamedAsset(t *testing.T) {
	assets := map[string][]byte{
		"netboot.xyz.iso":           []byte("iso"),
		"netboot.xyz.efi":           []byte("efi"),
		"netboot.xyz.kpxe":          []byte("kpxe"),
		"netboot.xyz-multiarch.img": []byte("img"),
		"menus.tar.gz":              []byte("the menu tree"),
		"something-else.txt":        []byte("not asked for"),
	}
	s := newServer(t, assets)
	dest := t.TempDir()

	req := Request{
		Name:  "netbootxyz-boot-artifacts",
		URL:   "https://github.com/netbootxyz/netboot.xyz/releases/latest",
		Files: []string{"netboot.xyz.iso", "netboot.xyz.efi", "netboot.xyz.kpxe", "netboot.xyz-multiarch.img", "menus.tar.gz"},
	}
	r := s.driver().Sync(context.Background(), req, dest)
	if r.Err != nil {
		t.Fatalf("Sync: %v", r.Err)
	}
	for _, name := range req.Files {
		if got := read(t, filepath.Join(dest, name)); string(got) != string(assets[name]) {
			t.Errorf("%s = %q", name, got)
		}
	}
	if _, err := os.Stat(filepath.Join(dest, "something-else.txt")); err == nil {
		t.Error("an asset nobody asked for was downloaded")
	}
	// Several files, so the item's digest is the manifest hash, not any one sum.
	if r.SHA256 == "" {
		t.Error("a multi-file item still needs a digest in the ledger")
	}
}

func TestAnAssetThatVanishedUpstreamIsReportedByName(t *testing.T) {
	// netboot.xyz dropping menus.tar.gz would leave a locally mirrored setup
	// with no menu tree. Saying nothing about it is the failure.
	s := newServer(t, map[string][]byte{"netboot.xyz.iso": []byte("iso")})
	r := s.driver().Sync(context.Background(), Request{
		Name:  "netbootxyz-boot-artifacts",
		URL:   "https://github.com/netbootxyz/netboot.xyz/releases/latest",
		Files: []string{"netboot.xyz.iso", "menus.tar.gz"},
	}, t.TempDir())

	if r.Err == nil {
		t.Fatal("a missing named asset was not reported")
	}
	if !strings.Contains(r.Err.Error(), "menus.tar.gz") {
		t.Errorf("the error must name what is missing: %v", r.Err)
	}
}

func TestAPatternMatchingNothingIsAnError(t *testing.T) {
	s := newServer(t, map[string][]byte{"ventoy-1.1.17-windows.zip": []byte("x")})
	r := s.driver().Sync(context.Background(), Request{
		Name: "v", URL: "https://github.com/ventoy/Ventoy/releases/latest",
		FilePattern: "ventoy-*-linux.tar.gz",
	}, t.TempDir())
	if r.Err == nil {
		t.Fatal("a pattern matching nothing was treated as success")
	}
}

func TestAReleaseListingWithNoSelectorIsRefused(t *testing.T) {
	// Downloading that URL gets an HTML page. Storing a web page as though it
	// were an ISO is the exact failure a pantry cannot afford.
	s := newServer(t, nil)
	r := s.driver().Sync(context.Background(), Request{
		Name: "v", URL: "https://github.com/ventoy/Ventoy/releases/latest",
	}, t.TempDir())
	if r.Err == nil {
		t.Fatal("a release listing was downloaded as though it were a file")
	}
	if !strings.Contains(r.Err.Error(), "file_pattern") {
		t.Errorf("the error should say what to add: %v", r.Err)
	}
}

func TestAPinnedDownloadURLNeedsNoAPICall(t *testing.T) {
	// /releases/download/<tag>/<file> already names the file, so an item pinned
	// that way keeps working when the API is unreachable or rate-limited.
	if _, _, _, listing := parseGitHubRelease(
		"https://github.com/o/r/releases/download/v1.0.0/thing.iso"); listing {
		t.Error("a direct asset URL was treated as a listing needing the API")
	}
}

func TestPatternSelectorsNeedAGitHubRelease(t *testing.T) {
	s := newServer(t, nil)
	r := s.driver().Sync(context.Background(), Request{
		Name: "v", URL: "https://example.com/downloads/", FilePattern: "*.iso",
	}, t.TempDir())
	if r.Err == nil {
		t.Fatal("a pattern against a non-GitHub URL was accepted")
	}
}

func TestAssetNamesFromTheServerCannotEscapeTheItemDirectory(t *testing.T) {
	// Asset names are data from a remote listing, not instructions about where
	// to write.
	for _, bad := range []string{"../escaped", "sub/dir", `back\slash`, ".hidden", "x.part"} {
		if _, err := safeName(bad); err == nil {
			t.Errorf("safeName(%q) was accepted", bad)
		}
	}
}

// ---------------------------------------------------------------------- AC#6

func TestAFailureLeavesThePreviouslyGoodCopyUntouched(t *testing.T) {
	good := []byte("the copy that already worked")
	s := newServer(t, map[string][]byte{"a.bin": good, "b.bin": []byte("second")})
	dest := t.TempDir()

	// First pass: both land.
	first := s.driver().Sync(context.Background(), Request{
		Name: "pair", URL: "https://github.com/o/r/releases/latest",
		Files: []string{"a.bin", "b.bin"},
	}, dest)
	if first.Err != nil {
		t.Fatalf("first sync: %v", first.Err)
	}

	// Upstream goes down completely.
	s.fail = true
	second := s.driver().Sync(context.Background(), Request{
		Name: "pair", URL: "https://github.com/o/r/releases/latest",
		Files: []string{"a.bin", "b.bin"},
	}, dest)

	if second.Err == nil {
		t.Fatal("an unreachable upstream was reported as success")
	}
	if got := read(t, filepath.Join(dest, "a.bin")); string(got) != string(good) {
		t.Error("a failed sync damaged the copy that was already good")
	}
	if second.SizeBytes == 0 {
		t.Error("a failed sync should still report the bytes that are on the shelf")
	}
}

func TestOneBadAssetDoesNotCostTheItemTheOthers(t *testing.T) {
	// AGENTS.md principle 7, at file granularity: b.bin failing must not take
	// a.bin with it, and it must not stop the item being reported at all.
	s := newServer(t, map[string][]byte{"a.bin": []byte("fine"), "b.bin": []byte("also fine")})
	s.failAsset["b.bin"] = true
	dest := t.TempDir()

	r := s.driver().Sync(context.Background(), Request{
		Name: "pair", URL: "https://github.com/o/r/releases/latest",
		Files: []string{"a.bin", "b.bin"},
	}, dest)

	if r.Err == nil {
		t.Fatal("the failing asset was not reported")
	}
	if !strings.Contains(r.Err.Error(), "b.bin") {
		t.Errorf("the error must name the file that failed: %v", r.Err)
	}
	if got := read(t, filepath.Join(dest, "a.bin")); string(got) != "fine" {
		t.Error("the healthy file was lost because a sibling failed")
	}
	// Only some of the files are accounted for, so the item has no honest
	// digest — and reporting a partial one would overwrite a good ledger entry.
	if r.SHA256 != "" {
		t.Errorf("SHA256 = %q; an incomplete item must not claim a digest", r.SHA256)
	}
}

// -------------------------------------------------------------------- retain

func TestAFileAlreadyOnTheShelfIsNotRefetched(t *testing.T) {
	// A pantry retains. Re-downloading terabytes on every sync to learn nothing
	// is not a freshness guarantee, it is a bandwidth bill.
	body := []byte("already here")
	s := newServer(t, map[string][]byte{"thing.bin": body})
	dest := t.TempDir()
	req := Request{Name: "thing", URL: s.URL + "/dl/thing.bin"}

	if r := s.driver().Sync(context.Background(), req, dest); r.Action != "downloaded" {
		t.Fatalf("first sync = %s, %v", r.Action, r.Err)
	}
	// Make the server hand back something different, so a refetch would show.
	s.assets["thing.bin"] = []byte("a different thing entirely")

	r := s.driver().Sync(context.Background(), req, dest)
	if r.Action != "present" {
		t.Errorf("second sync = %q, want present", r.Action)
	}
	if got := read(t, filepath.Join(dest, "thing.bin")); string(got) != string(body) {
		t.Error("a retained file was silently replaced")
	}
}

func TestNoSourceURLIsSkippedNotFailed(t *testing.T) {
	// Mirrors the git driver: nothing to do is not the same as something wrong.
	r := Driver{}.Sync(context.Background(), Request{Name: "x"}, t.TempDir())
	if r.Action != "skipped" {
		t.Errorf("action = %q, want skipped", r.Action)
	}
}

func TestAnUnparseableChecksumFailsBeforeAnyBytesMove(t *testing.T) {
	s := newServer(t, map[string][]byte{"thing.bin": []byte("x")})
	dest := t.TempDir()
	r := s.driver().Sync(context.Background(), Request{
		Name: "thing", URL: s.URL + "/dl/thing.bin", Checksum: "md5:abc",
	}, dest)
	if r.Err == nil {
		t.Fatal("a checksum the tool cannot verify was accepted")
	}
	if entries, _ := os.ReadDir(dest); len(entries) != 0 {
		t.Error("bytes were fetched despite an unusable checksum")
	}
}

func TestGitHubURLShapes(t *testing.T) {
	cases := []struct {
		url              string
		owner, repo, ref string
		listing          bool
	}{
		{"https://github.com/o/r", "o", "r", "", true},
		{"https://github.com/o/r.git", "o", "r", "", true},
		{"https://github.com/o/r/releases", "o", "r", "", true},
		{"https://github.com/o/r/releases/latest", "o", "r", "", true},
		{"https://github.com/o/r/releases/tag/v1.2.3", "o", "r", "v1.2.3", true},
		{"https://github.com/o/r/releases/download/v1/f.iso", "", "", "", false},
		{"https://example.com/o/r/releases/latest", "", "", "", false},
		{"http://github.com/o/r", "", "", "", false},
		{"https://github.com/o", "", "", "", false},
	}
	for _, c := range cases {
		o, rp, ref, listing := parseGitHubRelease(c.url)
		if o != c.owner || rp != c.repo || ref != c.ref || listing != c.listing {
			t.Errorf("parseGitHubRelease(%s) = %q,%q,%q,%v; want %q,%q,%q,%v",
				c.url, o, rp, ref, listing, c.owner, c.repo, c.ref, c.listing)
		}
	}
}

// #12. An item with no source that the pantry already holds — the staged copy
// of this tool — is present, not a failure on every sync.
func TestNoSourceURLButHeldIsPresent(t *testing.T) {
	dest := t.TempDir()
	if err := os.WriteFile(filepath.Join(dest, "code-pantry-v1"), []byte("binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	r := Driver{}.Sync(context.Background(), Request{Name: "code-pantry"}, dest)
	if r.Action != "present" || r.Err != nil {
		t.Fatalf("action = %q, err = %v; want present, no error", r.Action, r.Err)
	}
	if r.SizeBytes != int64(len("binary")) {
		t.Errorf("size = %d, want %d", r.SizeBytes, len("binary"))
	}
	if got := read(t, filepath.Join(dest, "code-pantry-v1")); string(got) != "binary" {
		t.Error("a held file was touched")
	}
}
