// desktop-update prepares the signed manifest, full archive, and optional
// delta updates consumed by MyGo.
package main

import (
	"archive/tar"
	"bytes"
	"compress/flate"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

const (
	deltaMagic    = "mygo delta 1\n"
	stapledTicket = "Contents/CodeResources"
	mygoFileList  = ".mygo-files"
)

type updateManifest struct {
	Version   string        `json:"version"`
	Date      string        `json:"date"`
	URL       string        `json:"url"`
	Size      int64         `json:"size"`
	Signature string        `json:"signature"`
	Deltas    []updateDelta `json:"deltas,omitempty"`
}

type updateDelta struct {
	From      string `json:"from"`
	URL       string `json:"url"`
	Size      int64  `json:"size"`
	Signature string `json:"signature"`
}

type deltaIndex struct {
	From    string       `json:"from"`
	Version string       `json:"version"`
	Entries []deltaEntry `json:"entries"`
}

type deltaEntry struct {
	Path   string `json:"path"`
	Dir    bool   `json:"dir,omitempty"`
	Link   string `json:"link,omitempty"`
	Mode   uint32 `json:"mode,omitempty"`
	Size   int64  `json:"size,omitempty"`
	SHA256 string `json:"sha256,omitempty"`
	From   string `json:"from,omitempty"`
	Data   int64  `json:"data,omitempty"`
}

type previousSpec struct {
	version string
	source  string // directory or .tar.gz archive
}

func main() {
	log.SetFlags(0)
	args := os.Args[1:]
	var err error
	switch {
	case len(args) == 2 && args[0] == "keygen":
		err = keygen(args[1])
	case len(args) >= 4:
		var prevs []previousSpec
		for i := 4; i < len(args); i++ {
			if args[i] == "--prev" && i+1 < len(args) {
				i++
				if spec, ok := parsePreviousSpec(args[i]); ok {
					prevs = append(prevs, spec)
				}
			}
		}
		for _, entry := range splitPreviousEnv(os.Getenv("MYGO_PLAYER_UPDATE_PREVIOUS")) {
			if spec, ok := parsePreviousSpec(entry); ok {
				prevs = append(prevs, spec)
			}
		}
		err = pack(args[0], args[1], args[2], args[3], prevs)
	default:
		err = errors.New("usage: desktop-update keygen KEY_FILE | PLATFORM VERSION APP_PATH OUTPUT_DIR [--prev VER=PATH]...")
	}
	if err != nil {
		log.Fatal(err)
	}
}

func splitPreviousEnv(raw string) []string {
	return strings.FieldsFunc(raw, func(r rune) bool {
		return r == '\n' || r == ';'
	})
}

func parsePreviousSpec(raw string) (previousSpec, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return previousSpec{}, false
	}
	ver, src, ok := strings.Cut(raw, "=")
	ver = strings.TrimPrefix(strings.TrimSpace(ver), "v")
	src = strings.TrimSpace(src)
	if !ok || ver == "" || src == "" {
		return previousSpec{}, false
	}
	return previousSpec{version: ver, source: src}, true
}

func keygen(filename string) error {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filename, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, writeErr := fmt.Fprintln(f, base64.StdEncoding.EncodeToString(private))
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return err
	}
	fmt.Println(base64.StdEncoding.EncodeToString(public))
	return nil
}

