package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// ReleaseInfo describes one published GitHub release for either the desktop
// player or a source plugin.
type ReleaseInfo struct {
	Tag         string
	Version     string
	PublishedAt string
	Notes       string
	PageURL     string
	DownloadURL string
	IsLatest    bool
}

type githubReleaseListItem struct {
	TagName     string        `json:"tag_name"`
	Draft       bool          `json:"draft"`
	Prerelease  bool          `json:"prerelease"`
	PublishedAt string        `json:"published_at"`
	Body        string        `json:"body"`
	HTMLURL     string        `json:"html_url"`
	Assets      []githubAsset `json:"assets"`
}

// FetchReleaseNotes returns the release body text for a given GitHub tag.
func FetchReleaseNotes(ctx context.Context, repository, tag string) (string, error) {
	return newGitHubInstaller().fetchReleaseNotes(ctx, repository, tag)
}

func (g githubInstaller) fetchReleaseNotes(ctx context.Context, repository, tag string) (string, error) {
	link, err := parseGitHubLink(repository)
	if err != nil {
		return "", err
	}
	tag = strings.TrimSpace(tag)
	if tag == "" {
		return "", errors.New("missing release tag")
	}
	if !strings.HasPrefix(tag, "v") {
		tag = "v" + tag
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/releases/tags/%s", strings.TrimSuffix(g.apiBase, "/"), link.owner, link.repo, tag)
	resp, err := g.request(ctx, endpoint, g.credential(ctx), "application/vnd.github+json")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	var rel githubReleaseListItem
	if err := json.Unmarshal(body, &rel); err != nil {
		return "", err
	}
	return strings.TrimSpace(rel.Body), nil
}

// ProbeLatestPlayerVersion performs a lightweight HEAD request against
// /releases/latest without following redirects. Reading the 302 Location header
// discovers new releases within seconds without consuming GitHub REST API rate limits.
func ProbeLatestPlayerVersion(ctx context.Context, repository string) (string, error) {
	return newGitHubInstaller().probeLatestVersion(ctx, repository)
}

func (g githubInstaller) probeLatestVersion(ctx context.Context, repository string) (string, error) {
	link, err := parseGitHubLink(repository)
	if err != nil {
		return "", err
	}
	base := "https://github.com"
	if g.apiBase != "" && g.apiBase != "https://api.github.com" {
		base = strings.TrimSuffix(g.apiBase, "/")
	}
	endpoint := fmt.Sprintf("%s/%s/%s/releases/latest", base, link.owner, link.repo)
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, endpoint, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "mygo-player-plugin-installer")
	client := *g.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 300 || resp.StatusCode >= 400 {
		return "", fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	loc := strings.TrimSpace(resp.Header.Get("Location"))
	idx := strings.LastIndex(loc, "/releases/tag/")
	if idx < 0 {
		return "", errors.New("release tag not found in redirect")
	}
	tag := strings.TrimSpace(loc[idx+len("/releases/tag/"):])
	if cut := strings.IndexAny(tag, "?#"); cut >= 0 {
		tag = tag[:cut]
	}
	ver := strings.TrimPrefix(tag, "v")
	if _, _, err := parsePluginVersion(ver); err != nil {
		return "", err
	}
	return ver, nil
}

// ListPlayerReleases returns recent GitHub releases of the desktop player
// (including historical versions) that contain an installer/archive for the
// current operating system and architecture.
func ListPlayerReleases(ctx context.Context, repository string, limit int) ([]ReleaseInfo, error) {
	return newGitHubInstaller().listPlayerReleases(ctx, repository, limit)
}

func (g githubInstaller) listPlayerReleases(ctx context.Context, repository string, limit int) ([]ReleaseInfo, error) {
	link, err := parseGitHubLink(repository)
	if err != nil {
		return nil, err
	}
	items, err := g.fetchReleases(ctx, link, limit)
	if err != nil {
		return nil, err
	}
	var out []ReleaseInfo
	for _, rel := range items {
		if rel.Draft || rel.Prerelease {
			continue
		}
		version := strings.TrimPrefix(strings.TrimSpace(rel.TagName), "v")
		if _, _, err := parsePluginVersion(version); err != nil {
			continue
		}
		downloadName := matchPlayerReleaseAsset(rel.Assets, g.goos, g.goarch)
		if downloadName == "" {
			continue
		}
		pageURL := "https://github.com/" + link.owner + "/" + link.repo + "/releases/tag/" + rel.TagName
		downloadURL := "https://github.com/" + link.owner + "/" + link.repo + "/releases/download/" + rel.TagName + "/" + downloadName
		out = append(out, ReleaseInfo{
			Tag:         rel.TagName,
			Version:     version,
			PublishedAt: formatReleaseDate(rel.PublishedAt),
			Notes:       strings.TrimSpace(rel.Body),
			PageURL:     pageURL,
			DownloadURL: downloadURL,
			IsLatest:    len(out) == 0,
		})
	}
	return out, nil
}

func matchPlayerReleaseAsset(assets []githubAsset, goos, goarch string) string {
	var fallback string
	for _, a := range assets {
		lower := strings.ToLower(a.Name)
		switch goos {
		case "darwin":
			if strings.Contains(lower, "macos-"+goarch) && strings.HasSuffix(lower, ".zip") {
				return a.Name
			}
		case "windows":
			if strings.Contains(lower, "windows-"+goarch) && strings.HasSuffix(lower, "-setup.exe") {
				return a.Name
			}
			if strings.Contains(lower, "windows-"+goarch) && strings.HasSuffix(lower, ".zip") {
				fallback = a.Name
			}
		}
		if a.Name == "update-"+goos+"-"+goarch+".tar.gz" && fallback == "" {
			fallback = a.Name
		}
	}
	return fallback
}

// ListPluginReleases returns recent GitHub releases for an installed plugin
// using its saved update source or manifest repository field.
func (m *Manager) ListPluginReleases(ctx context.Context, id string, limit int) ([]ReleaseInfo, error) {
	source := m.UpdateSource(id)
	if source == "" {
		return nil, errors.New("plugin: no GitHub source configured for this plugin")
	}
	return newGitHubInstaller().listPluginReleases(ctx, source, limit)
}

func (g githubInstaller) listPluginReleases(ctx context.Context, repository string, limit int) ([]ReleaseInfo, error) {
	link, err := parseGitHubLink(repository)
	if err != nil {
		return nil, err
	}
	items, err := g.fetchReleases(ctx, link, limit)
	if err != nil {
		return nil, err
	}
	var out []ReleaseInfo
	for _, rel := range items {
		if rel.Draft || rel.Prerelease {
			continue
		}
		version := strings.TrimPrefix(strings.TrimSpace(rel.TagName), "v")
		if _, _, err := parsePluginVersion(version); err != nil {
			continue
		}
		hasAsset := false
		for _, a := range rel.Assets {
			if platformAsset(a.Name, g.goos, g.goarch) {
				hasAsset = true
				break
			}
		}
		if !hasAsset {
			continue
		}
		pageURL := "https://github.com/" + link.owner + "/" + link.repo + "/releases/tag/" + rel.TagName
		out = append(out, ReleaseInfo{
			Tag:         rel.TagName,
			Version:     version,
			PublishedAt: formatReleaseDate(rel.PublishedAt),
			PageURL:     pageURL,
			IsLatest:    len(out) == 0,
		})
	}
	return out, nil
}

// CheckPluginUpdate queries the latest compatible GitHub release for an
// installed plugin and returns it if it is newer than the installed version.
func (m *Manager) CheckPluginUpdate(ctx context.Context, id string) (*ReleaseInfo, error) {
	m.mu.Lock()
	current, ok := m.manifests[id]
	source := m.updateSourceLocked(id)
	m.mu.Unlock()
	if !ok || source == "" {
		return nil, nil
	}
	releases, err := newGitHubInstaller().listPluginReleases(ctx, source, 5)
	if err != nil || len(releases) == 0 {
		return nil, err
	}
	latest := releases[0]
	cmp, err := comparePluginVersions(latest.Version, current.Version)
	if err != nil || cmp <= 0 {
		return nil, nil
	}
	return &latest, nil
}

func (g githubInstaller) fetchReleases(ctx context.Context, link githubLink, limit int) ([]githubReleaseListItem, error) {
	if limit <= 0 || limit > 30 {
		limit = 12
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/releases?per_page=%d", strings.TrimSuffix(g.apiBase, "/"), link.owner, link.repo, limit)
	token := g.credential(ctx)
	resp, err := g.request(ctx, endpoint, token, "application/vnd.github+json")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	const maxListBytes = 4 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxListBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxListBytes {
		return nil, errors.New("GitHub release list too large")
	}
	var items []githubReleaseListItem
	if err := json.Unmarshal(body, &items); err != nil {
		return nil, errors.New("GitHub 返回的版本列表无效")
	}
	return items, nil
}

func formatReleaseDate(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.Local().Format("2006-01-02")
	}
	if len(raw) >= 10 {
		return raw[:10]
	}
	return raw
}
