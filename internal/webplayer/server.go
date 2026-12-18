package webplayer

import (
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"mygo-player/internal/plugins"
)

// ControlAction is a player UI request handled by the Go host. Boolean values
// use "true"/"false"; previous/next carry an empty value.
type ControlAction struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

//go:embed controls.html
var controlsHTML string

//go:embed controls.css
var controlsCSS string

//go:embed controls.js
var controlsJS string

//go:embed fmp4.js
var fmp4JS string

//go:embed hls.min.js
var hlsJS []byte

type videoState struct {
	Volume float64 `json:"volume"`
	Rate   float64 `json:"rate"`
	// MediaGeneration 标记页面当前加载的是第几路片源，换源时递增；
	// 宿主用它丢弃上一集迟到的状态上报。
	MediaGeneration uint64  `json:"mediaGeneration"`
	Sequence        uint64  `json:"sequence"`
	CurrentTime     float64 `json:"currentTime"`
	Duration        float64 `json:"duration"`
	ReadyState      int     `json:"readyState"`
	Error           int     `json:"error"`
	ErrorDetail     string  `json:"errorDetail,omitempty"`
	Paused          bool    `json:"paused"`
	Ended           bool    `json:"ended"`
}
type bridge struct {
	token         string
	host          string
	origin        string
	source        string
	file          *os.File
	server        *http.Server
	proxyClient   *http.Client
	fmp4          *fmp4Store
	onState       func(videoState)
	onAction      []func(ControlAction)
	documentReady chan struct{}
	readyOnce     sync.Once
	closeOnce     sync.Once
	closeErr      error
}

