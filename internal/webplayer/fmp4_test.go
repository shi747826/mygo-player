package webplayer

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// buildSyntheticMP4 constructs a valid non-fragmented MP4 with H.264 (or HEVC) video
// and AAC audio for offline unit tests.
func buildSyntheticMP4(opts struct {
	moovAtEnd bool
	hevc      bool
	useCO64   bool
	numGOPs   int
}) ([]byte, [][]byte, [][]byte) {
	if opts.numGOPs <= 0 {
		opts.numGOPs = 4
	}
	const (
		videoTimescale = 30000
		frameDelta     = 1000 // 30 fps
		gopFrames      = 60   // 2s per GOP
		audioTimescale = 48000
		audioDelta     = 1024
	)
	totalVideoFrames := opts.numGOPs * gopFrames
	totalDurSec := float64(totalVideoFrames*frameDelta) / float64(videoTimescale)
	totalAudioFrames := int(totalDurSec * float64(audioTimescale) / float64(audioDelta))

	videoPayloads := make([][]byte, totalVideoFrames)
	for i := 0; i < totalVideoFrames; i++ {
		b := make([]byte, 32+(i%7))
		binary.BigEndian.PutUint32(b[0:4], uint32(i+1))
		b[4] = 0xAA
		videoPayloads[i] = b
	}
	audioPayloads := make([][]byte, totalAudioFrames)
	for i := 0; i < totalAudioFrames; i++ {
		b := make([]byte, 16+(i%5))
		binary.BigEndian.PutUint32(b[0:4], uint32(i+1))
		b[4] = 0x55
		audioPayloads[i] = b
	}

	// Build ftyp.
	var ftyp bytes.Buffer
	ftypPayload := []byte("isom\x00\x00\x02\x00isomiso2avc1mp41")
	writeBox(&ftyp, "ftyp", ftypPayload)

	// Build mdat payload: all video samples then all audio samples.
	var mdatPayload bytes.Buffer
	vRelOffs := make([]int64, totalVideoFrames)
	for i, p := range videoPayloads {
		vRelOffs[i] = int64(mdatPayload.Len())
		mdatPayload.Write(p)
	}
	aRelOffs := make([]int64, totalAudioFrames)
	for i, p := range audioPayloads {
		aRelOffs[i] = int64(mdatPayload.Len())
		mdatPayload.Write(p)
	}

	buildMoov := func(mdatDataStart int64) []byte {
		var moov bytes.Buffer
		// mvhd
		mvhd := make([]byte, 96)
		binary.BigEndian.PutUint32(mvhd[8:12], 1000)
		binary.BigEndian.PutUint32(mvhd[12:16], uint32(totalDurSec*1000))
		binary.BigEndian.PutUint32(mvhd[16:20], 0x00010000)
		binary.BigEndian.PutUint16(mvhd[20:22], 0x0100)
		binary.BigEndian.PutUint32(mvhd[92:96], 3)
		writeFullBox(&moov, "mvhd", 0, 0, mvhd)

		// Video track
		{
			var trak bytes.Buffer
			tkhd := make([]byte, 80)
			binary.BigEndian.PutUint32(tkhd[8:12], 1)
			binary.BigEndian.PutUint32(tkhd[72:76], 1280<<16)
			binary.BigEndian.PutUint32(tkhd[76:80], 720<<16)
			writeFullBox(&trak, "tkhd", 0, 3, tkhd)

			// edts -> elst (media_time = 1000 for B-frame first-frame shift)
			var edts bytes.Buffer
			elst := make([]byte, 4+12)
			binary.BigEndian.PutUint32(elst[0:4], 1)
			binary.BigEndian.PutUint32(elst[4:8], uint32(totalDurSec*1000))
			binary.BigEndian.PutUint32(elst[8:12], 1000)
			binary.BigEndian.PutUint16(elst[12:14], 1)
			writeFullBox(&edts, "elst", 0, 0, elst)
			writeBox(&trak, "edts", edts.Bytes())

			var mdia bytes.Buffer
			mdhd := make([]byte, 20)
			binary.BigEndian.PutUint32(mdhd[8:12], videoTimescale)
			binary.BigEndian.PutUint32(mdhd[12:16], uint32(totalVideoFrames*frameDelta))
			writeFullBox(&mdia, "mdhd", 0, 0, mdhd)
			var hdlr bytes.Buffer
			hdlr.Write(make([]byte, 4))
			hdlr.WriteString("vide")
			hdlr.Write(make([]byte, 12))
			hdlr.WriteString("Video\x00")
			writeFullBox(&mdia, "hdlr", 0, 0, hdlr.Bytes())

			var minf bytes.Buffer
			var stbl bytes.Buffer

			// stsd
			var entry bytes.Buffer
			entry.Write(make([]byte, 78)) // VisualSampleEntry fixed fields
			if opts.hevc {
				hvcC := make([]byte, 23)
				hvcC[0] = 1
				hvcC[1] = 0x01 // main profile (1), tier L
				binary.BigEndian.PutUint32(hvcC[2:6], 0x60000000)
				hvcC[6] = 0x90
				hvcC[12] = 120 // level 4.0
				hvcC[22] = 3   // 3 NAL arrays (VPS/SPS/PPS)
				writeBox(&entry, "hvcC", hvcC)
				var stsdP bytes.Buffer
				stsdP.Write([]byte{0, 0, 0, 1})
				writeBox(&stsdP, "hev1", entry.Bytes())
				writeFullBox(&stbl, "stsd", 0, 0, stsdP.Bytes())
			} else {
				avcC := []byte{1, 0x64, 0x00, 0x28, 0xff, 0xe1, 0x00, 0x00}
				writeBox(&entry, "avcC", avcC)
				var stsdP bytes.Buffer
				stsdP.Write([]byte{0, 0, 0, 1})
				writeBox(&stsdP, "avc1", entry.Bytes())
				writeFullBox(&stbl, "stsd", 0, 0, stsdP.Bytes())
			}

			// stts
			stts := make([]byte, 12)
			binary.BigEndian.PutUint32(stts[0:4], 1)
			binary.BigEndian.PutUint32(stts[4:8], uint32(totalVideoFrames))
			binary.BigEndian.PutUint32(stts[8:12], frameDelta)
			writeFullBox(&stbl, "stts", 0, 0, stts)

			// ctts (version 0, constant +1000)
			ctts := make([]byte, 12)
			binary.BigEndian.PutUint32(ctts[0:4], 1)
			binary.BigEndian.PutUint32(ctts[4:8], uint32(totalVideoFrames))
			binary.BigEndian.PutUint32(ctts[8:12], 1000)
			writeFullBox(&stbl, "ctts", 0, 0, ctts)

			// stss (keyframes at 1, 61, 121, ...)
			stss := make([]byte, 4+opts.numGOPs*4)
			binary.BigEndian.PutUint32(stss[0:4], uint32(opts.numGOPs))
			for g := 0; g < opts.numGOPs; g++ {
				binary.BigEndian.PutUint32(stss[4+g*4:8+g*4], uint32(g*gopFrames+1))
			}
			writeFullBox(&stbl, "stss", 0, 0, stss)

			// stsc: 1 chunk containing all video samples
			stsc := make([]byte, 16)
			binary.BigEndian.PutUint32(stsc[0:4], 1)
			binary.BigEndian.PutUint32(stsc[4:8], 1)
			binary.BigEndian.PutUint32(stsc[8:12], uint32(totalVideoFrames))
			binary.BigEndian.PutUint32(stsc[12:16], 1)
			writeFullBox(&stbl, "stsc", 0, 0, stsc)

			// stsz
			stsz := make([]byte, 8+totalVideoFrames*4)
			binary.BigEndian.PutUint32(stsz[4:8], uint32(totalVideoFrames))
			for i, p := range videoPayloads {
				binary.BigEndian.PutUint32(stsz[8+i*4:12+i*4], uint32(len(p)))
			}
			writeFullBox(&stbl, "stsz", 0, 0, stsz)

			// stco / co64
			if opts.useCO64 {
				co64 := make([]byte, 12)
				binary.BigEndian.PutUint32(co64[0:4], 1)
				binary.BigEndian.PutUint64(co64[4:12], uint64(mdatDataStart+vRelOffs[0]))
				writeFullBox(&stbl, "co64", 0, 0, co64)
			} else {
				stco := make([]byte, 8)
				binary.BigEndian.PutUint32(stco[0:4], 1)
				binary.BigEndian.PutUint32(stco[4:8], uint32(mdatDataStart+vRelOffs[0]))
				writeFullBox(&stbl, "stco", 0, 0, stco)
			}

			writeBox(&minf, "stbl", stbl.Bytes())
			writeBox(&mdia, "minf", minf.Bytes())
			writeBox(&trak, "mdia", mdia.Bytes())
			writeBox(&moov, "trak", trak.Bytes())
		}

		// Audio track
		{
			var trak bytes.Buffer
			tkhd := make([]byte, 80)
			binary.BigEndian.PutUint32(tkhd[8:12], 2)
			writeFullBox(&trak, "tkhd", 0, 3, tkhd)

			var mdia bytes.Buffer
			mdhd := make([]byte, 20)
			binary.BigEndian.PutUint32(mdhd[8:12], audioTimescale)
			binary.BigEndian.PutUint32(mdhd[12:16], uint32(totalAudioFrames*audioDelta))
			writeFullBox(&mdia, "mdhd", 0, 0, mdhd)
			var hdlr bytes.Buffer
			hdlr.Write(make([]byte, 4))
			hdlr.WriteString("soun")
			hdlr.Write(make([]byte, 12))
			hdlr.WriteString("Sound\x00")
			writeFullBox(&mdia, "hdlr", 0, 0, hdlr.Bytes())

			var minf bytes.Buffer
			var stbl bytes.Buffer

			// stsd with mp4a + esds (AAC-LC: objectType=0x40, audioObjectType=2 -> 0x11 0x90)
			var entry bytes.Buffer
			entry.Write(make([]byte, 28)) // AudioSampleEntry v0 fixed fields
			esdsPayload := []byte{
				0x03, 25, 0x00, 0x02, 0x00,
				0x04, 17, 0x40, 0x15, 0x00, 0x00, 0x00, 0x00, 0x01, 0xf4, 0x00, 0x00, 0x01, 0xf4, 0x00,
				0x05, 2, 0x11, 0x90,
				0x06, 1, 0x02,
			}
			writeFullBox(&entry, "esds", 0, 0, esdsPayload)
			var stsdP bytes.Buffer
			stsdP.Write([]byte{0, 0, 0, 1})
			writeBox(&stsdP, "mp4a", entry.Bytes())
			writeFullBox(&stbl, "stsd", 0, 0, stsdP.Bytes())

			stts := make([]byte, 12)
			binary.BigEndian.PutUint32(stts[0:4], 1)
			binary.BigEndian.PutUint32(stts[4:8], uint32(totalAudioFrames))
			binary.BigEndian.PutUint32(stts[8:12], audioDelta)
			writeFullBox(&stbl, "stts", 0, 0, stts)

			stsc := make([]byte, 16)
			binary.BigEndian.PutUint32(stsc[0:4], 1)
			binary.BigEndian.PutUint32(stsc[4:8], 1)
			binary.BigEndian.PutUint32(stsc[8:12], uint32(totalAudioFrames))
			binary.BigEndian.PutUint32(stsc[12:16], 1)
			writeFullBox(&stbl, "stsc", 0, 0, stsc)

			stsz := make([]byte, 8+totalAudioFrames*4)
			binary.BigEndian.PutUint32(stsz[4:8], uint32(totalAudioFrames))
			for i, p := range audioPayloads {
				binary.BigEndian.PutUint32(stsz[8+i*4:12+i*4], uint32(len(p)))
			}
			writeFullBox(&stbl, "stsz", 0, 0, stsz)

			stco := make([]byte, 8)
			binary.BigEndian.PutUint32(stco[0:4], 1)
			binary.BigEndian.PutUint32(stco[4:8], uint32(mdatDataStart+aRelOffs[0]))
			writeFullBox(&stbl, "stco", 0, 0, stco)

			writeBox(&minf, "stbl", stbl.Bytes())
			writeBox(&mdia, "minf", minf.Bytes())
			writeBox(&trak, "mdia", mdia.Bytes())
			writeBox(&moov, "trak", trak.Bytes())
		}

		var wrapped bytes.Buffer
		writeBox(&wrapped, "moov", moov.Bytes())
		return wrapped.Bytes()
	}

	var out bytes.Buffer
	out.Write(ftyp.Bytes())
	if opts.moovAtEnd {
		mdatDataStart := int64(out.Len() + 8)
		writeBox(&out, "mdat", mdatPayload.Bytes())
		out.Write(buildMoov(mdatDataStart))
	} else {
		// Measure moov size first, then rebuild with final mdatDataStart.
		placeholder := buildMoov(0)
		mdatDataStart := int64(out.Len() + len(placeholder) + 8)
		out.Write(buildMoov(mdatDataStart))
		writeBox(&out, "mdat", mdatPayload.Bytes())
	}
	return out.Bytes(), videoPayloads, audioPayloads
}

