// Pure-MSE fMP4 playback controller for macOS WKWebView (enables smooth 3x playback
// on both remote HTTP(S) MP4 and local MP4 via Go's /fmp4/* remux endpoints).
function createFmp4Controller(video,endpoints,callbacks){
  const fmp4OpenURL=endpoints.open,fmp4InitURL=endpoints.init,fmp4SegURL=endpoints.seg,fmp4CloseURL=endpoints.close;
  let destroyed=false,stopped=false,sid='',manifest=null,ms=null,sb=null,objURL='',objRevoked=false;
  let openCtrl=null,segCtrl=null,pumpTimer=0,retryTimer=0;
  let initAppended=false,hasReadyFrame=false,endedSignaled=false;
  let fetchingIdx=-1,retryCount=0;
  let pendingAppend=null,pendingAppendIdx=-1,pendingRemove=null,pendingEndOfStream=false;
  const appended=new Set();

  function revokeObjURL(){
    if(objURL&&!objRevoked){
      objRevoked=true;
      try{URL.revokeObjectURL(objURL);}catch(_){}
    }
  }
  function abortSegFetch(){
    if(segCtrl){try{segCtrl.abort();}catch(_){}segCtrl=null;}
    fetchingIdx=-1;
  }
  function clearTimers(){
    if(pumpTimer){clearInterval(pumpTimer);pumpTimer=0;}
    if(retryTimer){clearTimeout(retryTimer);retryTimer=0;}
  }
  function closeServerSession(){
    if(!sid)return;
    const id=sid;sid='';
    try{fetch(fmp4CloseURL+'&sid='+encodeURIComponent(id),{method:'POST',cache:'no-store',keepalive:true}).catch(()=>{});}catch(_){}
  }

  function findSegmentIndex(t){
    if(!manifest||!manifest.segments||!manifest.segments.length)return 0;
    const segs=manifest.segments;
    if(!Number.isFinite(t)||t<=0)return 0;
    let lo=0,hi=segs.length-1;
    while(lo<=hi){
      const mid=(lo+hi)>>1;
      if(t<segs[mid].s)hi=mid-1;
      else if(t>=segs[mid].e)lo=mid+1;
      else return mid;
    }
    return Math.max(0,Math.min(segs.length-1,lo));
  }

  function getBufferedRange(t){
    if(!sb||!sb.buffered)return null;
    try{
      const b=sb.buffered;
      for(let i=0;i<b.length;i+=1){
        const s=b.start(i),e=b.end(i);
        if(t>=s-0.25&&t<=e+0.1)return {start:s,end:e};
      }
    }catch(_){}
    return null;
  }

  function evictIfNeeded(){
    if(!sb||sb.updating||!sb.buffered||!manifest)return false;
    try{
      const b=sb.buffered;
      if(b.length===0)return false;
      const t=Number.isFinite(video.currentTime)?video.currentTime:0;
      const keepBack=20;
      const keepAhead=60;
      // Remove stale back-buffer.
      const backCut=t-keepBack;
      if(backCut>5&&b.start(0)<backCut-5){
        const cut=Math.min(backCut,b.end(0));
        if(cut>b.start(0)){
          sb.remove(0,cut);
          for(const seg of manifest.segments){
            if(seg.e<=cut+0.05)appended.delete(seg.i);
          }
          return true;
        }
      }
      // Remove distant ranges left behind after a seek.
      if(b.length>1){
        for(let i=0;i<b.length;i+=1){
          const rs=b.start(i),re=b.end(i);
          if(re<t-keepBack||rs>t+keepAhead){
            sb.remove(rs,re);
            for(const seg of manifest.segments){
              if(seg.s>=rs-0.05&&seg.e<=re+0.05)appended.delete(seg.i);
            }
            return true;
          }
        }
      }
    }catch(_){}
    return false;
  }

  function flushPending(){
    if(destroyed||!sb||sb.updating||!ms)return;
    if(pendingRemove){
      const r=pendingRemove;pendingRemove=null;
      try{
        sb.remove(r[0],r[1]);
        if(manifest){
          for(const seg of manifest.segments){
            if(seg.s>=r[0]-0.05&&seg.e<=r[1]+0.05)appended.delete(seg.i);
          }
        }
        return;
      }catch(_){}
    }
    if(pendingAppend){
      const buf=pendingAppend,idx=pendingAppendIdx;
      pendingAppend=null;pendingAppendIdx=-1;
      try{
        if(endedSignaled&&ms.readyState==='ended')endedSignaled=false;
        sb.appendBuffer(buf);
        if(idx===-2)initAppended=true;
        else if(idx>=0)appended.add(idx);
        return;
      }catch(err){
        if(err&&err.name==='QuotaExceededError'&&sb.buffered&&sb.buffered.length>0){
          pendingAppend=buf;pendingAppendIdx=idx;
          const t=Number.isFinite(video.currentTime)?video.currentTime:0;
          if(t>3&&sb.buffered.start(0)<t-2){
            pendingRemove=[0,t-2];
          }else{
            const lastEnd=sb.buffered.end(sb.buffered.length-1);
            if(lastEnd>t+8)pendingRemove=[t+8,lastEnd+1];
          }
          if(pendingRemove){flushPending();return;}
        }
        handleError(3,'fmp4-append:'+(err&&err.message?err.message:'failed'));
        return;
      }
    }
    if(evictIfNeeded())return;
    if(pendingEndOfStream){
      pendingEndOfStream=false;
      if(ms.readyState==='open'&&!endedSignaled){
        try{endedSignaled=true;ms.endOfStream();}catch(_){}
      }
      return;
    }
    pump();
  }

  function handleError(code,detail){
    if(destroyed)return;
    if(!hasReadyFrame){
      destroy();
      callbacks.onFallbackNative(detail);
      return;
    }
    destroy();
    callbacks.onFatalError(code,detail);
  }

  function fetchSegment(idx){
    if(destroyed||stopped||!manifest||fetchingIdx>=0||pendingAppend)return;
    if(idx<0||idx>=manifest.segments.length)return;
    fetchingIdx=idx;
    const ctrl=typeof AbortController==='function'?new AbortController():null;
    segCtrl=ctrl;
    const url=fmp4SegURL+'&sid='+encodeURIComponent(sid)+'&i='+idx;
    fetch(url,{signal:ctrl?ctrl.signal:undefined,cache:'no-store'}).then(resp=>{
      if(!resp.ok)throw new Error('HTTP '+resp.status);
      return resp.arrayBuffer();
    }).then(buf=>{
      if(destroyed||stopped||segCtrl!==ctrl)return;
      segCtrl=null;fetchingIdx=-1;retryCount=0;
      pendingAppend=buf;pendingAppendIdx=idx;
      flushPending();
    }).catch(err=>{
      if(destroyed||stopped||segCtrl!==ctrl)return;
      segCtrl=null;fetchingIdx=-1;
      if(err&&err.name==='AbortError')return;
      if(retryCount<3){
        retryCount+=1;
        const delay=retryCount===1?300:(retryCount===2?800:1500);
        retryTimer=setTimeout(()=>{retryTimer=0;pump();},delay);
        return;
      }
      handleError(2,'fmp4-seg-'+idx+':'+(err&&err.message?err.message:'network'));
    });
  }

  function pump(){
    if(destroyed||stopped||!manifest||!sb||!initAppended)return;
    if(sb.updating||pendingAppend||pendingRemove||fetchingIdx>=0||retryTimer)return;
    const segs=manifest.segments;
    if(!segs.length)return;
    const t=Number.isFinite(video.currentTime)?video.currentTime:0;
    const rate=typeof callbacks.getRate==='function'?callbacks.getRate():1;
    const aheadTarget=Math.max(15,Math.min(30,rate*8));
    const curIdx=findSegmentIndex(t);

    // Find the first unappended segment at or after current playback position.
    let nextIdx=-1;
    for(let i=curIdx;i<segs.length;i+=1){
      if(!appended.has(i)){nextIdx=i;break;}
    }

    if(nextIdx<0){
      // All segments from curIdx through the end are appended.
      if(ms&&ms.readyState==='open'&&!endedSignaled){
        pendingEndOfStream=true;
        flushPending();
      }
      return;
    }

    // Always fetch immediately if current time is not buffered; otherwise check aheadTarget.
    const range=getBufferedRange(t);
    const ahead=range?Math.max(0,range.end-t):0;
    if(!range||nextIdx===curIdx||ahead<aheadTarget){
      fetchSegment(nextIdx);
    }
  }

  function onSeeking(){
    if(destroyed||stopped||!manifest||!initAppended)return;
    const t=Number.isFinite(video.currentTime)?video.currentTime:0;
    if(!getBufferedRange(t)){
      abortSegFetch();
      if(retryTimer){clearTimeout(retryTimer);retryTimer=0;}
      if(pendingAppendIdx>=0){pendingAppend=null;pendingAppendIdx=-1;}
      endedSignaled=false;
      pendingEndOfStream=false;
      if(sb&&!sb.updating&&ms&&ms.readyState==='open'){
        try{sb.abort();}catch(_){}
      }
    }
    pump();
  }
  function onTimeUpdate(){if(!destroyed&&!stopped)pump();}
  function onWaiting(){if(!destroyed&&!stopped)pump();}
  function onRateChange(){if(!destroyed&&!stopped)pump();}
  function onLoadedData(){if(!destroyed)hasReadyFrame=true;}

  function attachVideoListeners(){
    video.addEventListener('seeking',onSeeking);
    video.addEventListener('timeupdate',onTimeUpdate);
    video.addEventListener('waiting',onWaiting);
    video.addEventListener('ratechange',onRateChange);
    video.addEventListener('loadeddata',onLoadedData);
  }
  function detachVideoListeners(){
    if(typeof video.removeEventListener!=='function')return;
    video.removeEventListener('seeking',onSeeking);
    video.removeEventListener('timeupdate',onTimeUpdate);
    video.removeEventListener('waiting',onWaiting);
    video.removeEventListener('ratechange',onRateChange);
    video.removeEventListener('loadeddata',onLoadedData);
  }

  function open(url,startPos){
    openCtrl=typeof AbortController==='function'?new AbortController():null;
    fetch(fmp4OpenURL+'&u='+encodeURIComponent(url),{signal:openCtrl?openCtrl.signal:undefined,cache:'no-store'})
      .then(resp=>{
        if(!resp.ok)throw new Error('HTTP '+resp.status);
        return resp.json();
      })
      .then(data=>{
        openCtrl=null;
        if(destroyed||!callbacks.isCurrentGen())return;
        if(data&&data.kind==='hls'){
          destroy();
          callbacks.onDetectedHLS();
          return;
        }
        if(!data||data.unsupported||!data.sid||!data.mime||!Array.isArray(data.segments)||!data.segments.length){
          destroy();
          callbacks.onFallbackNative(data&&data.reason?data.reason:'fmp4-unsupported');
          return;
        }
        if(typeof MediaSource==='undefined'||typeof MediaSource.isTypeSupported!=='function'||!MediaSource.isTypeSupported(data.mime)){
          sid=data.sid;
          destroy();
          callbacks.onFallbackNative('mse-codec-unsupported:'+data.mime);
          return;
        }
        sid=data.sid;
        manifest=data;
        ms=new MediaSource();
        objURL=URL.createObjectURL(ms);
        attachVideoListeners();
        ms.addEventListener('sourceopen',()=>{
          if(destroyed||!callbacks.isCurrentGen())return;
          revokeObjURL();
          try{
            sb=ms.addSourceBuffer(manifest.mime);
            if('mode' in sb)sb.mode='segments';
            if(Number.isFinite(manifest.duration)&&manifest.duration>0){
              try{ms.duration=manifest.duration;}catch(_){}
            }
          }catch(err){
            handleError(4,'fmp4-sb:'+(err&&err.message?err.message:'init'));
            return;
          }
          sb.addEventListener('updateend',()=>{
            if(destroyed)return;
            if(initAppended&&Number.isFinite(manifest.duration)&&manifest.duration>0&&ms.readyState==='open'&&!sb.updating&&(!Number.isFinite(ms.duration)||Math.abs(ms.duration-manifest.duration)>0.5)){
              try{ms.duration=manifest.duration;}catch(_){}
            }
            flushPending();
          });
          sb.addEventListener('error',()=>{
            if(!destroyed)handleError(3,'fmp4-sb-error');
          });
          const ctrl=typeof AbortController==='function'?new AbortController():null;
          segCtrl=ctrl;
          fetch(fmp4InitURL+'&sid='+encodeURIComponent(sid),{signal:ctrl?ctrl.signal:undefined,cache:'no-store'})
            .then(resp=>{
              if(!resp.ok)throw new Error('init HTTP '+resp.status);
              return resp.arrayBuffer();
            })
            .then(buf=>{
              if(destroyed||segCtrl!==ctrl)return;
              segCtrl=null;
              pendingAppend=buf;pendingAppendIdx=-2;
              flushPending();
              // Pre-start periodic buffer maintenance for 3x playback.
              pumpTimer=setInterval(()=>{if(!destroyed&&!stopped)pump();},250);
              if(Number.isFinite(startPos)&&startPos>0){
                const target=Number.isFinite(manifest.duration)&&manifest.duration>0?Math.min(startPos,manifest.duration):startPos;
                try{if(video.currentTime<0.1)video.currentTime=target;}catch(_){}
              }
            })
            .catch(err=>{
              if(destroyed||segCtrl!==ctrl)return;
              segCtrl=null;
              if(err&&err.name==='AbortError')return;
              handleError(2,'fmp4-init:'+(err&&err.message?err.message:'failed'));
            });
        },{once:true});
        video.src=objURL;
      })
      .catch(err=>{
        openCtrl=null;
        if(destroyed||!callbacks.isCurrentGen())return;
        if(err&&err.name==='AbortError')return;
        destroy();
        callbacks.onFallbackNative('fmp4-open:'+(err&&err.message?err.message:'failed'));
      });
  }

  function stopLoad(){
    stopped=true;
    if(openCtrl){try{openCtrl.abort();}catch(_){}openCtrl=null;}
    abortSegFetch();
    clearTimers();
  }

  function destroy(){
    if(destroyed)return;
    destroyed=true;
    stopped=true;
    clearTimers();
    if(openCtrl){try{openCtrl.abort();}catch(_){}openCtrl=null;}
    abortSegFetch();
    detachVideoListeners();
    pendingAppend=null;pendingAppendIdx=-1;pendingRemove=null;pendingEndOfStream=false;
    if(ms){
      try{
        if(ms.readyState==='open'){
          if(sb&&!sb.updating)try{sb.abort();}catch(_){}
          ms.endOfStream();
        }
      }catch(_){}
    }
    revokeObjURL();
    sb=null;ms=null;manifest=null;
    closeServerSession();
  }

  return {open,stopLoad,destroy};
}
