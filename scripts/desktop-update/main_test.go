package main

import (
	"bytes"
	"compress/flate"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestPackGeneratesSignedDeltaWithHugeSavings(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MYGO_PLAYER_UPDATE_PUBLIC_KEY", base64.StdEncoding.EncodeToString(pub))
	t.Setenv("MYGO_PLAYER_UPDATE_PRIVATE_KEY", base64.StdEncoding.EncodeToString(priv))

	// Create old and new app directories sharing a large incompressible ffmpeg.exe (2 MiB)
	// and differing only in a small mygo-player.exe (64 KiB).
	ffmpegData := make([]byte, 2<<20)
	if _, err := rand.Read(ffmpegData); err != nil {
		t.Fatal(err)
	}
	oldExe := bytes.Repeat([]byte("OLD-EXE-DATA-1234"), 4096)
	newExe := bytes.Repeat([]byte("NEW-EXE-DATA-5678"), 4096)

	oldDir := t.TempDir()
	newDir := t.TempDir()
	outDir := t.TempDir()

	for _, f := range []struct {
		dir  string
		name string
		data []byte
	}{
		{oldDir, "ffmpeg.exe", ffmpegData},
		{oldDir, "mygo-player.exe", oldExe},
		{oldDir, "LICENSE", []byte("AGPL-3.0")},
		{newDir, "ffmpeg.exe", ffmpegData},
		{newDir, "mygo-player.exe", newExe},
		{newDir, "LICENSE", []byte("AGPL-3.0")},
		{newDir, "MicrosoftEdgeWebview2Setup.exe", []byte("should-be-excluded")},
	} {
		if err := os.WriteFile(filepath.Join(f.dir, f.name), f.data, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	if err := pack("windows-amd64", "0.3.37", newDir, outDir, []previousSpec{{version: "0.3.36", source: oldDir}}); err != nil {
		t.Fatalf("pack failed: %v", err)
	}

	rawManifest, err := os.ReadFile(filepath.Join(outDir, "update-windows-amd64.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m updateManifest
	if err := json.Unmarshal(rawManifest, &m); err != nil {
		t.Fatal(err)
	}
	if len(m.Deltas) != 1 {
		t.Fatalf("expected 1 delta, got %d", len(m.Deltas))
	}
	d := m.Deltas[0]
	if d.From != "0.3.36" || d.URL != "update-windows-amd64-from-0.3.36.delta" {
		t.Fatalf("unexpected delta metadata: %+v", d)
	}
	if d.Size >= m.Size/10 {
		t.Fatalf("expected delta (%d bytes) to be >90%% smaller than full archive (%d bytes)", d.Size, m.Size)
	}

	// Verify Ed25519 signature over SHA-256 of the delta file.
	deltaBytes, err := os.ReadFile(filepath.Join(outDir, d.URL))
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(deltaBytes)) != d.Size {
		t.Fatalf("delta file size %d != manifest size %d", len(deltaBytes), d.Size)
	}
	sum := sha256.Sum256(deltaBytes)
	sig, err := base64.StdEncoding.DecodeString(d.Signature)
	if err != nil || !ed25519.Verify(pub, sum[:], sig) {
		t.Fatal("delta Ed25519 signature verification failed")
	}

	// Verify binary delta layout matches `mygo delta 1\n`.
	if !bytes.HasPrefix(deltaBytes, []byte(deltaMagic)) {
		t.Fatal("missing mygo delta magic")
	}
	idxLen, n := binary.Uvarint(deltaBytes[len(deltaMagic):])
	if n <= 0 {
		t.Fatal("invalid delta index uvarint")
	}
	start := len(deltaMagic) + n
	idxJSON, err := io.ReadAll(flate.NewReader(bytes.NewReader(deltaBytes[start : start+int(idxLen)])))
	if err != nil {
		t.Fatal(err)
	}
	var idx deltaIndex
	if err := json.Unmarshal(idxJSON, &idx); err != nil {
		t.Fatal(err)
	}
	if idx.From != "0.3.36" || idx.Version != "0.3.37" {
		t.Fatalf("unexpected delta index header: %+v", idx)
	}
	offset := int64(start) + int64(idxLen)
	foundFFmpeg, foundExe := false, false
	for _, e := range idx.Entries {
		if e.Path == "MicrosoftEdgeWebview2Setup.exe" {
			t.Fatal("WebView2 bootstrapper must be excluded from delta")
		}
		if e.Path == "ffmpeg.exe" {
			foundFFmpeg = true
			if e.From != "ffmpeg.exe" || e.Data != 0 {
				t.Fatalf("expected ffmpeg.exe to be copied with 0 data bytes, got %+v", e)
			}
		}
		if e.Path == "mygo-player.exe" {
			foundExe = true
			if e.From != "" || e.Data <= 0 {
				t.Fatalf("expected mygo-player.exe to carry compressed data, got %+v", e)
			}
			inflated, err := io.ReadAll(flate.NewReader(bytes.NewReader(deltaBytes[offset : offset+e.Data])))
			if err != nil || !bytes.Equal(inflated, newExe) {
				t.Fatal("inflated mygo-player.exe mismatch")
			}
			wantHash := sha256.Sum256(newExe)
			if e.SHA256 != hex.EncodeToString(wantHash[:]) {
				t.Fatal("mygo-player.exe SHA-256 mismatch")
			}
		}
		offset += e.Data
	}
	if !foundFFmpeg || !foundExe {
		t.Fatalf("missing expected entries: ffmpeg=%v exe=%v", foundFFmpeg, foundExe)
	}
	if offset != int64(len(deltaBytes)) {
		t.Fatalf("delta trailing bytes: offset=%d len=%d", offset, len(deltaBytes))
	}
}