func pack(platform, version, app, output string, prevs []previousSpec) error {
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(os.Getenv("MYGO_PLAYER_UPDATE_PRIVATE_KEY")))
	if err != nil || len(key) != ed25519.PrivateKeySize {
		return errors.New("invalid MYGO_PLAYER_UPDATE_PRIVATE_KEY")
	}
	private := ed25519.NewKeyFromSeed(key[:ed25519.SeedSize])
	public := base64.StdEncoding.EncodeToString(private.Public().(ed25519.PublicKey))
	if public != os.Getenv("MYGO_PLAYER_UPDATE_PUBLIC_KEY") {
		return errors.New("desktop update signing key does not match MYGO_PLAYER_UPDATE_PUBLIC_KEY")
	}
	stem := "update-" + platform
	name := stem + ".tar.gz"
	f, err := os.CreateTemp(output, ".update-*.tar.gz")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	digest := sha256.New()
	gz, err := gzip.NewWriterLevel(io.MultiWriter(f, digest), gzip.BestCompression)
	if err != nil {
		_ = f.Close()
		return err
	}
	archive := tar.NewWriter(gz)
	root := app
	if platform == "darwin-arm64" {
		root = filepath.Dir(app)
	}
	walkErr := filepath.WalkDir(app, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == root || (platform == "windows-amd64" && p == filepath.Join(root, "MicrosoftEdgeWebview2Setup.exe")) {
			return nil
		}
		return addFile(archive, root, p, d)
	})
	if err := errors.Join(walkErr, archive.Close(), gz.Close(), f.Close()); err != nil {
		return err
	}
	info, err := os.Stat(f.Name())
	if err != nil {
		return err
	}
	archiveSize := info.Size()

	var deltas []updateDelta
	seenFrom := map[string]bool{}
	for _, prev := range prevs {
		if prev.version == "" || prev.version == version || seenFrom[prev.version] {
			continue
		}
		seenFrom[prev.version] = true
		d, err := buildDelta(platform, prev, version, app, output, archiveSize, private)
		if err != nil {
			log.Printf("desktop-update: skipping delta from %s: %v", prev.version, err)
			continue
		}
		if d != nil {
			deltas = append(deltas, *d)
			log.Printf("desktop-update: %s delta from %s: %d bytes (full archive: %d bytes, %.1f%% smaller)",
				platform, prev.version, d.Size, archiveSize, 100*(1-float64(d.Size)/float64(archiveSize)))
		}
	}

	manifest := updateManifest{
		Version:   version,
		Date:      time.Now().UTC().Format(time.RFC3339),
		URL:       name,
		Size:      archiveSize,
		Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(private, digest.Sum(nil))),
		Deltas:    deltas,
	}
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	final := filepath.Join(output, name)
	if err := os.Rename(f.Name(), final); err != nil {
		return err
	}
	if err := os.Chmod(final, 0644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(output, stem+".json"), append(data, '\n'), 0644)
}

func buildDelta(platform string, prev previousSpec, newVersion, newAppDir, output string, fullArchiveSize int64, private ed25519.PrivateKey) (*updateDelta, error) {
	oldDir := prev.source
	var cleanupDir string
	st, err := os.Stat(prev.source)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		tmp, err := os.MkdirTemp("", "desktop-update-prev-*")
		if err != nil {
			return nil, err
		}
		cleanupDir = tmp
		defer os.RemoveAll(cleanupDir)
		if err := extractTarGz(prev.source, tmp); err != nil {
			return nil, err
		}
		oldDir = tmp
		if platform == "darwin-arm64" {
			entries, err := os.ReadDir(tmp)
			if err != nil {
				return nil, err
			}
			found := ""
			for _, e := range entries {
				if e.IsDir() && strings.HasSuffix(e.Name(), ".app") {
					found = filepath.Join(tmp, e.Name())
					break
				}
			}
			if found == "" {
				return nil, errors.New("previous darwin archive has no .app bundle")
			}
			oldDir = found
		}
	}

	stem := "update-" + platform
	deltaName := fmt.Sprintf("%s-from-%s.delta", stem, prev.version)
	tmpFile, err := os.CreateTemp(output, ".delta-*.tmp")
	if err != nil {
		return nil, err
	}
	tmpPath := tmpFile.Name()
	defer os.Remove(tmpPath)

	digest := sha256.New()
	mw := io.MultiWriter(tmpFile, digest)
	if err := writeDelta(mw, platform, prev.version, newVersion, oldDir, newAppDir); err != nil {
		_ = tmpFile.Close()
		return nil, err
	}
	if err := tmpFile.Close(); err != nil {
		return nil, err
	}
	info, err := os.Stat(tmpPath)
	if err != nil {
		return nil, err
	}
	if info.Size() <= 0 || info.Size() >= fullArchiveSize {
		return nil, nil
	}
	final := filepath.Join(output, deltaName)
	if err := os.Rename(tmpPath, final); err != nil {
		return nil, err
	}
	if err := os.Chmod(final, 0644); err != nil {
		return nil, err
	}
	return &updateDelta{
		From:      prev.version,
		URL:       deltaName,
		Size:      info.Size(),
		Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(private, digest.Sum(nil))),
	}, nil
}