func newBridge(source string, file *os.File, onState func(videoState), onAction ...func(ControlAction)) (*bridge, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, errors.New("无法生成播放器会话，请重试")
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, errors.New("无法启动本机视频服务，请检查本机网络权限")
	}
	b := &bridge{token: hex.EncodeToString(raw[:]), host: listener.Addr().String(), source: source, file: file, proxyClient: newProxyClient(), fmp4: newFMP4Store(), onState: onState, onAction: append([]func(ControlAction){}, onAction...), documentReady: make(chan struct{})}
	b.origin = "http://" + b.host
	if file != nil {
		b.source = b.origin + "/media?token=" + b.token
	}
	b.server = &http.Server{Handler: b, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second, ErrorLog: log.New(io.Discard, "", 0)}
	go func() { _ = b.server.Serve(listener) }()
	return b, nil
}
func (b *bridge) playerURL() string { return b.origin + "/player?token=" + b.token }
func (b *bridge) close() error {
	b.closeOnce.Do(func() {
		if b.server != nil {
			b.closeErr = b.server.Close()
		}
		if b.fmp4 != nil {
			b.fmp4.closeAll()
		}
		if b.proxyClient != nil {
			b.proxyClient.CloseIdleConnections()
		}
		if b.file != nil {
			if err := b.file.Close(); b.closeErr == nil {
				b.closeErr = err
			}
		}
	})
	return b.closeErr
}
func (b *bridge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Host != b.host || subtle.ConstantTimeCompare([]byte(r.URL.Query().Get("token")), []byte(b.token)) != 1 {
		http.Error(w, "禁止访问", http.StatusForbidden)
		return
	}
	switch r.URL.Path {
	case "/player":
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, playerHTML(b.source, "/state?token="+b.token))
	case "/state":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if r.Header.Get("Origin") != b.origin {
			http.Error(w, "来源无效", http.StatusForbidden)
			return
		}
		if r.Header.Get("Content-Type") != "application/json" {
			http.Error(w, "格式无效", http.StatusUnsupportedMediaType)
			return
		}
		var state videoState
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&state); err != nil {
			http.Error(w, "状态无效", http.StatusBadRequest)
			return
		}
		if err := dec.Decode(new(any)); err != io.EOF || !validState(state) {
			http.Error(w, "状态无效", http.StatusBadRequest)
			return
		}
		b.readyOnce.Do(func() { close(b.documentReady) })
		// Window.Update 只安排主线程执行。这里不持锁，也不等待回调完成。
		if b.onState != nil {
			b.onState(state)
		}
		w.WriteHeader(http.StatusNoContent)
	case "/action":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if r.Header.Get("Origin") != b.origin {
			http.Error(w, "来源无效", http.StatusForbidden)
			return
		}
		if r.Header.Get("Content-Type") != "application/json" {
			http.Error(w, "格式无效", http.StatusUnsupportedMediaType)
			return
		}
		var action ControlAction
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&action); err != nil {
			http.Error(w, "操作无效", http.StatusBadRequest)
			return
		}
		if err := dec.Decode(new(any)); err != io.EOF || !validAction(action) {
			http.Error(w, "操作无效", http.StatusBadRequest)
			return
		}
		for _, callback := range b.onAction {
			if callback != nil {
				callback(action)
			}
		}
		w.WriteHeader(http.StatusNoContent)
	case "/media":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if b.file == nil {
			http.NotFound(w, r)
			return
		}
		info, err := b.file.Stat()
		if err != nil {
			http.Error(w, "文件不可读取", http.StatusGone)
			return
		}
		// 每个请求独立游标，同时保留用户打开时的文件，支持并发 Range。
		http.ServeContent(w, r, info.Name(), info.ModTime(), io.NewSectionReader(b.file, 0, info.Size()))
	case "/hls.js":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		if r.Method != http.MethodHead {
			_, _ = w.Write(hlsJS)
		}
	case "/hls-proxy":
		b.serveHLSProxy(w, r)
	case "/fmp4/open":
		b.serveFMP4Open(w, r)
	case "/fmp4/init":
		b.serveFMP4Init(w, r)
	case "/fmp4/seg":
		b.serveFMP4Segment(w, r)
	case "/fmp4/close":
		b.serveFMP4Close(w, r)
	default:
		http.NotFound(w, r)
	}
}
func validAction(a ControlAction) bool {
	switch a.Name {
	case "previous", "next", "pip":
		return a.Value == ""
	case "autoplay", "portrait", "pin", "fullscreen", "windowFullscreen", "danmaku", "favorite":
		return a.Value == "true" || a.Value == "false"
	case "danmakuPosition":
		return a.Value == "mega" || a.Value == "full" || a.Value == "half" || a.Value == "top"
	case "danmakuSize":
		return a.Value == "large" || a.Value == "medium" || a.Value == "small"
	case "danmakuSpeed":
		return a.Value == "slow" || a.Value == "medium" || a.Value == "fast"
	case "danmakuOpacity":
		n, err := strconv.Atoi(a.Value)
		return err == nil && n >= 10 && n <= 100
	case "quality", "episode":
		return len(a.Value) <= 256 && utf8.ValidString(a.Value) && strings.TrimSpace(a.Value) != "" && !strings.ContainsFunc(a.Value, unicode.IsControl)
	default:
		return false
	}
}

func validState(s videoState) bool {
	// duration 超出 time.Duration 表示范围时拒绝，避免秒数转换溢出。
	const maxSeconds = float64(int64(1<<63-1)) / float64(time.Second)
	return finite(s.Volume) && s.Volume >= 0 && s.Volume <= 1 && finite(s.Rate) && (s.Rate == 0 || (s.Rate >= .25 && s.Rate <= 3)) && s.Sequence > 0 && finite(s.CurrentTime) && finite(s.Duration) && s.CurrentTime >= 0 && s.Duration >= 0 && s.CurrentTime < maxSeconds && s.Duration < maxSeconds && s.ReadyState >= 0 && s.ReadyState <= 4 && s.Error >= 0 && s.Error <= 4 && len(s.ErrorDetail) <= 240 && utf8.ValidString(s.ErrorDetail)
}

func newProxyClient() *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.ResponseHeaderTimeout = 15 * time.Second
	tr.Proxy = plugins.ProxyFunc
	return &http.Client{
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("too many redirects")
			}
			if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
				return errors.New("unsupported redirect scheme")
			}
			return nil
		},
	}
}

