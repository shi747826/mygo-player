package webplayer

import (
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

func testBridge(t *testing.T, file *os.File, onState func(videoState)) *bridge {
	t.Helper()
	b, err := newBridge("https://example.invalid/video.mp4", file, onState)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := b.close(); err != nil {
			t.Error(err)
		}
	})
	return b
}
func TestHTMLSourceEscaping(t *testing.T) {
	source := `https://example.invalid/video?x=</script><script>alert("injected")</script>&line=` + "\u2028\u2029"
	html := playerHTML(source, "/state?token=secret")
	if strings.Contains(html, source) || strings.Count(html, "</script>") != 1 || strings.Count(html, "<script>") != 1 {
		t.Fatal("source escaped script context")
	}
	encoded, _ := json.Marshal(source)
	if !strings.Contains(html, "const source="+string(encoded)) {
		t.Fatal("source was not encoded as JSON")
	}
	for _, part := range []string{"playsinline preload", "const video=document.getElementById('video')", "window.playerBeginSwitch", "window.playerCommand", "window.playerLoad", "defaultPlaybackRate", "mediaGeneration", "setInterval(report,500)", "自动播放被阻止", "currentTime", "duration", "readyState"} {
		if !strings.Contains(html, part) {
			t.Fatalf("missing %s", part)
		}
	}
	// 换集只能换 src：再建一个 video 会让控制监听失效并同时出声。
	for _, part := range []string{"createElement('video')", "video.after(", "video=next", "video-layer"} {
		if strings.Contains(html, part) {
			t.Fatalf("media must stay in a single video element, found %s", part)
		}
	}
	_, videoMarkup, found := strings.Cut(html, "<video")
	if !found {
		t.Fatal("missing video element")
	}
	videoTag, _, _ := strings.Cut(videoMarkup, ">")
	if strings.Contains(videoTag, " controls") {
		t.Fatal("native video controls must be hidden; the app draws its own")
	}
}

