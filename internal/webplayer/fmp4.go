package webplayer

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
)

var (
	errNotMP4            = errors.New("not an MP4 container")
	errSourceIsHLS       = errors.New("source is HLS playlist")
	errRangeUnsupported  = errors.New("remote server does not support HTTP byte ranges")
	errAlreadyFragmented = errors.New("MP4 is already fragmented")
	errUnsupportedCodec  = errors.New("unsupported or missing media tracks")
)

const (
	maxMoovSize         = 64 << 20 // 64 MiB safety limit for moov atom
	httpProbeSize       = 64 << 10 // 64 KiB initial probe
	coalesceMaxGap      = 64 << 10 // merge sample reads separated by <= 64 KiB
	coalesceMaxSpan     = 16 << 20 // cap single coalesced read at 16 MiB
	targetSegmentSec    = 3.0
	maxSegmentSec       = 8.0
)

type rangeSource interface {
	Size() int64
	ReadAtContext(ctx context.Context, p []byte, off int64) (int, error)
	Close() error
}

// fileRangeSource reads from an existing *os.File owned by bridge without closing it.
type fileRangeSource struct {
	file *os.File
	size int64
}

func newFileRangeSource(f *os.File) (*fileRangeSource, error) {
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.Size() < 16 {
		return nil, errNotMP4
	}
	return &fileRangeSource{file: f, size: info.Size()}, nil
}

func (s *fileRangeSource) Size() int64 { return s.size }

func (s *fileRangeSource) ReadAtContext(ctx context.Context, p []byte, off int64) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if off < 0 || off >= s.size {
		return 0, io.EOF
	}
	if int64(len(p)) > s.size-off {
		p = p[:s.size-off]
	}
	return s.file.ReadAt(p, off)
}

func (s *fileRangeSource) Close() error { return nil }

// httpRangeSource reads byte ranges from a remote HTTP(S) MP4 URL.
type httpRangeSource struct {
	client      *http.Client
	rawURL      string
	resolvedURL string
	size        int64
	head        []byte
}

func newHTTPRangeSource(ctx context.Context, client *http.Client, rawURL string) (*httpRangeSource, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=0-%d", httpProbeSize-1))
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "mpegurl") {
		return nil, errSourceIsHLS
	}

	if resp.StatusCode == http.StatusPartialContent {
		total, err := parseContentRangeTotal(resp.Header.Get("Content-Range"))
		if err != nil || total < 16 {
			return nil, errRangeUnsupported
		}
		head, err := io.ReadAll(io.LimitReader(resp.Body, httpProbeSize))
		if err != nil {
			return nil, err
		}
		if looksLikeHLS(head) {
			return nil, errSourceIsHLS
		}
		resolved := rawURL
		if resp.Request != nil && resp.Request.URL != nil {
			resolved = resp.Request.URL.String()
		}
		return &httpRangeSource{
			client:      client,
			rawURL:      rawURL,
			resolvedURL: resolved,
			size:        total,
			head:        head,
		}, nil
	}

	if resp.StatusCode == http.StatusOK {
		// Read a small prefix to check for HLS or tiny self-contained MP4s.
		head, err := io.ReadAll(io.LimitReader(resp.Body, httpProbeSize+1))
		if err != nil {
			return nil, err
		}
		if looksLikeHLS(head) {
			return nil, errSourceIsHLS
		}
		if len(head) <= httpProbeSize && (resp.ContentLength <= 0 || resp.ContentLength == int64(len(head))) {
			if len(head) < 16 {
				return nil, errNotMP4
			}
			return &httpRangeSource{
				client:      client,
				rawURL:      rawURL,
				resolvedURL: rawURL,
				size:        int64(len(head)),
				head:        head,
			}, nil
		}
		return nil, errRangeUnsupported
	}

	return nil, fmt.Errorf("upstream HTTP %d", resp.StatusCode)
}

func looksLikeHLS(b []byte) bool {
	trimmed := bytes.TrimSpace(b)
	return bytes.HasPrefix(trimmed, []byte("#EXTM3U"))
}

func parseContentRangeTotal(hdr string) (int64, error) {
	// Expected format: "bytes 0-65535/1234567"
	slash := strings.LastIndexByte(hdr, '/')
	if slash < 0 || slash+1 >= len(hdr) {
		return 0, errors.New("missing total in Content-Range")
	}
	totalStr := strings.TrimSpace(hdr[slash+1:])
	if totalStr == "*" {
		return 0, errors.New("unknown Content-Range total")
	}
	return strconv.ParseInt(totalStr, 10, 64)
}

func (s *httpRangeSource) Size() int64 { return s.size }

func (s *httpRangeSource) ReadAtContext(ctx context.Context, p []byte, off int64) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if off < 0 || off >= s.size {
		return 0, io.EOF
	}
	if int64(len(p)) > s.size-off {
		p = p[:s.size-off]
	}
	if len(p) == 0 {
		return 0, nil
	}
	// Serve from initial probe buffer if completely covered.
	if off+int64(len(p)) <= int64(len(s.head)) {
		return copy(p, s.head[off:off+int64(len(p))]), nil
	}
	end := off + int64(len(p)) - 1
	n, err := s.fetchRange(ctx, s.resolvedURL, p, off, end)
	if err != nil && s.resolvedURL != s.rawURL && ctx.Err() == nil {
		// Retry against original URL in case a signed redirect expired.
		return s.fetchRange(ctx, s.rawURL, p, off, end)
	}
	return n, err
}

func (s *httpRangeSource) fetchRange(ctx context.Context, targetURL string, p []byte, off, end int64) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", off, end))
	resp, err := s.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusPartialContent && !(resp.StatusCode == http.StatusOK && off == 0 && int64(len(p)) == s.size) {
		return 0, fmt.Errorf("unexpected range status HTTP %d", resp.StatusCode)
	}
	return io.ReadFull(resp.Body, p)
}

func (s *httpRangeSource) Close() error { return nil }

// fmp4SegmentMeta describes one remuxed fMP4 media segment for the JS manifest.
type fmp4SegmentMeta struct {
	Index int     `json:"i"`
	Start float64 `json:"s"`
	End   float64 `json:"e"`
}

type fmp4Manifest struct {
	SID      string            `json:"sid"`
	MIME     string            `json:"mime"`
	Duration float64           `json:"duration"`
	Segments []fmp4SegmentMeta `json:"segments"`
}

type mp4Sample struct {
	Offset   int64
	Size     uint32
	Duration uint32
	CTOffset int32
	DTS      uint64
	IsSync   bool
}