func (b *bridge) serveHLSProxy(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	raw := r.URL.Query().Get("u")
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		http.Error(w, "地址无效", http.StatusBadRequest)
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, raw, nil)
	if err != nil {
		http.Error(w, "地址无效", http.StatusBadRequest)
		return
	}
	if rng := r.Header.Get("Range"); rng != "" {
		req.Header.Set("Range", rng)
	}
	resp, err := b.proxyClient.Do(req)
	if err != nil {
		http.Error(w, "媒体代理失败", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	if resp.Request != nil && resp.Request.URL != nil {
		w.Header().Set("X-Final-URL", resp.Request.URL.String())
	}
	for _, key := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges"} {
		if val := resp.Header.Get(key); val != "" {
			w.Header().Set(key, val)
		}
	}
	w.WriteHeader(resp.StatusCode)
	if r.Method != http.MethodHead {
		_, _ = io.Copy(w, resp.Body)
	}
}

func playerHTML(source, stateURL string) string {
	// encoding/json 默认转义 < > & 及 U+2028/2029，URL 不可退出 script 上下文。
	src, _ := json.Marshal(source)
	state, _ := json.Marshal(stateURL)
	return `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>视频播放</title><style>` + controlsCSS + `</style></head><body><video id="video" playsinline preload="auto"></video><div id="hint" role="status" aria-live="polite"></div>` + controlsHTML + `<script>
(()=>{'use strict';const hint=document.getElementById('hint');const video=document.getElementById('video');
const source=` + string(src) + `, endpoint=` + string(state) + `;
const hlsScriptURL=endpoint.replace('/state?','/hls.js?'),hlsProxyURL=endpoint.replace('/state?','/hls-proxy?');
const isChromium=typeof navigator!=='undefined'&&/\bChrome\//i.test(navigator.userAgent||'');
const isMacOS=!isChromium&&typeof navigator!=='undefined'&&/Macintosh|Mac OS X/i.test(navigator.userAgent||'');
const hasMSE=typeof MediaSource!=='undefined'&&typeof MediaSource.isTypeSupported==='function'&&typeof URL!=='undefined'&&typeof URL.createObjectURL==='function';
const nativeHLS=!isChromium&&typeof video.canPlayType==='function'&&video.canPlayType('application/vnd.apple.mpegurl')!=='';
const preferHlsJS=isChromium||!nativeHLS||(isMacOS&&hasMSE);
const preferFmp4MSE=isMacOS&&hasMSE;
let sequence=0,sending=false,pending=null,wantPlay=false,lastReport='',loadFailure=false,loadErrorCode=0,loadErrorDetail='';
// 单元素播放：video 元素永不替换，换集只换 src，所以控制条的 timeupdate/click
// 监听始终有效（进度条时间不再停在上一集）。generation 标识当前片源代号。
let generation=0,switching=false,playToken=0,pendingStart=0,pendingSeek=false,desiredRate=1,boostRate=0,applyingRate=false,silenced=false,resumeVolume=1;
let hls=null,hlsPromise=null,hlsTried=false,hlsActive=false,nativeHlsTried=false,hlsNetRecoveries=0,hlsMediaRecoveries=0,currentURL='';
let fmp4=null,fmp4Active=false,fmp4Tried=false;
` + fmp4JS + `
function effectiveRate(){return boostRate>0?boostRate:desiredRate;}
function snapshot(){const mediaErr=(hlsActive||fmp4Active)?0:(video.error?video.error.code:0);const errCode=loadFailure?(loadErrorCode||4):mediaErr;const rawDetail=loadFailure?loadErrorDetail:(mediaErr&&video.error&&video.error.message?String(video.error.message).slice(0,200):'');const errDetail=errCode?(rawDetail||('native='+(nativeHLS?1:0)+' hls='+(hlsTried?1:0)+' fmp4='+(fmp4Tried?1:0)+' code='+errCode)):'';return {sequence:++sequence,mediaGeneration:generation,currentTime:Number.isFinite(video.currentTime)?video.currentTime:0,duration:Number.isFinite(video.duration)?video.duration:0,readyState:video.readyState,error:errCode,errorDetail:errDetail,paused:video.paused,ended:video.ended,volume:video.muted?0:video.volume,rate:boostRate>0?desiredRate:video.playbackRate};}
async function flush(){if(sending)return;sending=true;try{while(pending){const body=pending;pending=null;try{const response=await fetch(endpoint,{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(body),cache:'no-store'});if(response.ok)lastReport=JSON.stringify({...body,sequence:0});}catch(_){}}}finally{sending=false;}}
function report(){const next=snapshot();if(!sending&&JSON.stringify({...next,sequence:0})===lastReport)return;pending=next;void flush();}
// playToken 让换集时尚未完成的 play() 失效，避免旧片源在静音后又出声。
async function play(){if(!wantPlay||switching)return;const token=++playToken;let started=false;try{await video.play();started=true;}catch(error){if(token!==playToken)return;if(!wantPlay||error.name==='AbortError')return;video.muted=true;try{await video.play();started=true;}catch(_){hint.textContent='自动播放被阻止';}}if(token!==playToken){if(switching)try{video.pause();}catch(_){}return;}if(started)report();}
// video.load() 会把 playbackRate 重置成 defaultPlaybackRate，两者一起设置才保得住 2 倍速。
function applyRate(){applyingRate=true;const target=effectiveRate();try{video.defaultPlaybackRate=target;if(video.playbackRate!==target)video.playbackRate=target;}catch(_){}applyingRate=false;}
function restoreSound(){if(!silenced)return;silenced=false;video.muted=false;video.volume=resumeVolume;}
function isHlsUrl(u){try{const p=new URL(u);if(/\.m3u8$/i.test(p.pathname)||/^\/hls(?:\/|$)/i.test(p.pathname))return true;for(const v of p.searchParams.values())if(/\.m3u8(?:$|[?#])/i.test(v))return true;}catch(_){}return false;}
function destroyHls(){hlsActive=false;if(!hls)return;try{hls.destroy();}catch(_){}hls=null;}
function destroyFmp4(){fmp4Active=false;if(!fmp4)return;try{fmp4.destroy();}catch(_){}fmp4=null;}
function loadNative(url){destroyHls();destroyFmp4();video.src=url;applyRate();video.load();applyRate();}
function ensureHls(){if(window.Hls)return Promise.resolve(window.Hls);if(!hlsPromise)hlsPromise=new Promise((resolve,reject)=>{const s=document.createElement('script');s.src=hlsScriptURL;s.onload=()=>window.Hls?resolve(window.Hls):reject(new Error('hls unavailable'));s.onerror=()=>reject(new Error('hls load failed'));(document.head||document.body).appendChild(s);});return hlsPromise;}
function failLoad(code,detail){loadFailure=true;loadErrorCode=code||4;loadErrorDetail=detail?String(detail).slice(0,200):'';hint.textContent='视频加载失败，请刷新地址或更换清晰度。';report();}
function loadWithHls(url,gen){
  hlsTried=true;hlsNetRecoveries=0;hlsMediaRecoveries=0;destroyFmp4();destroyHls();hlsActive=true;
  const fallbackOrFail=(code,detail)=>{
    destroyHls();
    if(gen!==generation)return;
    if(nativeHLS&&!nativeHlsTried){nativeHlsTried=true;loadNative(url);return;}
    failLoad(code,detail);
  };
  try{if(typeof video.hasAttribute==='function'?video.hasAttribute('src'):!!video.src)video.removeAttribute('src');}catch(_){}
  ensureHls().then(Hls=>{
    if(gen!==generation)return;
    if(!Hls||!Hls.isSupported()){fallbackOrFail(4,'hls unsupported');return;}
    const inst=new Hls({enableWorker:!isMacOS,lowLatencyMode:false,backBufferLength:30,nudgeOffset:0.2,nudgeMaxRetry:5,manifestLoadingTimeOut:20000,manifestLoadingMaxRetry:4,levelLoadingTimeOut:20000,levelLoadingMaxRetry:4,fragLoadingTimeOut:30000,fragLoadingMaxRetry:6,startPosition:pendingStart>0?pendingStart:-1,xhrSetup:(xhr,reqUrl)=>{if(/^https?:\/\//.test(reqUrl)){xhr.open('GET',hlsProxyURL+'&u='+encodeURIComponent(reqUrl),true);try{Object.defineProperty(xhr,'responseURL',{get:()=>{try{return (typeof xhr.getResponseHeader==='function'&&xhr.getResponseHeader('X-Final-URL'))||reqUrl;}catch(_){return reqUrl;}},configurable:true});}catch(_){}}}});
    hls=inst;
    inst.on(Hls.Events.FRAG_BUFFERED,()=>{if(gen===generation&&hls===inst){hlsNetRecoveries=0;hlsMediaRecoveries=0;}});
    inst.on(Hls.Events.ERROR,(_,data)=>{
      if(!data||!data.fatal||gen!==generation||hls!==inst)return;
      if(hlsNetRecoveries<3&&data.type===Hls.ErrorTypes.NETWORK_ERROR){hlsNetRecoveries+=1;inst.startLoad();return;}
      if(hlsMediaRecoveries<2&&data.type===Hls.ErrorTypes.MEDIA_ERROR){hlsMediaRecoveries+=1;if(hlsMediaRecoveries===2&&typeof inst.swapAudioCodec==='function')inst.swapAudioCodec();inst.recoverMediaError();return;}
      const code=data.type===Hls.ErrorTypes.NETWORK_ERROR?2:(data.type===Hls.ErrorTypes.MEDIA_ERROR?3:4);
      const status=data.response&&data.response.code?(' HTTP '+data.response.code):'';
      const detail=(data.type||'hls')+':'+(data.details||'unknown')+status+(data.reason?(' '+data.reason):'');
      fallbackOrFail(code,detail);
    });
    inst.loadSource(url);inst.attachMedia(video);applyRate();
  }).catch(err=>{if(gen===generation)fallbackOrFail(4,err&&err.message?err.message:'hls init failed');});
}
function loadWithFmp4(url,gen){
  fmp4Tried=true;destroyHls();destroyFmp4();fmp4Active=true;
  const inst=createFmp4Controller(video,{
    open:endpoint.replace('/state?','/fmp4/open?'),
    init:endpoint.replace('/state?','/fmp4/init?'),
    seg:endpoint.replace('/state?','/fmp4/seg?'),
    close:endpoint.replace('/state?','/fmp4/close?')
  },{
    isCurrentGen:()=>gen===generation&&fmp4===inst,
    getRate:()=>effectiveRate(),
    onDetectedHLS:()=>{
      if(gen!==generation)return;
      fmp4=null;fmp4Active=false;
      if(preferHlsJS)loadWithHls(url,gen);else{nativeHlsTried=true;loadNative(url);}
    },
    onFallbackNative:()=>{
      if(gen!==generation)return;
      fmp4=null;fmp4Active=false;
      loadNative(url);
    },
    onFatalError:(code,detail)=>{
      if(gen!==generation)return;
      fmp4=null;fmp4Active=false;
      failLoad(code,detail);
    }
  });
  fmp4=inst;
  inst.open(url,pendingStart);
  applyRate();
}
function loadMedia(url){
  destroyHls();destroyFmp4();currentURL=url;hlsTried=false;hlsActive=false;nativeHlsTried=false;fmp4Tried=false;fmp4Active=false;loadFailure=false;loadErrorCode=0;loadErrorDetail='';
  if(isHlsUrl(url)){
    if(preferHlsJS){loadWithHls(url,generation);return;}
    nativeHlsTried=true;
    video.src=url;applyRate();video.load();applyRate();
    return;
  }
  if(preferFmp4MSE){loadWithFmp4(url,generation);return;}
  video.src=url;applyRate();video.load();applyRate();
}
const events=['loadedmetadata','loadeddata','canplay','canplaythrough','play','playing','pause','waiting','stalled','seeking','seeked','ended','durationchange','ratechange','volumechange','error'];
for(const event of events)video.addEventListener(event,()=>{
  if(event==='error'){
    const code=video.error?video.error.code:0;
    if(code<=1)return;/*换源打断不算失败*/
    if(hlsActive)return;/*HLS 模式错误由 Hls.Events.ERROR 统一上报*/
    if(fmp4Active){
      const gen=generation,u=currentURL;
      destroyFmp4();
      if(video.readyState<2&&u){loadNative(u);return;}
      failLoad(code||3,video.error&&video.error.message?video.error.message:'fmp4-video-error');
      return;
    }
    if(!hlsTried&&(code===3||code===4)&&currentURL){
      const gen=generation,u=currentURL;hlsTried=true;
      if(isHlsUrl(u)){loadWithHls(u,gen);return;}
      fetch(hlsProxyURL+'&u='+encodeURIComponent(u),{method:'HEAD',cache:'no-store'}).then(r=>{
        if(gen!==generation)return;
        const ct=(r&&r.headers&&typeof r.headers.get==='function'&&r.headers.get('content-type'))||'';
        if(/mpegurl/i.test(ct))loadWithHls(u,gen);else failLoad(code,video.error&&video.error.message?video.error.message:('native-head-ct='+(ct||'none')));
      }).catch(()=>{if(gen===generation)failLoad(code,video.error&&video.error.message?video.error.message:'native-head-failed');});
      return;
    }
    loadFailure=true;loadErrorCode=code||4;loadErrorDetail=video.error&&video.error.message?String(video.error.message).slice(0,200):'';hint.textContent='视频加载失败，请刷新地址或更换清晰度。';
  }
  if(event==='ratechange'&&!applyingRate&&video.playbackRate!==effectiveRate())applyRate();
  if(event==='loadedmetadata'){if(pendingSeek){pendingSeek=false;if(pendingStart>0){try{video.currentTime=Number.isFinite(video.duration)&&video.duration>0?Math.min(pendingStart,video.duration):pendingStart;}catch(_){}}}applyRate();}
  if((event==='loadedmetadata'||event==='canplay')&&wantPlay&&!switching)void play();
  report();
});
window.playerMode=()=>fmp4Active?'fmp4-mse':(hlsActive?'hls-mse':'native');
window.playerBaseRate=()=>desiredRate;
window.playerBoostRate=rate=>{boostRate=Number.isFinite(rate)&&rate>0?Math.max(.25,Math.min(3,rate)):0;applyRate();return boostRate;};
window.playerCommand=(command,value)=>{switch(command){case 'play':wantPlay=true;void play();break;case 'pause':wantPlay=false;video.pause();break;case 'seek':video.currentTime=Number.isFinite(video.duration)?Math.min(value,video.duration):value;break;case 'rate':if(Number.isFinite(value)){desiredRate=Math.max(.25,Math.min(3,value));applyRate();}break;case 'volume':video.volume=value;video.muted=value===0;if(value>0){resumeVolume=value;silenced=false;}break;}report();return true;};
// 宿主开始解析下一集时调用：立刻静音并暂停旧片源，保留最后一帧和全屏状态，
// 同时让未完成的 play() 失效。之后的 playerLoad 换源并恢复声音与播放。
window.playerBeginSwitch=()=>{if(switching)return true;switching=true;boostRate=0;playToken+=1;if(hls)try{hls.stopLoad();}catch(_){}if(fmp4)try{fmp4.stopLoad();}catch(_){}if(!video.muted){silenced=true;resumeVolume=video.volume;video.muted=true;}try{video.pause();}catch(_){}report();return true;};
// latest-wins：连续换源只有最后一次生效，前一次由 load() 打断，不再创建第二个
// video 元素，因此同一时刻最多只有一路音频。
window.playerLoad=(url,start)=>{if(typeof url!=='string'||!/^https?:\/\//.test(url))return false;generation+=1;boostRate=0;loadFailure=false;loadErrorCode=0;loadErrorDetail='';playToken+=1;pendingStart=Number.isFinite(start)&&start>0?start:0;pendingSeek=pendingStart>0;try{video.pause();}catch(_){}switching=false;loadMedia(url);restoreSound();if(wantPlay)void play();report();return true;};
applyRate();loadMedia(source);report();const timer=setInterval(report,500);window.addEventListener('pagehide',()=>{clearInterval(timer);destroyHls();destroyFmp4();video.pause();});
` + controlsJS + `
})();</script></body></html>`
}