// 页面用 mediaGeneration 标记片源代际，宿主据此丢弃上一集迟到的上报。
func TestStateGenerationDecoded(t *testing.T) {
	var states []videoState
	b := testBridge(t, nil, func(s videoState) { states = append(states, s) })
	body := `{"sequence":1,"mediaGeneration":7,"currentTime":1.5,"duration":24,"readyState":4}`
	req := httptest.NewRequest("POST", "/state?token="+b.token, strings.NewReader(body))
	req.Host = b.host
	req.Header.Set("Origin", b.origin)
	req.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	b.ServeHTTP(response, req)
	if response.Code != 204 {
		t.Fatalf("got %d: %s", response.Code, response.Body.String())
	}
	if len(states) != 1 || states[0].MediaGeneration != 7 {
		t.Fatalf("mediaGeneration was not decoded: %#v", states)
	}
}
func TestStateValidation(t *testing.T) {
	var states []videoState
	b := testBridge(t, nil, func(s videoState) { states = append(states, s) })
	good := `{"sequence":1,"currentTime":1.5,"duration":24,"readyState":4,"error":0,"paused":false,"ended":false}`
	cases := []struct {
		name, method, token, origin, contentType, body, host string
		status                                               int
	}{
		{"valid", "POST", b.token, b.origin, "application/json", good, b.host, 204},
		{"bad token", "POST", "wrong", b.origin, "application/json", good, b.host, 403},
		{"foreign origin", "POST", b.token, "https://attacker.invalid", "application/json", good, b.host, 403},
		{"missing origin", "POST", b.token, "", "application/json", good, b.host, 403},
		{"null origin", "POST", b.token, "null", "application/json", good, b.host, 403},
		{"negative generation", "POST", b.token, b.origin, "application/json", `{"sequence":1,"mediaGeneration":-1,"readyState":4}`, b.host, 400},
		{"wrong method", "GET", b.token, b.origin, "application/json", good, b.host, 405},
		{"wrong host", "POST", b.token, b.origin, "application/json", good, "attacker.invalid", 403},
		{"wrong type", "POST", b.token, b.origin, "text/plain", good, b.host, 415},
		{"bad json", "POST", b.token, b.origin, "application/json", "{bad", b.host, 400},
		{"trailing", "POST", b.token, b.origin, "application/json", good + good, b.host, 400},
		{"negative time", "POST", b.token, b.origin, "application/json", strings.Replace(good, "1.5", "-1", 1), b.host, 400},
		{"invalid readiness", "POST", b.token, b.origin, "application/json", strings.Replace(good, `"readyState":4`, `"readyState":9`, 1), b.host, 400},
		{"overflow time", "POST", b.token, b.origin, "application/json", strings.Replace(good, "1.5", "999999999999", 1), b.host, 400},
		{"extra field", "POST", b.token, b.origin, "application/json", strings.TrimSuffix(good, "}") + `,"url":"secret"}`, b.host, 400},
		{"large body", "POST", b.token, b.origin, "application/json", strings.Repeat(" ", 5000) + good, b.host, 400},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, b.origin+"/state?token="+tc.token, strings.NewReader(tc.body))
			req.Host = tc.host
			req.Header.Set("Origin", tc.origin)
			req.Header.Set("Content-Type", tc.contentType)
			response := httptest.NewRecorder()
			b.ServeHTTP(response, req)
			if response.Code != tc.status {
				t.Fatalf("got %d want %d: %s", response.Code, tc.status, response.Body.String())
			}
		})
	}
	if len(states) != 1 || states[0].CurrentTime != 1.5 {
		t.Fatalf("bad state dispatch: %#v", states)
	}
	select {
	case <-b.documentReady:
	default:
		t.Fatal("document readiness not signaled")
	}
}
func TestActionValidation(t *testing.T) {
	var actions []ControlAction
	b, err := newBridge("https://example.invalid/video.mp4", nil, nil, nil, func(a ControlAction) { actions = append(actions, a) })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.close() })
	good := `{"name":"fullscreen","value":"true"}`
	for _, tc := range []struct {
		name, method, token, origin, contentType, body, host string
		status                                               int
	}{
		{"valid", "POST", b.token, b.origin, "application/json", good, b.host, 204},
		{"token", "POST", "wrong", b.origin, "application/json", good, b.host, 403},
		{"host", "POST", b.token, b.origin, "application/json", good, "attacker.invalid", 403},
		{"origin", "POST", b.token, "https://attacker.invalid", "application/json", good, b.host, 403},
		{"missing origin", "POST", b.token, "", "application/json", good, b.host, 403},
		{"type", "POST", b.token, b.origin, "text/plain", good, b.host, 415},
		{"method", "GET", b.token, b.origin, "application/json", good, b.host, 405},
		{"trailing", "POST", b.token, b.origin, "application/json", good + good, b.host, 400},
		{"unknown field", "POST", b.token, b.origin, "application/json", `{"name":"next","url":"x"}`, b.host, 400},
		{"unknown action", "POST", b.token, b.origin, "application/json", `{"name":"exec","value":"true"}`, b.host, 400},
		{"invalid boolean", "POST", b.token, b.origin, "application/json", `{"name":"fullscreen","value":"toggle"}`, b.host, 400},
		{"null", "POST", b.token, b.origin, "application/json", `null`, b.host, 400},
		{"size", "POST", b.token, b.origin, "application/json", strings.Repeat(" ", 4096) + good, b.host, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, b.origin+"/action?token="+tc.token, strings.NewReader(tc.body))
			req.Host = tc.host
			req.Header.Set("Origin", tc.origin)
			req.Header.Set("Content-Type", tc.contentType)
			response := httptest.NewRecorder()
			b.ServeHTTP(response, req)
			if response.Code != tc.status {
				t.Fatalf("got %d want %d: %s", response.Code, tc.status, response.Body.String())
			}
		})
	}
	if len(actions) != 1 || actions[0] != (ControlAction{Name: "fullscreen", Value: "true"}) {
		t.Fatalf("dispatch: %#v", actions)
	}
	for _, a := range []ControlAction{{"previous", ""}, {"next", ""}, {"quality", "1080P 高清"}, {"episode", "episode-12"}, {"autoplay", "true"}, {"portrait", "false"}, {"pin", "true"}, {"fullscreen", "false"}, {"danmaku", "false"}, {"danmakuPosition", "top"}, {"danmakuPosition", "mega"}, {"danmakuSize", "small"}, {"danmakuSpeed", "slow"}, {"danmakuSpeed", "fast"}, {"danmakuOpacity", "65"}} {
		if !validAction(a) {
			t.Fatalf("valid action rejected: %#v", a)
		}
	}
	for _, a := range []ControlAction{{"previous", "1"}, {"episode", ""}, {"quality", "\n1080P"}, {"episode", strings.Repeat("x", 257)}, {"quality", "  "}, {"pin", "1"}, {"danmaku", "1"}, {"danmakuPosition", "middle"}, {"danmakuSize", "huge"}, {"danmakuSpeed", "warp"}, {"danmakuOpacity", "5"}, {"danmakuOpacity", "101"}, {"danmakuOpacity", "abc"}} {
		if validAction(a) {
			t.Fatalf("invalid action accepted: %#v", a)
		}
	}
}