type mp4Track struct {
	isVideo   bool
	origID    uint32
	newID     uint32
	timescale uint32
	language  uint16
	width     uint32 // 16.16 fixed point
	height    uint32 // 16.16 fixed point
	matrix    [36]byte
	codec     string
	stsd      []byte // full 'stsd' box including 8-byte header
	hasCTTS   bool
	samples   []mp4Sample
	duration  float64
}

type fmp4SegRange struct {
	meta       fmp4SegmentMeta
	videoStart int
	videoEnd   int
	audioStart int
	audioEnd   int
}

type fmp4Remuxer struct {
	src            rangeSource
	movieTimescale uint32
	duration       float64
	mime           string
	video          *mp4Track
	audio          *mp4Track
	initSegment    []byte
	segments       []fmp4SegRange
}

func newFMP4Remuxer(ctx context.Context, src rangeSource) (*fmp4Remuxer, error) {
	moovData, err := findAndReadMoov(ctx, src)
	if err != nil {
		return nil, err
	}
	r, err := parseMoov(moovData)
	if err != nil {
		return nil, err
	}
	r.src = src
	r.buildSegmentPlan()
	if len(r.segments) == 0 {
		return nil, errUnsupportedCodec
	}
	r.initSegment = r.buildInitSegment()
	return r, nil
}

func (r *fmp4Remuxer) Close() error {
	if r.src != nil {
		return r.src.Close()
	}
	return nil
}

func (r *fmp4Remuxer) Manifest(sid string) fmp4Manifest {
	metas := make([]fmp4SegmentMeta, len(r.segments))
	for i, seg := range r.segments {
		metas[i] = seg.meta
	}
	return fmp4Manifest{
		SID:      sid,
		MIME:     r.mime,
		Duration: r.duration,
		Segments: metas,
	}
}

func findAndReadMoov(ctx context.Context, src rangeSource) ([]byte, error) {
	size := src.Size()
	var off int64
	var sawFtyp bool
	var header [16]byte

	for off+8 <= size {
		readLen := 16
		if off+16 > size {
			readLen = int(size - off)
		}
		if _, err := src.ReadAtContext(ctx, header[:readLen], off); err != nil {
			return nil, err
		}
		boxSize := uint64(binary.BigEndian.Uint32(header[0:4]))
		boxType := string(header[4:8])
		hdrSize := uint64(8)
		if boxSize == 1 {
			if readLen < 16 {
				return nil, errNotMP4
			}
			boxSize = binary.BigEndian.Uint64(header[8:16])
			hdrSize = 16
		} else if boxSize == 0 {
			boxSize = uint64(size - off)
		}
		if boxSize < hdrSize || off+int64(boxSize) > size {
			return nil, errNotMP4
		}

		if off == 0 {
			switch boxType {
			case "ftyp", "moov", "mdat", "free", "skip", "wide":
			default:
				return nil, errNotMP4
			}
		}
		if boxType == "ftyp" {
			sawFtyp = true
		}
		if boxType == "moov" {
			payloadSize := boxSize - hdrSize
			if payloadSize == 0 || payloadSize > maxMoovSize {
				return nil, fmt.Errorf("invalid moov size: %d", payloadSize)
			}
			buf := make([]byte, payloadSize)
			if _, err := src.ReadAtContext(ctx, buf, off+int64(hdrSize)); err != nil {
				return nil, err
			}
			return buf, nil
		}
		off += int64(boxSize)
		if !sawFtyp && off > 1<<20 {
			return nil, errNotMP4
		}
	}
	return nil, errNotMP4
}

type boxIter struct {
	data []byte
	pos  int
}

type boxSlice struct {
	typ     string
	raw     []byte // full box including header
	payload []byte // box payload after header
}

func (it *boxIter) next() (boxSlice, bool) {
	if it.pos+8 > len(it.data) {
		return boxSlice{}, false
	}
	start := it.pos
	size := uint64(binary.BigEndian.Uint32(it.data[start : start+4]))
	typ := string(it.data[start+4 : start+8])
	hdr := 8
	if size == 1 {
		if start+16 > len(it.data) {
			return boxSlice{}, false
		}
		size = binary.BigEndian.Uint64(it.data[start+8 : start+16])
		hdr = 16
	} else if size == 0 {
		size = uint64(len(it.data) - start)
	}
	if size < uint64(hdr) || uint64(start)+size > uint64(len(it.data)) {
		return boxSlice{}, false
	}
	end := start + int(size)
	it.pos = end
	return boxSlice{
		typ:     typ,
		raw:     it.data[start:end],
		payload: it.data[start+hdr : end],
	}, true
}

func parseMoov(moovPayload []byte) (*fmp4Remuxer, error) {
	r := &fmp4Remuxer{movieTimescale: 1000}
	var movieDur uint64
	var hasMvex bool
	var tracks []*mp4Track

	it := boxIter{data: moovPayload}
	for b, ok := it.next(); ok; b, ok = it.next() {
		switch b.typ {
		case "mvhd":
			ts, dur, ok := parseMVHD(b.payload)
			if ok && ts > 0 {
				r.movieTimescale = ts
				movieDur = dur
			}
		case "mvex":
			hasMvex = true
		case "trak":
			tr, err := parseTrak(b.payload, r.movieTimescale)
			if err == nil && tr != nil {
				tracks = append(tracks, tr)
			}
		}
	}

	for _, tr := range tracks {
		if tr.isVideo && r.video == nil && len(tr.samples) > 0 && tr.codec != "" {
			r.video = tr
		} else if !tr.isVideo && r.audio == nil && len(tr.samples) > 0 && tr.codec != "" {
			r.audio = tr
		}
	}

	if r.video == nil && r.audio == nil {
		if hasMvex {
			return nil, errAlreadyFragmented
		}
		return nil, errUnsupportedCodec
	}

	var codecs []string
	if r.video != nil {
		r.video.newID = 1
		codecs = append(codecs, r.video.codec)
		if r.video.duration > r.duration {
			r.duration = r.video.duration
		}
	}
	if r.audio != nil {
		r.audio.newID = 2
		if r.video == nil {
			r.audio.newID = 1
		}
		codecs = append(codecs, r.audio.codec)
		if r.audio.duration > r.duration {
			r.duration = r.audio.duration
		}
	}
	if r.duration <= 0 && movieDur > 0 && r.movieTimescale > 0 {
		r.duration = float64(movieDur) / float64(r.movieTimescale)
	}
	if r.video != nil {
		r.mime = fmt.Sprintf(`video/mp4; codecs="%s"`, strings.Join(codecs, ","))
	} else {
		r.mime = fmt.Sprintf(`audio/mp4; codecs="%s"`, strings.Join(codecs, ","))
	}
	return r, nil
}

