package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// PlayerReleaseSource serves the files from one GitHub release to MyGo's
// signed updater. The archive and any deltas must belong to the same release
// as its manifest.
func PlayerReleaseSource(repository string) *playerReleaseSource {
	return &playerReleaseSource{github: newGitHubInstaller(), repository: repository}
}

type playerReleaseSource struct {
	github     githubInstaller
	repository string

	mu         sync.Mutex
	assetSizes map[string]int64
}

type playerUpdateDelta struct {
	From      string `json:"from"`
	URL       string `json:"url"`
	Size      int64  `json:"size"`
	Signature string `json:"signature"`
}

var playerAssetID = regexp.MustCompile(`^[0-9]+$`)

func (s *playerReleaseSource) Manifest(ctx context.Context, _ bool) (io.ReadCloser, error) {
	link, err := parseGitHubLink(s.repository)
	if err != nil {
		return nil, err
	}
	g := s.github
	prefix := strings.TrimSuffix(g.apiBase, "/") + "/repos/" + link.owner + "/" + link.repo + "/releases/"
	token := g.credential(ctx)
	response, err := g.request(ctx, prefix+"latest", token, "application/vnd.github+json")
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	var release struct {
		Tag string `json:"tag_name"`
		githubRelease
	}
	const releaseLimit = 2 << 20
	body, err := io.ReadAll(io.LimitReader(response.Body, releaseLimit+1))
	if err != nil {
		return nil, err
	}
	if len(body) > releaseLimit || json.Unmarshal(body, &release) != nil {
		return nil, errors.New("GitHub 返回的播放器发布信息无效")
	}
	stem := "update-" + g.goos + "-" + g.goarch
	assetsByName := map[string]githubAsset{}
	for _, asset := range release.Assets {
		id, ok := strings.CutPrefix(asset.URL, prefix+"assets/")
		if !ok || !playerAssetID.MatchString(id) {
			continue
		}
		assetsByName[asset.Name] = asset
	}
	manifestAsset, hasManifest := assetsByName[stem+".json"]
	archiveAsset, hasArchive := assetsByName[stem+".tar.gz"]
	if !hasManifest || !hasArchive {
		return nil, fmt.Errorf("GitHub 发布 %s 缺少适用于当前平台的播放器更新包", release.Tag)
	}
	response, err = g.request(ctx, manifestAsset.URL, token, "application/octet-stream")
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	const manifestLimit = 1 << 20
	body, err = io.ReadAll(io.LimitReader(response.Body, manifestLimit+1))
	if err != nil {
		return nil, err
	}
	var manifest struct {
		Version   string              `json:"version"`
		Notes     string              `json:"notes,omitempty"`
		Date      string              `json:"date,omitempty"`
		URL       string              `json:"url"`
		Size      int64               `json:"size"`
		Signature string              `json:"signature"`
		Deltas    []playerUpdateDelta `json:"deltas,omitempty"`
	}
	if len(body) > manifestLimit || json.Unmarshal(body, &manifest) != nil ||
		"v"+manifest.Version != release.Tag || manifest.URL != stem+".tar.gz" || manifest.Size != archiveAsset.Size || manifest.Size <= 0 || manifest.Signature == "" {
		return nil, errors.New("GitHub 播放器更新清单与发布文件不符")
	}
	manifest.URL = archiveAsset.URL

	sizes := map[string]int64{
		archiveAsset.URL: archiveAsset.Size,
	}
	// Resolve any signed delta assets belonging to the exact same release.
	var verifiedDeltas []playerUpdateDelta
	for _, d := range manifest.Deltas {
		if d.From == "" || d.Signature == "" || d.Size <= 0 || !strings.HasPrefix(d.URL, stem+"-from-") || !strings.HasSuffix(d.URL, ".delta") {
			continue
		}
		asset, ok := assetsByName[d.URL]
		if !ok || asset.Size != d.Size {
			continue
		}
		d.URL = asset.URL
		sizes[asset.URL] = asset.Size
		verifiedDeltas = append(verifiedDeltas, d)
	}
	manifest.Deltas = verifiedDeltas

	s.mu.Lock()
	s.assetSizes = sizes
	s.mu.Unlock()

	body, err = json.Marshal(manifest)
	if err != nil {
		return nil, err
	}
	return io.NopCloser(strings.NewReader(string(body))), nil
}

func (s *playerReleaseSource) Open(ctx context.Context, endpoint string) (io.ReadCloser, error) {
	link, err := parseGitHubLink(s.repository)
	if err != nil {
		return nil, err
	}
	prefix := strings.TrimSuffix(s.github.apiBase, "/") + "/repos/" + link.owner + "/" + link.repo + "/releases/assets/"
	id, ok := strings.CutPrefix(endpoint, prefix)
	if !ok || !playerAssetID.MatchString(id) {
		return nil, errors.New("播放器更新文件地址无效")
	}
	s.mu.Lock()
	expectedSize := s.assetSizes[endpoint]
	s.mu.Unlock()

	target := prefix + url.PathEscape(id)
	return s.github.openAssetStream(ctx, target, s.github.credential(ctx), downloadOptions{
		cacheDir:     s.github.cacheDir,
		cacheKey:     target + "|" + strconv.FormatInt(expectedSize, 10),
		expectedSize: expectedSize,
		minRangeSize: s.github.minRangeSize,
		stallTimeout: s.github.stallTimeout,
	})
}
