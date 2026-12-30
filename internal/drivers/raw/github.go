package raw

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
)

// DefaultAPIBase is GitHub's REST API.
const DefaultAPIBase = "https://api.github.com"

// resolve turns one Request into the concrete files to fetch, and the release
// they belong to when the URL or the listing names one.
//
// Three shapes, in order of how much the tool has to know:
//
//   - a URL naming a file, with no pattern: fetch it. The base case, and the one
//     that works for any host at all.
//   - a GitHub repository or release URL with file_pattern or files: ask the API
//     what the release contains and match against it.
//   - a GitHub release listing with neither: refused. Downloading that URL gets
//     an HTML page, and quietly storing a web page as though it were an ISO is
//     the exact failure a pantry cannot afford.
func (d Driver) resolve(ctx context.Context, req Request) ([]asset, string, error) {
	owner, repo, ref, listing := parseGitHubRelease(req.URL)
	wantsMatching := req.FilePattern != "" || len(req.Files) > 0

	if !wantsMatching {
		if listing {
			return nil, "", fmt.Errorf("%s is a release listing, not a file: "+
				"add file_pattern or files to say which assets you want", req.URL)
		}
		return []asset{{Name: urlFilename(req.URL, req.Name), URL: req.URL}}, downloadTag(req.URL), nil
	}
	if !listing {
		return nil, "", fmt.Errorf("file_pattern and files need a GitHub release URL to match against; "+
			"%s is not one", req.URL)
	}

	release, err := d.release(ctx, owner, repo, ref)
	if err != nil {
		return nil, "", err
	}
	assets, err := matchAssets(release, req)
	return assets, release.TagName, err
}

// downloadTag is the tag in a GitHub release-download URL, or empty. Nothing is
// guessed from any other URL: a wrong version is worse than none.
func downloadTag(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || strings.TrimPrefix(strings.ToLower(u.Host), "www.") != "github.com" {
		return ""
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) == 6 && parts[2] == "releases" && parts[3] == "download" {
		return parts[4]
	}
	return ""
}

type ghAsset struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
	URL  string `json:"browser_download_url"`
}

type ghRelease struct {
	TagName string    `json:"tag_name"`
	Assets  []ghAsset `json:"assets"`
}

func (d Driver) apiBase() string {
	if d.APIBase != "" {
		return strings.TrimSuffix(d.APIBase, "/")
	}
	return DefaultAPIBase
}

func (d Driver) release(ctx context.Context, owner, repo, ref string) (*ghRelease, error) {
	endpoint := d.apiBase() + "/repos/" + owner + "/" + repo + "/releases/latest"
	if ref != "" {
		endpoint = d.apiBase() + "/repos/" + owner + "/" + repo + "/releases/tags/" + url.PathEscape(ref)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	if d.Token != "" {
		req.Header.Set("Authorization", "Bearer "+d.Token)
	}

	resp, err := d.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		// Rate limiting is the failure a pantry hits in practice: sixty calls an
		// hour unauthenticated, and every release-tracking item spends one. Say
		// so plainly, with the fix, rather than reporting a bare 403.
		if resp.StatusCode == http.StatusForbidden && resp.Header.Get("X-RateLimit-Remaining") == "0" {
			return nil, errors.New("GitHub API rate limit reached; set GITHUB_TOKEN and run sync again")
		}
		return nil, fmt.Errorf("%s: %s", endpoint, resp.Status)
	}

	// Cap the body: this is parsed before anything has been verified, and a
	// release with thousands of assets should not be able to exhaust memory on
	// the machine trying to recover itself.
	var rel ghRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&rel); err != nil {
		return nil, fmt.Errorf("reading the release listing: %w", err)
	}
	return &rel, nil
}

// matchAssets picks the release assets the item asked for.
//
// Both selectors are strict about coming up empty. "files" names things by hand,
// so a name that is not there is a change upstream the curator needs to know
// about — netboot.xyz dropping menus.tar.gz would otherwise leave a locally
// mirrored setup with no menu tree and nothing said about it.
func matchAssets(rel *ghRelease, req Request) ([]asset, error) {
	byName := make(map[string]ghAsset, len(rel.Assets))
	for _, a := range rel.Assets {
		byName[a.Name] = a
	}

	var out []asset
	seen := map[string]bool{}
	add := func(a ghAsset) error {
		name, err := safeName(a.Name)
		if err != nil {
			return err
		}
		if seen[name] {
			return nil
		}
		seen[name] = true
		out = append(out, asset{Name: name, URL: a.URL, Size: a.Size})
		return nil
	}

	var missing []string
	for _, want := range req.Files {
		a, ok := byName[want]
		if !ok {
			missing = append(missing, want)
			continue
		}
		if err := add(a); err != nil {
			return nil, err
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("release %s has no asset named %s",
			rel.TagName, strings.Join(missing, ", "))
	}

	if req.FilePattern != "" {
		matched := 0
		for _, a := range rel.Assets {
			ok, err := path.Match(req.FilePattern, a.Name)
			if err != nil {
				return nil, fmt.Errorf("file_pattern %q is not a valid glob: %w", req.FilePattern, err)
			}
			if !ok {
				continue
			}
			matched++
			if err := add(a); err != nil {
				return nil, err
			}
		}
		if matched == 0 {
			return nil, fmt.Errorf("no asset in release %s matches %q", rel.TagName, req.FilePattern)
		}
	}

	if len(out) == 0 {
		return nil, fmt.Errorf("release %s matched nothing", rel.TagName)
	}
	return out, nil
}

// parseGitHubRelease recognises the URLs a curated inventory actually contains
// and reports which release they name.
//
// ref is empty for "the latest release". listing is false for anything that is
// already a file — a /releases/download/ URL points straight at an asset and
// needs no API call, which also means an item pinned to one exact file keeps
// working when the API is unreachable.
func parseGitHubRelease(raw string) (owner, repo, ref string, listing bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" {
		return "", "", "", false
	}
	if host := strings.TrimPrefix(strings.ToLower(u.Host), "www."); host != "github.com" {
		return "", "", "", false
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return "", "", "", false
	}
	owner, repo = parts[0], strings.TrimSuffix(parts[1], ".git")
	rest := parts[2:]

	switch {
	case len(rest) == 0:
		// A bare repository URL. This is how an asset with no url of its own
		// resolves: through its source_repo's clone URL.
		return owner, repo, "", true
	case rest[0] != "releases":
		return "", "", "", false
	case len(rest) == 1, len(rest) == 2 && rest[1] == "latest":
		return owner, repo, "", true
	case len(rest) == 3 && rest[1] == "tag":
		return owner, repo, rest[2], true
	}
	// /releases/download/<tag>/<file> and anything else: not a listing.
	return "", "", "", false
}