func parseMVHD(p []byte) (timescale uint32, duration uint64, ok bool) {
	if len(p) < 20 {
		return 0, 0, false
	}
	version := p[0]
	if version == 0 {
		if len(p) < 20 {
			return 0, 0, false
		}
		return binary.BigEndian.Uint32(p[12:16]), uint64(binary.BigEndian.Uint32(p[16:20])), true
	}
	if version == 1 {
		if len(p) < 32 {
			return 0, 0, false
		}
		return binary.BigEndian.Uint32(p[20:24]), binary.BigEndian.Uint64(p[24:32]), true
	}
	return 0, 0, false
}

type elstEntry struct {
	segDuration uint64
	mediaTime   int64
}

func parseTrak(trakPayload []byte, movieTimescale uint32) (*mp4Track, error) {
	tr := &mp4Track{
		language: 0x55c4, // 'und'
	}
	// Default identity matrix for tkhd.
	binary.BigEndian.PutUint32(tr.matrix[0:4], 0x00010000)
	binary.BigEndian.PutUint32(tr.matrix[16:20], 0x00010000)
	binary.BigEndian.PutUint32(tr.matrix[32:36], 0x40000000)

	var mdiaPayload []byte
	var edits []elstEntry

	it := boxIter{data: trakPayload}
	for b, ok := it.next(); ok; b, ok = it.next() {
		switch b.typ {
		case "tkhd":
			parseTKHD(b.payload, tr)
		case "edts":
			edits = parseEDTS(b.payload)
		case "mdia":
			mdiaPayload = b.payload
		}
	}
	if len(mdiaPayload) == 0 {
		return nil, errUnsupportedCodec
	}

	var handlerType string
	var stblPayload []byte
	mit := boxIter{data: mdiaPayload}
	for b, ok := mit.next(); ok; b, ok = mit.next() {
		switch b.typ {
		case "mdhd":
			parseMDHD(b.payload, tr)
		case "hdlr":
			if len(b.payload) >= 12 {
				handlerType = string(b.payload[8:12])
			}
		case "minf":
			minfIt := boxIter{data: b.payload}
			for mb, mok := minfIt.next(); mok; mb, mok = minfIt.next() {
				if mb.typ == "stbl" {
					stblPayload = mb.payload
				}
			}
		}
	}

	if handlerType == "vide" {
		tr.isVideo = true
	} else if handlerType == "soun" {
		tr.isVideo = false
	} else {
		return nil, errUnsupportedCodec
	}
	if tr.timescale == 0 || len(stblPayload) == 0 {
		return nil, errUnsupportedCodec
	}

	if err := parseSTBL(stblPayload, tr); err != nil {
		return nil, err
	}
	applyEditList(tr, edits, movieTimescale)
	return tr, nil
}

func parseTKHD(p []byte, tr *mp4Track) {
	if len(p) < 84 {
		return
	}
	version := p[0]
	var matrixOff, widthOff int
	if version == 0 {
		tr.origID = binary.BigEndian.Uint32(p[12:16])
		matrixOff = 40
		widthOff = 76
	} else if version == 1 {
		if len(p) < 96 {
			return
		}
		tr.origID = binary.BigEndian.Uint32(p[20:24])
		matrixOff = 52
		widthOff = 88
	} else {
		return
	}
	copy(tr.matrix[:], p[matrixOff:matrixOff+36])
	tr.width = binary.BigEndian.Uint32(p[widthOff : widthOff+4])
	tr.height = binary.BigEndian.Uint32(p[widthOff+4 : widthOff+8])
}

func parseMDHD(p []byte, tr *mp4Track) {
	if len(p) < 24 {
		return
	}
	version := p[0]
	if version == 0 {
		tr.timescale = binary.BigEndian.Uint32(p[12:16])
		tr.language = binary.BigEndian.Uint16(p[20:22])
	} else if version == 1 && len(p) >= 36 {
		tr.timescale = binary.BigEndian.Uint32(p[20:24])
		tr.language = binary.BigEndian.Uint16(p[32:34])
	}
}

func parseEDTS(p []byte) []elstEntry {
	it := boxIter{data: p}
	for b, ok := it.next(); ok; b, ok = it.next() {
		if b.typ != "elst" || len(b.payload) < 8 {
			continue
		}
		version := b.payload[0]
		count := binary.BigEndian.Uint32(b.payload[4:8])
		if count > 1024 {
			return nil
		}
		var out []elstEntry
		pos := 8
		for i := uint32(0); i < count; i++ {
			if version == 0 {
				if pos+12 > len(b.payload) {
					break
				}
				segDur := uint64(binary.BigEndian.Uint32(b.payload[pos : pos+4]))
				mediaTime := int64(int32(binary.BigEndian.Uint32(b.payload[pos+4 : pos+8])))
				out = append(out, elstEntry{segDuration: segDur, mediaTime: mediaTime})
				pos += 12
			} else if version == 1 {
				if pos+20 > len(b.payload) {
					break
				}
				segDur := binary.BigEndian.Uint64(b.payload[pos : pos+8])
				mediaTime := int64(binary.BigEndian.Uint64(b.payload[pos+8 : pos+16]))
				out = append(out, elstEntry{segDuration: segDur, mediaTime: mediaTime})
				pos += 20
			} else {
				break
			}
		}
		return out
	}
	return nil
}

type sttsEntry struct {
	count uint32
	delta uint32
}

type cttsEntry struct {
	count  uint32
	offset int32
}

type stscEntry struct {
	firstChunk      uint32
	samplesPerChunk uint32
}

