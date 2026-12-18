package webplayer

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"sync"
)

const maxFMP4Sessions = 2

type fmp4Store struct {
	mu       sync.Mutex
	sessions map[string]*fmp4Remuxer
	order    []string
}

func newFMP4Store() *fmp4Store {
	return &fmp4Store{sessions: make(map[string]*fmp4Remuxer)}
}

func (s *fmp4Store) add(r *fmp4Remuxer) (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	sid := hex.EncodeToString(raw[:])

	s.mu.Lock()
	var evicted []*fmp4Remuxer
	s.sessions[sid] = r
	s.order = append(s.order, sid)
	for len(s.order) > maxFMP4Sessions {
		oldID := s.order[0]
		s.order = s.order[1:]
		if old, ok := s.sessions[oldID]; ok {
			delete(s.sessions, oldID)
			evicted = append(evicted, old)
		}
	}
	s.mu.Unlock()

	for _, old := range evicted {
		_ = old.Close()
	}
	return sid, nil
}

func (s *fmp4Store) get(sid string) *fmp4Remuxer {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessions[sid]
}

func (s *fmp4Store) remove(sid string) {
	s.mu.Lock()
	r, ok := s.sessions[sid]
	if ok {
		delete(s.sessions, sid)
		for i, id := range s.order {
			if id == sid {
				s.order = append(s.order[:i], s.order[i+1:]...)
				break
			}
		}
	}
	s.mu.Unlock()
	if ok && r != nil {
		_ = r.Close()
	}
}

func (s *fmp4Store) closeAll() {
	s.mu.Lock()
	all := make([]*fmp4Remuxer, 0, len(s.sessions))
	for _, r := range s.sessions {
		all = append(all, r)
	}
	s.sessions = make(map[string]*fmp4Remuxer)
	s.order = nil
	s.mu.Unlock()

	for _, r := range all {
		_ = r.Close()
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		http.Error(w, "序列化失败", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(data)
}

func (b *bridge) serveFMP4Open(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	raw := r.URL.Query().Get("u")
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		http.Error(w, "地址无效", http.StatusBadRequest)
		return
	}

	var src rangeSource
	if b.file != nil && raw == b.source {
		src, err = newFileRangeSource(b.file)
	} else {
		src, err = newHTTPRangeSource(r.Context(), b.proxyClient, raw)
	}
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		if errors.Is(err, errSourceIsHLS) {
			writeJSON(w, http.StatusOK, map[string]any{"kind": "hls"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"unsupported": true, "reason": err.Error()})
		return
	}

	remuxer, err := newFMP4Remuxer(r.Context(), src)
	if err != nil {
		_ = src.Close()
		if r.Context().Err() != nil {
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"unsupported": true, "reason": err.Error()})
		return
	}

	sid, err := b.fmp4.add(remuxer)
	if err != nil {
		_ = remuxer.Close()
		writeJSON(w, http.StatusOK, map[string]any{"unsupported": true, "reason": "session init failed"})
		return
	}
	writeJSON(w, http.StatusOK, remuxer.Manifest(sid))
}

func (b *bridge) serveFMP4Init(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	sess := b.fmp4.get(r.URL.Query().Get("sid"))
	if sess == nil {
		http.NotFound(w, r)
		return
	}
	data := sess.InitSegment()
	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}

func (b *bridge) serveFMP4Segment(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	sess := b.fmp4.get(r.URL.Query().Get("sid"))
	if sess == nil {
		http.NotFound(w, r)
		return
	}
	idx, err := strconv.Atoi(r.URL.Query().Get("i"))
	if err != nil || idx < 0 {
		http.Error(w, "分片索引无效", http.StatusBadRequest)
		return
	}
	data, err := sess.BuildMediaSegment(r.Context(), idx)
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		http.Error(w, "分片生成失败", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (b *bridge) serveFMP4Close(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if r.Header.Get("Origin") != b.origin {
		http.Error(w, "来源无效", http.StatusForbidden)
		return
	}
	if sid := r.URL.Query().Get("sid"); sid != "" {
		b.fmp4.remove(sid)
	}
	w.WriteHeader(http.StatusNoContent)
}