// writeDelta produces a `mygo delta 1` payload compatible with
// github.com/egoist/mygo's ApplyDelta. Unchanged files (such as ffmpeg) are
// referenced by SHA-256 with 0 data bytes; changed files are DEFLATE-compressed.
func writeDelta(w io.Writer, platform, from, to, oldDir, newDir string) error {
	oldByPath := map[string]string{}
	oldBySum := map[string]string{}
	err := filepath.WalkDir(oldDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		rel, err := filepath.Rel(oldDir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == "." || rel == stapledTicket || rel == mygoFileList {
			return nil
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		h := sha256.New()
		_, copyErr := io.Copy(h, f)
		closeErr := f.Close()
		if err := errors.Join(copyErr, closeErr); err != nil {
			return err
		}
		sum := hex.EncodeToString(h.Sum(nil))
		oldByPath[rel] = sum
		if _, exists := oldBySum[sum]; !exists {
			oldBySum[sum] = rel
		}
		return nil
	})
	if err != nil {
		return err
	}

	index := deltaIndex{From: from, Version: to}
	var blobs [][]byte
	err = filepath.WalkDir(newDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == newDir {
			return nil
		}
		if platform == "windows-amd64" && p == filepath.Join(newDir, "MicrosoftEdgeWebview2Setup.exe") {
			return nil
		}
		rel, err := filepath.Rel(newDir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		e := deltaEntry{Path: rel}
		switch {
		case d.IsDir():
			e.Dir = true
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			e.Link = filepath.ToSlash(target)
		case d.Type().IsRegular():
			info, err := d.Info()
			if err != nil {
				return err
			}
			raw, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			sum := sha256.Sum256(raw)
			sumHex := hex.EncodeToString(sum[:])
			e.Mode = uint32(info.Mode().Perm())
			e.Size = int64(len(raw))
			e.SHA256 = sumHex
			if rel != stapledTicket && rel != mygoFileList {
				if oldByPath[rel] == sumHex {
					e.From = rel
				} else if src, ok := oldBySum[sumHex]; ok {
					e.From = src
				}
			}
			if e.From == "" {
				blob, err := deflateBytes(raw)
				if err != nil {
					return err
				}
				e.Data = int64(len(blob))
				blobs = append(blobs, blob)
			}
		default:
			return fmt.Errorf("unsupported file in delta update: %s", p)
		}
		index.Entries = append(index.Entries, e)
		return nil
	})
	if err != nil {
		return err
	}

	indexJSON, err := json.Marshal(index)
	if err != nil {
		return err
	}
	indexCompressed, err := deflateBytes(indexJSON)
	if err != nil {
		return err
	}
	head := binary.AppendUvarint([]byte(deltaMagic), uint64(len(indexCompressed)))
	if _, err := w.Write(head); err != nil {
		return err
	}
	if _, err := w.Write(indexCompressed); err != nil {
		return err
	}
	for _, b := range blobs {
		if _, err := w.Write(b); err != nil {
			return err
		}
	}
	return nil
}

func deflateBytes(raw []byte) ([]byte, error) {
	var buf bytes.Buffer
	fw, err := flate.NewWriter(&buf, flate.BestCompression)
	if err != nil {
		return nil, err
	}
	if _, err := fw.Write(raw); err != nil {
		_ = fw.Close()
		return nil, err
	}
	if err := fw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func extractTarGz(archivePath, destDir string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		clean := path.Clean(hdr.Name)
		if !fs.ValidPath(clean) || clean == "." {
			return fmt.Errorf("invalid archive path: %q", hdr.Name)
		}
		target := filepath.Join(destDir, filepath.FromSlash(clean))
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, fs.FileMode(hdr.Mode).Perm()|0o200)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(out, tr)
			closeErr := out.Close()
			if err := errors.Join(copyErr, closeErr); err != nil {
				return err
			}
		case tar.TypeSymlink:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			if err := os.Symlink(hdr.Linkname, target); err != nil {
				return err
			}
		}
	}
}

func addFile(archive *tar.Writer, root, p string, d fs.DirEntry) error {
	info, err := d.Info()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() && !d.IsDir() {
		return fmt.Errorf("unsupported file in desktop update: %s", p)
	}
	header, err := tar.FileInfoHeader(info, "")
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return err
	}
	header.Name = filepath.ToSlash(rel)
	header.Uid, header.Gid, header.Uname, header.Gname = 0, 0, "", ""
	if err = archive.WriteHeader(header); err != nil || d.IsDir() {
		return err
	}
	f, err := os.Open(p)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(archive, f)
	return err
}