func parseSTBL(stblPayload []byte, tr *mp4Track) error {
	var (
		stts       []sttsEntry
		ctts       []cttsEntry
		stsc       []stscEntry
		stsz       []uint32
		chunkOffs  []int64
		syncSet    map[uint32]struct{}
		hasSTSS    bool
	)

	it := boxIter{data: stblPayload}
	for b, ok := it.next(); ok; b, ok = it.next() {
		switch b.typ {
		case "stsd":
			stsdCopy := make([]byte, len(b.raw))
			copy(stsdCopy, b.raw)
			codec, patched := extractCodecAndPatchSTSD(stsdCopy)
			tr.codec = codec
			tr.stsd = patched
		case "stts":
			if len(b.payload) >= 8 {
				n := binary.BigEndian.Uint32(b.payload[4:8])
				if int64(8)+int64(n)*8 <= int64(len(b.payload)) {
					stts = make([]sttsEntry, n)
					for i := uint32(0); i < n; i++ {
						off := 8 + int(i)*8
						stts[i] = sttsEntry{
							count: binary.BigEndian.Uint32(b.payload[off : off+4]),
							delta: binary.BigEndian.Uint32(b.payload[off+4 : off+8]),
						}
					}
				}
			}
		case "ctts":
			if len(b.payload) >= 8 {
				version := b.payload[0]
				n := binary.BigEndian.Uint32(b.payload[4:8])
				if int64(8)+int64(n)*8 <= int64(len(b.payload)) {
					ctts = make([]cttsEntry, n)
					for i := uint32(0); i < n; i++ {
						off := 8 + int(i)*8
						cnt := binary.BigEndian.Uint32(b.payload[off : off+4])
						rawOff := binary.BigEndian.Uint32(b.payload[off+4 : off+8])
						var signedOff int32
						if version == 0 {
							if rawOff > math.MaxInt32 {
								signedOff = math.MaxInt32
							} else {
								signedOff = int32(rawOff)
							}
						} else {
							signedOff = int32(rawOff)
						}
						ctts[i] = cttsEntry{count: cnt, offset: signedOff}
					}
				}
			}
		case "stss":
			if len(b.payload) >= 8 {
				hasSTSS = true
				n := binary.BigEndian.Uint32(b.payload[4:8])
				if int64(8)+int64(n)*4 <= int64(len(b.payload)) {
					syncSet = make(map[uint32]struct{}, n)
					for i := uint32(0); i < n; i++ {
						off := 8 + int(i)*4
						syncSet[binary.BigEndian.Uint32(b.payload[off:off+4])] = struct{}{}
					}
				}
			}
		case "stsc":
			if len(b.payload) >= 8 {
				n := binary.BigEndian.Uint32(b.payload[4:8])
				if int64(8)+int64(n)*12 <= int64(len(b.payload)) {
					stsc = make([]stscEntry, n)
					for i := uint32(0); i < n; i++ {
						off := 8 + int(i)*12
						stsc[i] = stscEntry{
							firstChunk:      binary.BigEndian.Uint32(b.payload[off : off+4]),
							samplesPerChunk: binary.BigEndian.Uint32(b.payload[off+4 : off+8]),
						}
					}
				}
			}
		case "stsz":
			if len(b.payload) >= 12 {
				uniform := binary.BigEndian.Uint32(b.payload[4:8])
				n := binary.BigEndian.Uint32(b.payload[8:12])
				if n > 5_000_000 {
					return errors.New("too many samples in stsz")
				}
				if uniform != 0 {
					stsz = make([]uint32, n)
					for i := range stsz {
						stsz[i] = uniform
					}
				} else if int64(12)+int64(n)*4 <= int64(len(b.payload)) {
					stsz = make([]uint32, n)
					for i := uint32(0); i < n; i++ {
						off := 12 + int(i)*4
						stsz[i] = binary.BigEndian.Uint32(b.payload[off : off+4])
					}
				}
			}
		case "stco":
			if len(b.payload) >= 8 {
				n := binary.BigEndian.Uint32(b.payload[4:8])
				if int64(8)+int64(n)*4 <= int64(len(b.payload)) {
					chunkOffs = make([]int64, n)
					for i := uint32(0); i < n; i++ {
						off := 8 + int(i)*4
						chunkOffs[i] = int64(binary.BigEndian.Uint32(b.payload[off : off+4]))
					}
				}
			}
		case "co64":
			if len(b.payload) >= 8 {
				n := binary.BigEndian.Uint32(b.payload[4:8])
				if int64(8)+int64(n)*8 <= int64(len(b.payload)) {
					chunkOffs = make([]int64, n)
					for i := uint32(0); i < n; i++ {
						off := 8 + int(i)*8
						chunkOffs[i] = int64(binary.BigEndian.Uint64(b.payload[off : off+8]))
					}
				}
			}
		}
	}

	sampleCount := len(stsz)
	if sampleCount == 0 || len(chunkOffs) == 0 || len(stsc) == 0 || len(stts) == 0 || len(tr.stsd) == 0 || tr.codec == "" {
		return errUnsupportedCodec
	}

	samples := make([]mp4Sample, sampleCount)
	// 1) Assign sizes and sync flags.
	for i := 0; i < sampleCount; i++ {
		samples[i].Size = stsz[i]
		if !hasSTSS {
			samples[i].IsSync = true
		} else {
			_, samples[i].IsSync = syncSet[uint32(i+1)]
		}
	}
	if sampleCount > 0 {
		samples[0].IsSync = true
	}

	// 2) Assign durations and DTS from stts.
	var dts uint64
	idx := 0
	for _, e := range stts {
		for j := uint32(0); j < e.count && idx < sampleCount; j++ {
			samples[idx].Duration = e.delta
			samples[idx].DTS = dts
			dts += uint64(e.delta)
			idx++
		}
	}
	// Fill any trailing samples if stts was slightly short.
	for idx < sampleCount {
		var d uint32 = 1
		if idx > 0 && samples[idx-1].Duration > 0 {
			d = samples[idx-1].Duration
		}
		samples[idx].Duration = d
		samples[idx].DTS = dts
		dts += uint64(d)
		idx++
	}
	tr.duration = float64(dts) / float64(tr.timescale)

	// 3) Assign composition time offsets from ctts.
	if len(ctts) > 0 {
		tr.hasCTTS = true
		idx = 0
		for _, e := range ctts {
			for j := uint32(0); j < e.count && idx < sampleCount; j++ {
				samples[idx].CTOffset = e.offset
				idx++
			}
		}
	}

	// 4) Assign byte offsets from stsc + stco/co64.
	idx = 0
	for c := 0; c < len(chunkOffs) && idx < sampleCount; c++ {
		chunkNum := uint32(c + 1)
		// Find active stsc entry.
		spc := stsc[0].samplesPerChunk
		for s := len(stsc) - 1; s >= 0; s-- {
			if chunkNum >= stsc[s].firstChunk {
				spc = stsc[s].samplesPerChunk
				break
			}
		}
		curOff := chunkOffs[c]
		for j := uint32(0); j < spc && idx < sampleCount; j++ {
			samples[idx].Offset = curOff
			curOff += int64(samples[idx].Size)
			idx++
		}
	}
	if idx < sampleCount {
		return errors.New("incomplete sample offset table")
	}

	tr.samples = samples
	return nil
}