func TestStateVolumeAndRate(t *testing.T) {
	base := videoState{Sequence: 1, Volume: 1, Rate: 1}
	if !validState(base) || !validState(videoState{Sequence: 1}) || !validState(videoState{Sequence: 1, Volume: 1, Rate: 3}) {
		t.Fatal("new and legacy states must validate")
	}
	for _, pair := range [][2]float64{{-1, 1}, {1.1, 1}, {1, -1}, {1, .1}, {1, 4}, {1, 5}} {
		s := base
		s.Volume = pair[0]
		s.Rate = pair[1]
		if validState(s) {
			t.Fatalf("invalid volume/rate accepted: %v", pair)
		}
	}
}

func TestLocalMediaRangeAndToken(t *testing.T) {
	path := filepath.Join(t.TempDir(), "clip.mp4")
	content := "0123456789abcdefghijklmnopqrstuvwxyz"
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	b := testBridge(t, file, nil)
	for _, tc := range []struct {
		method, path, rangeHeader string
		status                    int
		body                      string
	}{
		{"GET", "/media?token=" + b.token, "bytes=3-7", 206, "34567"},
		{"GET", "/media?token=" + b.token, "bytes=-3", 206, "xyz"},
		{"GET", "/media?token=" + b.token, "", 200, content},
		{"HEAD", "/media?token=" + b.token, "", 200, ""},
		{"GET", "/media?token=wrong", "", 403, ""},
		{"GET", "/other?token=" + b.token, "", 404, ""},
		{"POST", "/media?token=" + b.token, "", 405, ""},
		{"GET", "/media?token=" + b.token, "bytes=500-700", 416, ""},
	} {
		t.Run(tc.method+tc.path+tc.rangeHeader, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, b.origin+tc.path, nil)
			req.Header.Set("Range", tc.rangeHeader)
			response := httptest.NewRecorder()
			b.ServeHTTP(response, req)
			if response.Code != tc.status {
				t.Fatalf("got %d want %d", response.Code, tc.status)
			}
			if tc.status < 300 && response.Body.String() != tc.body {
				t.Fatalf("body: %q", response.Body.String())
			}
			if tc.status == 206 && response.Header().Get("Accept-Ranges") != "bytes" {
				t.Fatal("missing ranges support")
			}
		})
	}
	req := httptest.NewRequest("GET", b.playerURL(), nil)
	response := httptest.NewRecorder()
	b.ServeHTTP(response, req)
	if response.Code != 200 || !strings.Contains(response.Body.String(), "/media?token=") {
		t.Fatal("local media not wired into page")
	}
	if err := b.close(); err != nil {
		t.Fatal(err)
	}
	if err := b.close(); err != nil {
		t.Fatal("close not idempotent", err)
	}
}
func TestFixtureRange(t *testing.T) {
	// 真实本机 fixture 仅通过 loopback 读取；不启动 GUI，不进行外部网络请求。
	path := filepath.Join("..", "..", "..", ".tools", "native-hevc.mp4")
	file, err := os.Open(path)
	if os.IsNotExist(err) {
		t.Skip("optional local HEVC fixture unavailable")
	}
	if err != nil {
		t.Fatal(err)
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		t.Fatal(err)
	}
	if info.Size() < 32 {
		file.Close()
		t.Fatal("fixture too small")
	}
	b := testBridge(t, file, nil)
	req, err := http.NewRequest("GET", b.origin+"/media?token="+b.token, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Range", "bytes=0-31")
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != 206 || len(body) != 32 {
		t.Fatalf("fixture range: status=%d len=%d err=%v", resp.StatusCode, len(body), err)
	}
	if !strings.Contains(string(body), "ftyp") {
		t.Fatalf("not an mp4 header: %q", body)
	}
}
func TestPlayerCommandsAndState(t *testing.T) {
	p := &Player{commands: make(chan string, 64)}
	if p.Playing() || p.Ready() {
		t.Fatal("uninitialized player reports playing/ready")
	}
	p.Play()
	p.Pause()
	p.Seek(-time.Second)
	p.SetRate(100)
	p.SetVolume(100)
	for _, want := range []string{`window.playerCommand("play",0)`, `window.playerCommand("pause",0)`, `window.playerCommand("seek",0)`, `window.playerCommand("rate",3)`, `window.playerCommand("volume",1)`} {
		if got := <-p.commands; got != want {
			t.Fatalf("command %q want %q", got, want)
		}
	}
	p.state = videoState{Sequence: 1, CurrentTime: 1.5, Duration: 24, ReadyState: 4}
	if !p.Ready() || !p.Playing() || p.Buffering() || p.Position() != 1500*time.Millisecond || p.Duration() != 24*time.Second {
		t.Fatal("invalid mapped player state")
	}
	p.state.Ended = true
	if !p.Ended() || p.Playing() {
		t.Fatal("ended state")
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	p.Play()
	if len(p.commands) != 0 || p.Page() != nil || p.Ready() {
		t.Fatal("closed player accepted commands")
	}
	if _, err := OpenURL("javascript:alert(1)", nil); err == nil {
		t.Fatal("unsafe URL accepted")
	}
	if _, err := Open(filepath.Join(t.TempDir(), "missing.mp4"), nil); err == nil {
		t.Fatal("missing path accepted")
	}
}

func TestHLSAssetsAndProxy(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/list.m3u8":
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			_, _ = w.Write([]byte("#EXTM3U\n#EXTINF:4.0,\nseg0.ts\n"))
		case "/seg0.ts":
			w.Header().Set("Content-Type", "video/mp2t")
			w.Header().Set("Accept-Ranges", "bytes")
			if r.Header.Get("Range") == "bytes=0-3" {
				w.Header().Set("Content-Range", "bytes 0-3/8")
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write([]byte("0123"))
				return
			}
			_, _ = w.Write([]byte("01234567"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	b := testBridge(t, nil, nil)

	// /hls.js requires token and serves embedded JavaScript.
	req := httptest.NewRequest(http.MethodGet, b.origin+"/hls.js?token="+b.token, nil)
	rec := httptest.NewRecorder()
	b.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "javascript") || rec.Body.Len() == 0 {
		t.Fatalf("/hls.js: code=%d ct=%q len=%d", rec.Code, rec.Header().Get("Content-Type"), rec.Body.Len())
	}

	req = httptest.NewRequest(http.MethodGet, b.origin+"/hls.js?token=wrong", nil)
	rec = httptest.NewRecorder()
	b.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("/hls.js bad token: got %d want 403", rec.Code)
	}

	// /hls-proxy streams playlist and forwards Range requests.
	req = httptest.NewRequest(http.MethodGet, b.origin+"/hls-proxy?token="+b.token+"&u="+url.QueryEscape(upstream.URL+"/list.m3u8"), nil)
	rec = httptest.NewRecorder()
	b.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/vnd.apple.mpegurl" || !strings.Contains(rec.Body.String(), "#EXTM3U") {
		t.Fatalf("/hls-proxy playlist: code=%d ct=%q body=%q", rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, b.origin+"/hls-proxy?token="+b.token+"&u="+url.QueryEscape(upstream.URL+"/seg0.ts"), nil)
	req.Header.Set("Range", "bytes=0-3")
	rec = httptest.NewRecorder()
	b.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || rec.Body.String() != "0123" || rec.Header().Get("Content-Range") != "bytes 0-3/8" {
		t.Fatalf("/hls-proxy range: code=%d range=%q body=%q", rec.Code, rec.Header().Get("Content-Range"), rec.Body.String())
	}

	// Reject non-HTTP(S) schemes and invalid methods.
	for _, tc := range []struct {
		method string
		target string
		want   int
	}{
		{http.MethodGet, "/hls-proxy?token=" + b.token + "&u=" + url.QueryEscape("file:///etc/passwd"), http.StatusBadRequest},
		{http.MethodGet, "/hls-proxy?token=" + b.token + "&u=", http.StatusBadRequest},
		{http.MethodPost, "/hls-proxy?token=" + b.token + "&u=" + url.QueryEscape(upstream.URL+"/list.m3u8"), http.StatusMethodNotAllowed},
		{http.MethodGet, "/hls-proxy?token=wrong&u=" + url.QueryEscape(upstream.URL+"/list.m3u8"), http.StatusForbidden},
	} {
		req = httptest.NewRequest(tc.method, b.origin+tc.target, nil)
		rec = httptest.NewRecorder()
		b.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("%s %s: got %d want %d", tc.method, tc.target, rec.Code, tc.want)
		}
	}
}