type memRangeSource struct{ data []byte }

func (m *memRangeSource) Size() int64 { return int64(len(m.data)) }
func (m *memRangeSource) ReadAtContext(_ context.Context, p []byte, off int64) (int, error) {
	if off < 0 || off >= int64(len(m.data)) {
		return 0, io.EOF
	}
	return copy(p, m.data[off:]), nil
}
func (m *memRangeSource) Close() error { return nil }

func TestFMP4RemuxerFaststartAndMoovAtEnd(t *testing.T) {
	for _, tc := range []struct {
		name      string
		moovAtEnd bool
		hevc      bool
		useCO64   bool
		wantCodec string
	}{
		{"faststart-avc", false, false, false, `video/mp4; codecs="avc1.640028,mp4a.40.2"`},
		{"moov-at-end-avc-co64", true, false, true, `video/mp4; codecs="avc1.640028,mp4a.40.2"`},
		{"hevc-hev1-to-hvc1", false, true, false, `video/mp4; codecs="hvc1.1.6.L120.90,mp4a.40.2"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mp4Data, vPayloads, aPayloads := buildSyntheticMP4(struct {
				moovAtEnd bool
				hevc      bool
				useCO64   bool
				numGOPs   int
			}{moovAtEnd: tc.moovAtEnd, hevc: tc.hevc, useCO64: tc.useCO64, numGOPs: 4})

			remux, err := newFMP4Remuxer(context.Background(), &memRangeSource{data: mp4Data})
			if err != nil {
				t.Fatalf("newFMP4Remuxer failed: %v", err)
			}
			defer remux.Close()

			manifest := remux.Manifest("sid-test")
			if manifest.MIME != tc.wantCodec {
				t.Fatalf("mime=%q want %q", manifest.MIME, tc.wantCodec)
			}
			if manifest.Duration < 7.9 || manifest.Duration > 8.1 {
				t.Fatalf("duration=%.3f want ~8.0", manifest.Duration)
			}
			if len(manifest.Segments) < 2 {
				t.Fatalf("expected >=2 segments for 8s video, got %d", len(manifest.Segments))
			}

			// Check init segment contains ftyp + moov + mvex.
			initSeg := remux.InitSegment()
			if !bytes.Contains(initSeg, []byte("ftyp")) || !bytes.Contains(initSeg, []byte("moov")) || !bytes.Contains(initSeg, []byte("mvex")) {
				t.Fatalf("init segment missing required fMP4 boxes")
			}
			if tc.hevc && !bytes.Contains(initSeg, []byte("hvc1")) {
				t.Fatalf("expected hev1 to be rewritten to hvc1 in init segment")
			}

			// Reconstruct all video & audio bytes across all segments and verify exact match.
			var gotVideo, gotAudio bytes.Buffer
			for i := range manifest.Segments {
				segBytes, err := remux.BuildMediaSegment(context.Background(), i)
				if err != nil {
					t.Fatalf("segment %d failed: %v", i, err)
				}
				it := boxIter{data: segBytes}
				moofBox, ok := it.next()
				if !ok || moofBox.typ != "moof" {
					t.Fatalf("seg %d missing moof", i)
				}
				mdatBox, ok := it.next()
				if !ok || mdatBox.typ != "mdat" {
					t.Fatalf("seg %d missing mdat", i)
				}
				segRange := remux.segments[i]
				var vLen int
				for _, s := range remux.video.samples[segRange.videoStart:segRange.videoEnd] {
					vLen += int(s.Size)
				}
				gotVideo.Write(mdatBox.payload[:vLen])
				gotAudio.Write(mdatBox.payload[vLen:])
			}

			var wantVideo, wantAudio bytes.Buffer
			for _, p := range vPayloads {
				wantVideo.Write(p)
			}
			for _, p := range aPayloads {
				wantAudio.Write(p)
			}
			if !bytes.Equal(gotVideo.Bytes(), wantVideo.Bytes()) {
				t.Fatalf("remuxed video payload mismatch: got %d bytes want %d bytes", gotVideo.Len(), wantVideo.Len())
			}
			if !bytes.Equal(gotAudio.Bytes(), wantAudio.Bytes()) {
				t.Fatalf("remuxed audio payload mismatch: got %d bytes want %d bytes", gotAudio.Len(), wantAudio.Len())
			}
		})
	}
}

func TestFMP4BridgeEndpointsLocalRemoteAndFallbacks(t *testing.T) {
	mp4Data, _, _ := buildSyntheticMP4(struct {
		moovAtEnd bool
		hevc      bool
		useCO64   bool
		numGOPs   int
	}{numGOPs: 3})

	// 1) Local file test via bridge.file
	localPath := filepath.Join(t.TempDir(), "local.mp4")
	if err := os.WriteFile(localPath, mp4Data, 0600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(localPath)
	if err != nil {
		t.Fatal(err)
	}
	b := testBridge(t, f, nil)

	openReq := httptest.NewRequest(http.MethodGet, b.origin+"/fmp4/open?token="+b.token+"&u="+url.QueryEscape(b.source), nil)
	openRec := httptest.NewRecorder()
	b.ServeHTTP(openRec, openReq)
	if openRec.Code != http.StatusOK {
		t.Fatalf("/fmp4/open local: got %d %s", openRec.Code, openRec.Body.String())
	}
	var manifest fmp4Manifest
	if err := json.Unmarshal(openRec.Body.Bytes(), &manifest); err != nil {
		t.Fatalf("decode manifest: %v", err)
	}
	if manifest.SID == "" || len(manifest.Segments) == 0 || !strings.Contains(manifest.MIME, "avc1.640028") {
		t.Fatalf("unexpected local manifest: %+v", manifest)
	}

	// Fetch init & seg 0.
	initRec := httptest.NewRecorder()
	b.ServeHTTP(initRec, httptest.NewRequest(http.MethodGet, b.origin+"/fmp4/init?token="+b.token+"&sid="+manifest.SID, nil))
	if initRec.Code != http.StatusOK || initRec.Body.Len() == 0 {
		t.Fatalf("/fmp4/init failed: code=%d len=%d", initRec.Code, initRec.Body.Len())
	}
	segRec := httptest.NewRecorder()
	b.ServeHTTP(segRec, httptest.NewRequest(http.MethodGet, b.origin+"/fmp4/seg?token="+b.token+"&sid="+manifest.SID+"&i=0", nil))
	if segRec.Code != http.StatusOK || !bytes.Contains(segRec.Body.Bytes(), []byte("moof")) {
		t.Fatalf("/fmp4/seg failed: code=%d len=%d", segRec.Code, segRec.Body.Len())
	}

	// Close session and verify 404 afterwards.
	closeReq := httptest.NewRequest(http.MethodPost, b.origin+"/fmp4/close?token="+b.token+"&sid="+manifest.SID, nil)
	closeReq.Header.Set("Origin", b.origin)
	closeRec := httptest.NewRecorder()
	b.ServeHTTP(closeRec, closeReq)
	if closeRec.Code != http.StatusNoContent {
		t.Fatalf("/fmp4/close got %d", closeRec.Code)
	}
	goneRec := httptest.NewRecorder()
	b.ServeHTTP(goneRec, httptest.NewRequest(http.MethodGet, b.origin+"/fmp4/init?token="+b.token+"&sid="+manifest.SID, nil))
	if goneRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after close, got %d", goneRec.Code)
	}

	// 2) Remote HTTP Range MP4 + HLS detection + Non-MP4 fallback + No-Range fallback.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/remote.mp4":
			http.ServeContent(w, r, "remote.mp4", fModTime(t, localPath), bytes.NewReader(mp4Data))
		case "/opaque-hls":
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			_, _ = w.Write([]byte("#EXTM3U\n#EXTINF:4.0,\nseg0.ts\n"))
		case "/not-mp4":
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(bytes.Repeat([]byte("NOTMP4"), 100))
		case "/no-range.mp4":
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write(bytes.Repeat([]byte("A"), httpProbeSize+1024))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	// Remote MP4 succeeds.
	remRec := httptest.NewRecorder()
	b.ServeHTTP(remRec, httptest.NewRequest(http.MethodGet, b.origin+"/fmp4/open?token="+b.token+"&u="+url.QueryEscape(upstream.URL+"/remote.mp4"), nil))
	var remManifest fmp4Manifest
	if err := json.Unmarshal(remRec.Body.Bytes(), &remManifest); err != nil || remManifest.SID == "" {
		t.Fatalf("remote mp4 open failed: %s", remRec.Body.String())
	}

	// Opaque HLS detected as kind=hls.
	hlsRec := httptest.NewRecorder()
	b.ServeHTTP(hlsRec, httptest.NewRequest(http.MethodGet, b.origin+"/fmp4/open?token="+b.token+"&u="+url.QueryEscape(upstream.URL+"/opaque-hls"), nil))
	if !strings.Contains(hlsRec.Body.String(), `"kind":"hls"`) {
		t.Fatalf("expected kind=hls, got %s", hlsRec.Body.String())
	}

	// Non-MP4 returns unsupported:true.
	badRec := httptest.NewRecorder()
	b.ServeHTTP(badRec, httptest.NewRequest(http.MethodGet, b.origin+"/fmp4/open?token="+b.token+"&u="+url.QueryEscape(upstream.URL+"/not-mp4"), nil))
	if !strings.Contains(badRec.Body.String(), `"unsupported":true`) {
		t.Fatalf("expected unsupported:true for non-mp4, got %s", badRec.Body.String())
	}

	// No-Range server returns unsupported:true.
	nrRec := httptest.NewRecorder()
	b.ServeHTTP(nrRec, httptest.NewRequest(http.MethodGet, b.origin+"/fmp4/open?token="+b.token+"&u="+url.QueryEscape(upstream.URL+"/no-range.mp4"), nil))
	if !strings.Contains(nrRec.Body.String(), `"unsupported":true`) {
		t.Fatalf("expected unsupported:true for no-range server, got %s", nrRec.Body.String())
	}
}

func fModTime(t *testing.T, p string) time.Time {
	t.Helper()
	info, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return info.ModTime()
}