func applyEditList(tr *mp4Track, edits []elstEntry, movieTimescale uint32) {
	if len(edits) == 0 || len(tr.samples) == 0 || movieTimescale == 0 || tr.timescale == 0 {
		return
	}
	var dtsShift uint64
	var ctShift int64
	for _, e := range edits {
		if e.mediaTime == -1 {
			// Empty edit: delay track start.
			dtsShift += uint64(math.Round(float64(e.segDuration) * float64(tr.timescale) / float64(movieTimescale)))
		} else {
			if e.mediaTime > 0 && tr.hasCTTS {
				ctShift = -e.mediaTime
			}
			break
		}
	}
	if dtsShift == 0 && ctShift == 0 {
		return
	}
	for i := range tr.samples {
		tr.samples[i].DTS += dtsShift
		if ctShift != 0 {
			next := int64(tr.samples[i].CTOffset) + ctShift
			if next < math.MinInt32 {
				next = math.MinInt32
			} else if next > math.MaxInt32 {
				next = math.MaxInt32
			}
			tr.samples[i].CTOffset = int32(next)
		}
	}
	if dtsShift > 0 {
		last := tr.samples[len(tr.samples)-1]
		tr.duration = float64(last.DTS+uint64(last.Duration)) / float64(tr.timescale)
	}
}

// extractCodecAndPatchSTSD extracts an RFC 6381 codec string from the first stsd sample entry.
// For HEVC 'hev1' with out-of-band hvcC, it rewrites the sample entry FourCC to 'hvc1' so
// WebKit/Safari MSE accepts it cleanly.
func extractCodecAndPatchSTSD(stsdRaw []byte) (string, []byte) {
	// stsdRaw: 8-byte box header + 4-byte version/flags + 4-byte entry_count = 16 bytes
	if len(stsdRaw) < 24 {
		return "", stsdRaw
	}
	entryStart := 16
	entrySize := int(binary.BigEndian.Uint32(stsdRaw[entryStart : entryStart+4]))
	if entrySize < 8 || entryStart+entrySize > len(stsdRaw) {
		return "", stsdRaw
	}
	entryType := string(stsdRaw[entryStart+4 : entryStart+8])
	entry := stsdRaw[entryStart : entryStart+entrySize]

	switch entryType {
	case "avc1", "avc3":
		// VisualSampleEntry: 8-byte header + 78 bytes fixed fields = 86 bytes before child boxes.
		if len(entry) > 86 {
			it := boxIter{data: entry[86:]}
			for b, ok := it.next(); ok; b, ok = it.next() {
				if b.typ == "avcC" && len(b.payload) >= 4 {
					return fmt.Sprintf("%s.%02X%02X%02X", entryType, b.payload[1], b.payload[2], b.payload[3]), stsdRaw
				}
			}
		}
		return entryType, stsdRaw

	case "hvc1", "hev1":
		if len(entry) > 86 {
			it := boxIter{data: entry[86:]}
			for b, ok := it.next(); ok; b, ok = it.next() {
				if b.typ == "hvcC" && len(b.payload) >= 23 {
					codecTag := entryType
					numArrays := b.payload[22]
					if entryType == "hev1" && numArrays > 0 {
						// Rewrite hev1 -> hvc1 for Safari/WKWebView MSE compatibility.
						copy(stsdRaw[entryStart+4:entryStart+8], "hvc1")
						codecTag = "hvc1"
					}
					return formatHEVCCodec(codecTag, b.payload), stsdRaw
				}
			}
		}
		return "", stsdRaw

	case "mp4a":
		childOff := audioSampleEntryChildOffset(entry)
		if childOff > 0 && childOff < len(entry) {
			it := boxIter{data: entry[childOff:]}
			for b, ok := it.next(); ok; b, ok = it.next() {
				if b.typ == "esds" {
					if codec := parseESDSCodec(b.payload); codec != "" {
						return codec, stsdRaw
					}
				}
			}
		}
		return "mp4a.40.2", stsdRaw

	case "Opus":
		return "opus", stsdRaw
	case "ac-3":
		return "ac-3", stsdRaw
	case "ec-3":
		return "ec-3", stsdRaw
	case "fLaC":
		return "flac", stsdRaw
	default:
		return "", stsdRaw
	}
}

func audioSampleEntryChildOffset(entry []byte) int {
	// AudioSampleEntry: 8-byte box header + 28 bytes base = 36 bytes.
	// QuickTime Sound Sample Description v1 adds 16 bytes (52), v2 adds 36 bytes (72).
	if len(entry) < 36 {
		return -1
	}
	version := binary.BigEndian.Uint16(entry[16:18])
	switch version {
	case 0:
		return 36
	case 1:
		return 52
	case 2:
		return 72
	default:
		return 36
	}
}

