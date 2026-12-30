package raw

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

// The rest of this package's tests serve JSON written by the same hand that
// wrote the parser, which cannot fail: if `browser_download_url` were spelled
// differently, every one of them would still pass and `sync` would still break
// in the field.
//
// So the shape is checked against a real GitHub response, captured on
// 2026-08-29 from ventoy/Ventoy — the repository the curated inventory actually
// tracks, with the release its file_pattern entries were written for. Refresh it
// by running the live test below with CODE_PANTRY_NET_TESTS=1.

const fixture = "testdata/github-release-ventoy.json"

func serveFixture(t *testing.T) Driver {
	t.Helper()
	body, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatalf("the golden fixture is missing: %v", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return Driver{APIBase: srv.URL}
}

func TestTheParserAgreesWithARealGitHubRelease(t *testing.T) {
	rel, err := serveFixture(t).release(context.Background(), "ventoy", "Ventoy", "")
	if err != nil {
		t.Fatal(err)
	}
	if rel.TagName == "" {
		t.Error("tag_name did not decode — the field GitHub actually sends is named something else")
	}
	if len(rel.Assets) == 0 {
		t.Fatal("assets did not decode from a real response")
	}
	for _, a := range rel.Assets {
		if a.Name == "" || a.URL == "" || a.Size == 0 {
			t.Errorf("asset decoded with an empty field, so one of our json tags is wrong: %+v", a)
		}
	}
}

func TestTheCuratedInventorysPatternsMatchTheRealRelease(t *testing.T) {
	// These two globs are copied verbatim out of inventory.yaml. If GitHub's
	// naming drifts, or the patterns were wrong to begin with, this is where it
	// shows — before the day someone needs the file.
	rel, err := serveFixture(t).release(context.Background(), "ventoy", "Ventoy", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ pattern, want string }{
		{"ventoy-*-linux.tar.gz", "ventoy-1.1.17-linux.tar.gz"},
		{"ventoy-*-livecd.iso", "ventoy-1.1.17-livecd.iso"},
	} {
		got, err := matchAssets(rel, Request{FilePattern: c.pattern})
		if err != nil {
			t.Errorf("%s: %v", c.pattern, err)
			continue
		}
		if len(got) != 1 {
			t.Errorf("%s matched %d assets, want exactly one: %+v", c.pattern, len(got), got)
			continue
		}
		if got[0].Name != c.want {
			t.Errorf("%s matched %q, want %q", c.pattern, got[0].Name, c.want)
		}
		if got[0].Size == 0 {
			t.Errorf("%s matched an asset with no size; the truncation check is inert", c.pattern)
		}
	}
	// The pattern must not sweep up the Windows build or the checksum file.
	got, _ := matchAssets(rel, Request{FilePattern: "ventoy-*-linux.tar.gz"})
	for _, a := range got {
		if a.Name == "sha256.txt" || a.Name == "ventoy-1.1.17-windows.zip" {
			t.Errorf("the linux pattern also matched %s", a.Name)
		}
	}
}

// TestTheFixtureStillMatchesUpstream is the only test in this repository that
// touches the network, and it is opt-in.
//
// A survival tool's suite must pass with no internet, and unauthenticated GitHub
// allows sixty calls an hour — so this never runs in `make test` or CI. Run it
// deliberately, when you want to know whether the fixture has gone stale:
//
//	CODE_PANTRY_NET_TESTS=1 go test ./internal/drivers/raw/ -run FixtureStillMatches
func TestTheFixtureStillMatchesUpstream(t *testing.T) {
	if os.Getenv("CODE_PANTRY_NET_TESTS") != "1" {
		t.Skip("network test; set CODE_PANTRY_NET_TESTS=1 to check the fixture against GitHub")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	live, err := Driver{Token: os.Getenv("GITHUB_TOKEN")}.
		release(ctx, "ventoy", "Ventoy", "")
	if err != nil {
		t.Skipf("GitHub unreachable, which is not a failure of this code: %v", err)
	}

	// Not asserting the tag still matches — releases move, and that is fine.
	// What must not move is the SHAPE: the fields the driver depends on.
	if live.TagName == "" || len(live.Assets) == 0 {
		t.Fatalf("GitHub's release JSON no longer decodes into our struct: %+v", live)
	}
	for _, a := range live.Assets {
		if a.Name == "" || a.URL == "" {
			t.Fatalf("an asset field the driver relies on is now empty: %+v", a)
		}
	}

	var stored ghRelease
	b, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &stored); err != nil {
		t.Fatal(err)
	}
	if stored.TagName != live.TagName {
		t.Logf("the fixture is at %s and upstream is at %s — refresh it with:\n"+
			"  curl -sS -H 'Accept: application/vnd.github+json' \\\n"+
			"    https://api.github.com/repos/ventoy/Ventoy/releases/latest > %s",
			stored.TagName, live.TagName, fixture)
	}
}

func TestAReleaseDownloadURLNamesItsVersion(t *testing.T) {
	for url, want := range map[string]string{
		"https://github.com/jqlang/jq/releases/download/jq-1.8.1/jq-linux-amd64": "jq-1.8.1",
		"https://github.com/jqlang/jq/archive/refs/heads/master.zip":             "",
		"https://example.invalid/a/b/releases/download/v9/thing":                 "",
	} {
		if got := downloadTag(url); got != want {
			t.Errorf("%s: %q, want %q", url, got, want)
		}
	}
}