func formatHEVCCodec(tag string, hvcC []byte) string {
	// RFC 6381 / ISO/IEC 14496-15 HEVC codec string
	profileSpace := (hvcC[1] >> 6) & 0x03
	tierFlag := (hvcC[1] >> 5) & 0x01
	profileIDC := hvcC[1] & 0x1f

	var spacePrefix string
	switch profileSpace {
	case 1:
		spacePrefix = "A"
	case 2:
		spacePrefix = "B"
	case 3:
		spacePrefix = "C"
	}

	compat := binary.BigEndian.Uint32(hvcC[2:6])
	var revCompat uint32
	for i := 0; i < 32; i++ {
		if (compat & (1 << i)) != 0 {
			revCompat |= 1 << (31 - i)
		}
	}

	tierChar := "L"
	if tierFlag == 1 {
		tierChar = "H"
	}
	levelIDC := hvcC[12]

	// Trim trailing zero constraint bytes.
	constraint := hvcC[6:12]
	lastNonZero := -1
	for i := len(constraint) - 1; i >= 0; i-- {
		if constraint[i] != 0 {
			lastNonZero = i
			break
		}
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s.%s%d.%X.%s%d", tag, spacePrefix, profileIDC, revCompat, tierChar, levelIDC)
	for i := 0; i <= lastNonZero; i++ {
		fmt.Fprintf(&sb, ".%02X", constraint[i])
	}
	return sb.String()
}

func parseESDSCodec(payload []byte) string {
	// FullBox: 4 bytes version+flags
	if len(payload) < 8 {
		return ""
	}
	data := payload[4:]
	pos := 0
	var objType byte
	var audioObjType byte

	readDescLen := func() (int, bool) {
		var length int
		for i := 0; i < 4 && pos < len(data); i++ {
			b := data[pos]
			pos++
			length = (length << 7) | int(b&0x7f)
			if b&0x80 == 0 {
				return length, true
			}
		}
		return 0, false
	}

	for pos < len(data) {
		tag := data[pos]
		pos++
		descLen, ok := readDescLen()
		if !ok || pos+descLen > len(data) {
			break
		}
		switch tag {
		case 0x03: // ES_Descriptor
			if pos+3 > len(data) {
				return ""
			}
			flags := data[pos+2]
			pos += 3
			if flags&0x80 != 0 {
				pos += 2
			}
			if flags&0x40 != 0 && pos < len(data) {
				urlLen := int(data[pos])
				pos += 1 + urlLen
			}
			if flags&0x20 != 0 {
				pos += 2
			}
		case 0x04: // DecoderConfigDescriptor
			if pos+13 > len(data) {
				return ""
			}
			objType = data[pos]
			pos += 13
		case 0x05: // DecoderSpecificInfo
			if descLen >= 1 && pos < len(data) {
				aot := (data[pos] >> 3) & 0x1f
				if aot == 31 && descLen >= 2 {
					aot = 32 + (((data[pos] & 0x07) << 3) | ((data[pos+1] >> 5) & 0x07))
				}
				audioObjType = aot
			}
			pos += descLen
		default:
			pos += descLen
		}
	}

	if objType == 0x40 {
		if audioObjType == 0 {
			audioObjType = 2
		}
		return fmt.Sprintf("mp4a.40.%d", audioObjType)
	}
	if objType == 0x69 || objType == 0x6b {
		return "mp4a.40.34"
	}
	if objType != 0 {
		return fmt.Sprintf("mp4a.%02x", objType)
	}
	return ""
}

func (r *fmp4Remuxer) buildSegmentPlan() {
	if r.video != nil {
		v := r.video
		var syncs []int
		for i, s := range v.samples {
			if s.IsSync {
				syncs = append(syncs, i)
			}
		}
		if len(syncs) == 0 || syncs[0] != 0 {
			syncs = append([]int{0}, syncs...)
		}

		var segs []fmp4SegRange
		curStart := 0
		for i := 1; i < len(syncs); i++ {
			candEnd := syncs[i]
			durSec := float64(v.samples[candEnd].DTS-v.samples[curStart].DTS) / float64(v.timescale)
			if durSec >= targetSegmentSec {
				segs = append(segs, fmp4SegRange{
					videoStart: curStart,
					videoEnd:   candEnd,
				})
				curStart = candEnd
			}
		}
		if curStart < len(v.samples) {
			segs = append(segs, fmp4SegRange{
				videoStart: curStart,
				videoEnd:   len(v.samples),
			})
		}

		// Populate timestamps and align audio samples across segments.
		aCursor := 0
		for i := range segs {
			s0 := v.samples[segs[i].videoStart]
			last := v.samples[segs[i].videoEnd-1]
			startSec := float64(s0.DTS) / float64(v.timescale)
			endSec := float64(last.DTS+uint64(last.Duration)) / float64(v.timescale)
			segs[i].meta = fmp4SegmentMeta{
				Index: i,
				Start: startSec,
				End:   endSec,
			}
			if r.audio != nil {
				segs[i].audioStart = aCursor
				if i == len(segs)-1 {
					segs[i].audioEnd = len(r.audio.samples)
					aCursor = len(r.audio.samples)
				} else {
					for aCursor < len(r.audio.samples) {
						at := float64(r.audio.samples[aCursor].DTS) / float64(r.audio.timescale)
						if at >= endSec {
							break
						}
						aCursor++
					}
					segs[i].audioEnd = aCursor
				}
			}
		}
		r.segments = segs
		return
	}

	// Audio-only fallback.
	if r.audio != nil {
		a := r.audio
		var segs []fmp4SegRange
		curStart := 0
		for i := 1; i < len(a.samples); i++ {
			durSec := float64(a.samples[i].DTS-a.samples[curStart].DTS) / float64(a.timescale)
			if durSec >= targetSegmentSec {
				last := a.samples[i-1]
				segs = append(segs, fmp4SegRange{
					meta: fmp4SegmentMeta{
						Index: len(segs),
						Start: float64(a.samples[curStart].DTS) / float64(a.timescale),
						End:   float64(last.DTS+uint64(last.Duration)) / float64(a.timescale),
					},
					audioStart: curStart,
					audioEnd:   i,
				})
				curStart = i
			}
		}
		if curStart < len(a.samples) {
			last := a.samples[len(a.samples)-1]
			segs = append(segs, fmp4SegRange{
				meta: fmp4SegmentMeta{
					Index: len(segs),
					Start: float64(a.samples[curStart].DTS) / float64(a.timescale),
					End:   float64(last.DTS+uint64(last.Duration)) / float64(a.timescale),
				},
				audioStart: curStart,
				audioEnd:   len(a.samples),
			})
		}
		r.segments = segs
	}
}

func (r *fmp4Remuxer) InitSegment() []byte {
	return r.initSegment
}

func (r *fmp4Remuxer) buildInitSegment() []byte {
	var out bytes.Buffer

	// ftyp box
	ftypPayload := make([]byte, 24)
	copy(ftypPayload[0:4], "isom")
	binary.BigEndian.PutUint32(ftypPayload[4:8], 0x200)
	copy(ftypPayload[8:12], "isom")
	copy(ftypPayload[12:16], "iso5")
	copy(ftypPayload[16:20], "iso6")
	copy(ftypPayload[20:24], "mp41")
	writeBox(&out, "ftyp", ftypPayload)

	// moov box
	var moov bytes.Buffer
	nextTrackID := uint32(1)
	if r.video != nil && r.video.newID >= nextTrackID {
		nextTrackID = r.video.newID + 1
	}
	if r.audio != nil && r.audio.newID >= nextTrackID {
		nextTrackID = r.audio.newID + 1
	}
	writeMVHD(&moov, r.movieTimescale, nextTrackID)
	if r.video != nil {
		writeInitTrak(&moov, r.video)
	}
	if r.audio != nil {
		writeInitTrak(&moov, r.audio)
	}
	writeMVEX(&moov, r.movieTimescale, r.duration, r.video, r.audio)
	writeBox(&out, "moov", moov.Bytes())

	return out.Bytes()
}

type byteSpan struct {
	start int64
	end   int64
}

func (r *fmp4Remuxer) BuildMediaSegment(ctx context.Context, segIndex int) ([]byte, error) {
	if segIndex < 0 || segIndex >= len(r.segments) {
		return nil, errors.New("segment index out of range")
	}
	seg := r.segments[segIndex]
	var vSamples, aSamples []mp4Sample
	if r.video != nil && seg.videoEnd > seg.videoStart {
		vSamples = r.video.samples[seg.videoStart:seg.videoEnd]
	}
	if r.audio != nil && seg.audioEnd > seg.audioStart {
		aSamples = r.audio.samples[seg.audioStart:seg.audioEnd]
	}

	// Collect all sample byte spans and coalesce into minimal range reads.
	spans := make([]byteSpan, 0, len(vSamples)+len(aSamples))
	var vTotalBytes, aTotalBytes int
	for _, s := range vSamples {
		if s.Size > 0 {
			spans = append(spans, byteSpan{start: s.Offset, end: s.Offset + int64(s.Size)})
			vTotalBytes += int(s.Size)
		}
	}
	for _, s := range aSamples {
		if s.Size > 0 {
			spans = append(spans, byteSpan{start: s.Offset, end: s.Offset + int64(s.Size)})
			aTotalBytes += int(s.Size)
		}
	}

	merged := coalesceSpans(spans)
	chunks := make([][]byte, len(merged))
	for i, sp := range merged {
		buf := make([]byte, sp.end-sp.start)
		if _, err := r.src.ReadAtContext(ctx, buf, sp.start); err != nil {
			return nil, err
		}
		chunks[i] = buf
	}

	lookupSample := func(off int64, sz uint32) ([]byte, error) {
		if sz == 0 {
			return nil, nil
		}
		end := off + int64(sz)
		idx := sort.Search(len(merged), func(i int) bool {
			return merged[i].end > off
		})
		if idx >= len(merged) || off < merged[idx].start || end > merged[idx].end {
			return nil, errors.New("sample offset outside fetched range")
		}
		rel := off - merged[idx].start
		return chunks[idx][rel : rel+int64(sz)], nil
	}

	// Build moof with placeholder data_offsets, then patch them once moof size is known.
	var moofPayload bytes.Buffer
	writeMFHD(&moofPayload, uint32(segIndex+1))

	videoDataOffsetPos := -1
	audioDataOffsetPos := -1
	if len(vSamples) > 0 {
		videoDataOffsetPos = writeTRAF(&moofPayload, r.video.newID, true, r.video.hasCTTS, vSamples)
	}
	if len(aSamples) > 0 {
		audioDataOffsetPos = writeTRAF(&moofPayload, r.audio.newID, false, false, aSamples)
	}

	moofBytes := make([]byte, 8+moofPayload.Len())
	binary.BigEndian.PutUint32(moofBytes[0:4], uint32(len(moofBytes)))
	copy(moofBytes[4:8], "moof")
	copy(moofBytes[8:], moofPayload.Bytes())

	// Patch trun data_offset (relative to start of moof).
	mdatHeaderSize := 8
	if videoDataOffsetPos >= 0 {
		binary.BigEndian.PutUint32(moofBytes[8+videoDataOffsetPos:8+videoDataOffsetPos+4], uint32(len(moofBytes)+mdatHeaderSize))
	}
	if audioDataOffsetPos >= 0 {
		binary.BigEndian.PutUint32(moofBytes[8+audioDataOffsetPos:8+audioDataOffsetPos+4], uint32(len(moofBytes)+mdatHeaderSize+vTotalBytes))
	}

	// Assemble final moof + mdat buffer.
	mdatTotal := mdatHeaderSize + vTotalBytes + aTotalBytes
	out := make([]byte, 0, len(moofBytes)+mdatTotal)
	out = append(out, moofBytes...)
	var mdatHdr [8]byte
	binary.BigEndian.PutUint32(mdatHdr[0:4], uint32(mdatTotal))
	copy(mdatHdr[4:8], "mdat")
	out = append(out, mdatHdr[:]...)

	for _, s := range vSamples {
		b, err := lookupSample(s.Offset, s.Size)
		if err != nil {
			return nil, err
		}
		out = append(out, b...)
	}
	for _, s := range aSamples {
		b, err := lookupSample(s.Offset, s.Size)
		if err != nil {
			return nil, err
		}
		out = append(out, b...)
	}
	return out, nil
}

func coalesceSpans(spans []byteSpan) []byteSpan {
	if len(spans) == 0 {
		return nil
	}
	sort.Slice(spans, func(i, j int) bool {
		if spans[i].start == spans[j].start {
			return spans[i].end < spans[j].end
		}
		return spans[i].start < spans[j].start
	})
	merged := make([]byteSpan, 0, 4)
	cur := spans[0]
	for _, sp := range spans[1:] {
		if sp.start <= cur.end+coalesceMaxGap && sp.end-cur.start <= coalesceMaxSpan {
			if sp.end > cur.end {
				cur.end = sp.end
			}
		} else {
			merged = append(merged, cur)
			cur = sp
		}
	}
	merged = append(merged, cur)
	return merged
}

// --- ISO-BMFF box writers ---

func writeBox(w *bytes.Buffer, typ string, payload []byte) {
	var hdr [8]byte
	binary.BigEndian.PutUint32(hdr[0:4], uint32(8+len(payload)))
	copy(hdr[4:8], typ)
	w.Write(hdr[:])
	w.Write(payload)
}

func writeFullBox(w *bytes.Buffer, typ string, version byte, flags uint32, payload []byte) {
	var hdr [12]byte
	binary.BigEndian.PutUint32(hdr[0:4], uint32(12+len(payload)))
	copy(hdr[4:8], typ)
	hdr[8] = version
	hdr[9] = byte(flags >> 16)
	hdr[10] = byte(flags >> 8)
	hdr[11] = byte(flags)
	w.Write(hdr[:])
	w.Write(payload)
}

func writeMVHD(w *bytes.Buffer, timescale, nextTrackID uint32) {
	// Version 0 mvhd (96 bytes payload)
	p := make([]byte, 96)
	binary.BigEndian.PutUint32(p[8:12], timescale)
	// duration = 0 for fMP4
	binary.BigEndian.PutUint32(p[16:20], 0x00010000) // rate 1.0
	binary.BigEndian.PutUint16(p[20:22], 0x0100)     // volume 1.0
	// identity matrix at offset 32..68
	binary.BigEndian.PutUint32(p[32:36], 0x00010000)
	binary.BigEndian.PutUint32(p[48:52], 0x00010000)
	binary.BigEndian.PutUint32(p[64:68], 0x40000000)
	binary.BigEndian.PutUint32(p[92:96], nextTrackID)
	writeFullBox(w, "mvhd", 0, 0, p)
}

func writeInitTrak(w *bytes.Buffer, tr *mp4Track) {
	var trak bytes.Buffer

	// tkhd (version 0, flags=3: enabled + in_movie)
	tkhd := make([]byte, 80)
	binary.BigEndian.PutUint32(tkhd[8:12], tr.newID)
	// duration = 0
	if !tr.isVideo {
		binary.BigEndian.PutUint16(tkhd[32:34], 0x0100) // audio volume 1.0
	}
	copy(tkhd[36:72], tr.matrix[:])
	if tr.isVideo {
		binary.BigEndian.PutUint32(tkhd[72:76], tr.width)
		binary.BigEndian.PutUint32(tkhd[76:80], tr.height)
	}
	writeFullBox(&trak, "tkhd", 0, 0x000003, tkhd)

	// mdia
	var mdia bytes.Buffer
	mdhd := make([]byte, 20)
	binary.BigEndian.PutUint32(mdhd[8:12], tr.timescale)
	// duration = 0
	binary.BigEndian.PutUint16(mdhd[16:18], tr.language)
	writeFullBox(&mdia, "mdhd", 0, 0, mdhd)

	var hdlr bytes.Buffer
	hdlr.Write(make([]byte, 4)) // pre_defined
	if tr.isVideo {
		hdlr.WriteString("vide")
		hdlr.Write(make([]byte, 12))
		hdlr.WriteString("VideoHandler\x00")
	} else {
		hdlr.WriteString("soun")
		hdlr.Write(make([]byte, 12))
		hdlr.WriteString("SoundHandler\x00")
	}
	writeFullBox(&mdia, "hdlr", 0, 0, hdlr.Bytes())

	// minf
	var minf bytes.Buffer
	if tr.isVideo {
		writeFullBox(&minf, "vmhd", 0, 1, make([]byte, 8))
	} else {
		writeFullBox(&minf, "smhd", 0, 0, make([]byte, 4))
	}

	// dinf -> dref -> url
	var urlBox bytes.Buffer
	writeFullBox(&urlBox, "url ", 0, 1, nil)
	var drefPayload bytes.Buffer
	drefPayload.Write([]byte{0, 0, 0, 1}) // entry_count = 1
	drefPayload.Write(urlBox.Bytes())
	var dref bytes.Buffer
	writeFullBox(&dref, "dref", 0, 0, drefPayload.Bytes())
	writeBox(&minf, "dinf", dref.Bytes())

	// stbl with original stsd + empty sample tables
	var stbl bytes.Buffer
	stbl.Write(tr.stsd)
	writeFullBox(&stbl, "stts", 0, 0, make([]byte, 4))
	writeFullBox(&stbl, "stsc", 0, 0, make([]byte, 4))
	writeFullBox(&stbl, "stsz", 0, 0, make([]byte, 8))
	writeFullBox(&stbl, "stco", 0, 0, make([]byte, 4))
	writeBox(&minf, "stbl", stbl.Bytes())

	writeBox(&mdia, "minf", minf.Bytes())
	writeBox(&trak, "mdia", mdia.Bytes())
	writeBox(w, "trak", trak.Bytes())
}

func writeMVEX(w *bytes.Buffer, movieTimescale uint32, duration float64, video, audio *mp4Track) {
	var mvex bytes.Buffer
	if duration > 0 && movieTimescale > 0 {
		var mehd [8]byte
		binary.BigEndian.PutUint64(mehd[:], uint64(math.Round(duration*float64(movieTimescale))))
		writeFullBox(&mvex, "mehd", 1, 0, mehd[:])
	}
	writeTrex := func(trackID uint32) {
		var trex [20]byte
		binary.BigEndian.PutUint32(trex[0:4], trackID)
		binary.BigEndian.PutUint32(trex[4:8], 1) // default_sample_description_index
		writeFullBox(&mvex, "trex", 0, 0, trex[:])
	}
	if video != nil {
		writeTrex(video.newID)
	}
	if audio != nil {
		writeTrex(audio.newID)
	}
	writeBox(w, "mvex", mvex.Bytes())
}

func writeMFHD(w *bytes.Buffer, seq uint32) {
	var p [4]byte
	binary.BigEndian.PutUint32(p[:], seq)
	writeFullBox(w, "mfhd", 0, 0, p[:])
}

// writeTRAF appends a traf box to moofPayload and returns the byte offset of
// trun's data_offset field within moofPayload so the caller can patch it.
func writeTRAF(moofPayload *bytes.Buffer, trackID uint32, isVideo, hasCTTS bool, samples []mp4Sample) int {
	var traf bytes.Buffer

	// tfhd: flags = 0x020000 (default-base-is-moof)
	var tfhd [4]byte
	binary.BigEndian.PutUint32(tfhd[:], trackID)
	writeFullBox(&traf, "tfhd", 0, 0x020000, tfhd[:])

	// tfdt: version 1 (64-bit baseMediaDecodeTime)
	var tfdt [8]byte
	binary.BigEndian.PutUint64(tfdt[:], samples[0].DTS)
	writeFullBox(&traf, "tfdt", 1, 0, tfdt[:])

	// trun
	flags := uint32(0x000001 | 0x000100 | 0x000200) // data-offset | duration | size
	version := byte(0)
	if isVideo {
		flags |= 0x000400 // sample-flags
		if hasCTTS {
			flags |= 0x000800 // sample-composition-time-offsets
			version = 1       // signed offsets
		}
	}
	perSampleBytes := 8
	if isVideo {
		perSampleBytes += 4
		if hasCTTS {
			perSampleBytes += 4
		}
	}
	trunPayload := make([]byte, 8+len(samples)*perSampleBytes)
	binary.BigEndian.PutUint32(trunPayload[0:4], uint32(len(samples)))
	// trunPayload[4:8] is data_offset placeholder.
	pos := 8
	for _, s := range samples {
		binary.BigEndian.PutUint32(trunPayload[pos:pos+4], s.Duration)
		pos += 4
		binary.BigEndian.PutUint32(trunPayload[pos:pos+4], s.Size)
		pos += 4
		if isVideo {
			var sf uint32 = 0x01010000 // depends_on=1, non_sync=1
			if s.IsSync {
				sf = 0x02000000 // depends_on=2, sync
			}
			binary.BigEndian.PutUint32(trunPayload[pos:pos+4], sf)
			pos += 4
			if hasCTTS {
				binary.BigEndian.PutUint32(trunPayload[pos:pos+4], uint32(s.CTOffset))
				pos += 4
			}
		}
	}

	// Compute position of trun data_offset inside moofPayload:
	// moofPayload.Len() + 8 (traf hdr) + traf.Len() + 12 (trun fullbox hdr) + 4 (sample_count)
	dataOffsetPos := moofPayload.Len() + 8 + traf.Len() + 12 + 4

	writeFullBox(&traf, "trun", version, flags, trunPayload)
	writeBox(moofPayload, "traf", traf.Bytes())
	return dataOffsetPos
}
