// Controls share the video and ordered report queue above. All remote strings
// enter the DOM through textContent; SVG paths below are fixed local assets.
const ui=document.getElementById('player-ui');
let config={title:'',episode:0,episodes:[],currentEpisode:'',qualities:[],quality:'',autoplay:false,portrait:false,pinned:false,fullscreen:false,windowFullscreen:false,canPrevious:false,canNext:false,favorited:false,danmakuAvailable:false,danmakuEnabled:true,danmakuPosition:'full',danmakuSize:'medium',danmakuSpeed:'medium',danmakuOpacity:80};
window.playerConfigure=next=>{if(!next||typeof next!=='object')return false;const before=JSON.stringify(config);for(const key of ['title','currentEpisode','quality'])if(typeof next[key]==='string')config[key]=next[key];for(const key of ['autoplay','portrait','pinned','fullscreen','windowFullscreen','canPrevious','canNext','favorited','danmakuEnabled','danmakuAvailable'])if(typeof next[key]==='boolean')config[key]=next[key];
for(const key of ['danmakuPosition','danmakuSize','danmakuSpeed'])if(typeof next[key]==='string')config[key]=next[key];
if(Number.isInteger(next.danmakuOpacity)&&next.danmakuOpacity>=10&&next.danmakuOpacity<=100)config.danmakuOpacity=next.danmakuOpacity;if(Number.isInteger(next.episode)&&next.episode>=0)config.episode=next.episode;if(Array.isArray(next.qualities))config.qualities=next.qualities.filter(x=>typeof x==='string');if(Array.isArray(next.episodes))config.episodes=next.episodes.filter(x=>x&&typeof x.id==='string'&&Number.isInteger(x.number)).map(x=>({id:x.id,number:x.number}));if(typeof renderConfig==='function'&&JSON.stringify(config)!==before)renderConfig();return true;};
// The minimal host script harness deliberately has no UI DOM.
var renderConfig;
if(ui&&typeof ui.addEventListener==='function'){
 const get=id=>document.getElementById(id),menu=get('player-menu'),seek=get('seek'),preview=get('seek-preview');
 let dmPanelHovered=false;
 const icons={window:'M3 3h18a2 2 0 012 2v14a2 2 0 01-2 2H3a2 2 0 01-2-2V5a2 2 0 012-2zm0 5v11h18V8z',windowExit:'M3 3h18v18H3zm2 2v14h14V5zm2 4h10v8H7z',pip:'M3 5h18a2 2 0 012 2v10a2 2 0 01-2 2h-7v-2h7V7H3v4H1V7a2 2 0 012-2zm-1 7h8a2 2 0 012 2v5a2 2 0 01-2 2H2a2 2 0 01-2-2v-5a2 2 0 012-2z',play:'M8 5v14l11-7z',pause:'M6 5h4v14H6zm8 0h4v14h-4z',previous:'M5 5h2v14H5zm14 0v14L8 12z',next:'M17 5h2v14h-2zM5 5l11 7-11 7z',volume:'M3 9v6h4l5 4V5L7 9zm12-1v8a5 5 0 000-8zm0-5v2a8 8 0 010 14v2a10 10 0 000-18z',mute:'M3 9v6h4l5 4V5L7 9zm12-1 3 3 3-3 1 1-3 3 3 3-1 1-3-3-3 3-1-1 3-3-3-3z',fullscreen:'M3 3h7v2H5v5H3zm11 0h7v7h-2V5h-5zM3 14h2v5h5v2H3zm16 0h2v7h-7v-2h5z',exit:'M8 3h2v7H3V8h5zm6 0h2v5h5v2h-7zM3 14h7v7H8v-5H3zm11 0h7v2h-5v5h-2z',settings:'M10 2h4l1 3 3 1 3-1 2 4-2 2v3l2 2-2 4-3-1-3 1-1 3h-4l-1-3-3-1-3 1-2-4 2-2v-3L1 9l2-4 3 1 3-1zm2 6a4 4 0 100 8 4 4 0 000-8z',heart:'M12 21.35l-1.45-1.32C5.4 15.36 2 12.28 2 8.5 2 5.42 4.42 3 7.5 3c1.74 0 3.41.81 4.5 2.09C13.09 3.81 14.76 3 16.5 3 19.58 3 22 5.42 22 8.5c0 3.78-3.4 6.86-8.55 11.54L12 21.35zm0-2.7C16.14 14.9 19.5 11.9 19.5 8.5c0-2-1.5-3.5-3.5-3.5-1.54 0-3.04.99-3.57 2.36h-.87C11.04 5.99 9.54 5 8 5 6 5 4.5 6.5 4.5 8.5c0 3.4 3.36 6.4 7.5 10.15z',heartFill:'M12 21.35l-1.45-1.32C5.4 15.36 2 12.28 2 8.5 2 5.42 4.42 3 7.5 3c1.74 0 3.41.81 4.5 2.09C13.09 3.81 14.76 3 16.5 3 19.58 3 22 5.42 22 8.5c0 3.78-3.4 6.86-8.55 11.54L12 21.35z'};
 function icon(id,name){const button=get(id);while(button.firstChild)button.removeChild(button.firstChild);const svg=document.createElementNS('http://www.w3.org/2000/svg','svg'),path=document.createElementNS('http://www.w3.org/2000/svg','path');svg.setAttribute('viewBox','0 0 24 24');svg.setAttribute('aria-hidden','true');path.setAttribute('d',icons[name]);svg.appendChild(path);button.appendChild(svg);}
 let idle=false,idleTimer=0,silentSwitch=false,silentSwitchTimer=0,opened='',dragging=false,lastVolume=1;
 const menuButtons=['quality','episode','rate','volume-button','settings'];
 const hoverMenus=['quality','episode','rate','settings'];
 function anyPanelOpen(){return !!opened||(volumePanel&&!volumePanel.hidden)||(dmPanel&&!dmPanel.hidden);}
 function clearSilentSwitch(){silentSwitch=false;clearTimeout(silentSwitchTimer);silentSwitchTimer=0;}
 function beginSilentSwitch(){silentSwitch=true;clearTimeout(silentSwitchTimer);silentSwitchTimer=setTimeout(clearSilentSwitch,30000);}
 function scheduleIdle(){clearTimeout(idleTimer);idleTimer=0;if(!idle&&!video.paused&&!anyPanelOpen()&&!dragging)idleTimer=setTimeout(()=>{idle=true;ui.classList.add('is-idle');document.body.classList.add('player-idle');idleTimer=0;},3000);}
 function reveal(){clearSilentSwitch();idle=false;ui.classList.remove('is-idle');document.body.classList.remove('player-idle');scheduleIdle();}
 async function action(name,value=''){reveal();try{const response=await fetch(endpoint.replace('/state?','/action?'),{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({name,value:String(value)}),cache:'no-store'});if(!response.ok)hint.textContent='操作未完成，请重试';}catch(_){hint.textContent='播放器连接中断，请重试';}}
 function closeMenu(){opened='';menu.hidden=true;for(const id of menuButtons)get(id).setAttribute('aria-expanded','false');reveal();}
 function toggle(){window.playerCommand(video.paused?'play':'pause',0);reveal();}
 function full(value){void action('fullscreen',value);}
 function clock(seconds){seconds=Math.max(0,Math.floor(Number.isFinite(seconds)?seconds:0));const h=Math.floor(seconds/3600),m=Math.floor(seconds%3600/60),s=String(seconds%60).padStart(2,'0');return h?h+':'+String(m).padStart(2,'0')+':'+s:String(m).padStart(2,'0')+':'+s;}
 function sync(){icon('toggle-play',video.paused?'play':'pause');get('toggle-play').setAttribute('aria-label',video.paused?'播放':'暂停');get('time').textContent=clock(video.currentTime)+' / '+clock(video.duration);const shownRate=typeof window.playerBaseRate==='function'?window.playerBaseRate():video.playbackRate;get('rate').textContent=shownRate===1?'倍速':shownRate+'×';icon('volume-button',video.muted||video.volume===0?'mute':'volume');seek.disabled=!Number.isFinite(video.duration)||video.duration<=0;if(!dragging){seek.value=seek.disabled?'0':String(Math.round(video.currentTime/video.duration*1000));seek.style.setProperty('--progress',Number(seek.value)/10+'%');}report();}
 function item(parent,label,selected,callback){const button=document.createElement('button');button.type='button';button.className='menu-item';button.textContent=label;button.setAttribute('role','menuitemradio');button.setAttribute('aria-checked',String(selected));button.addEventListener('click',()=>{callback();closeMenu();});parent.appendChild(button);return button;}
 function drawMenu(){menu.replaceChildren();const title=document.createElement('div');title.className='menu-title';title.textContent={quality:'画质',episode:'选集',rate:'播放速度','volume-button':'音量',settings:'播放设置'}[opened];menu.appendChild(title);
  if(opened==='quality'){if(!config.qualities.length)title.textContent='暂无可选画质';for(const quality of config.qualities)item(menu,quality,quality===config.quality,()=>void action('quality',quality));}
  if(opened==='episode'){
   if(!config.episodes.length)title.textContent='暂无可选分集';
   const grid=document.createElement('div');grid.className='episode-grid';menu.appendChild(grid);
   let current=null;
   for(const episode of config.episodes){
     const button=item(grid,String(episode.number),episode.id===config.currentEpisode,()=>void action('episode',episode.id));
     if(episode.id===config.currentEpisode)current=button;
   }
   // 打开就把正在看的那一集滚到中间，而不是从第 1 集开始。
   if(current&&typeof current.scrollIntoView==='function'){
     const scroll=()=>current.scrollIntoView({block:'center'});
     if(typeof requestAnimationFrame==='function')requestAnimationFrame(scroll);else scroll();
   }
  }
  if(opened==='rate'){const baseRate=typeof window.playerBaseRate==='function'?window.playerBaseRate():video.playbackRate;for(const rate of [.5,.75,1,1.25,1.5,2,3])item(menu,rate===1?'正常 · 1×':rate+'×',rate===baseRate,()=>window.playerCommand('rate',rate));}
  if(opened==='settings'){for(const [label,key,name] of [['自动连播','autoplay','autoplay'],['竖屏模式','portrait','portrait'],['窗口置顶','pinned','pin']])item(menu,(config[key]?'✓  ':'')+label,config[key],()=>void action(name,!config[key]));const tips=document.createElement('div');tips.className='menu-shortcuts';tips.textContent='快捷键：空格 播放/暂停 · ←/→ 快退/快进（长按倍速）· ↑/↓ 音量 · M 静音 · D 弹幕 · N/P 切集 · F 全屏';menu.appendChild(tips);}
 }
 // 弹层对齐到触发按钮：水平居中在按钮上方，并限制在窗口内。
 function anchor(el,button){
   if(!el||!button||typeof button.getBoundingClientRect!=='function')return;
   const apply=()=>{
     const r=button.getBoundingClientRect();
     const w=el.offsetWidth||(el.getBoundingClientRect?el.getBoundingClientRect().width:0)||0;
     const vw=(document.documentElement&&document.documentElement.clientWidth)||window.innerWidth||0;
     if(!w||!vw)return false;
     let left=r.left+r.width/2-w/2;
     left=Math.max(8,Math.min(left,vw-w-8));
     el.style.left=left+'px';
     el.style.right='auto';
     return true;
   };
   // 面板刚从 hidden 变可见时布局可能还没生效，下一帧再对齐一次。
   if(!apply()&&typeof requestAnimationFrame==='function')requestAnimationFrame(apply);
 }
 function openMenu(id){if(opened===id){return;}closeMenu();if(typeof hideVolumePanel==='function')hideVolumePanel();if(typeof closeDm==='function')closeDm();opened=id;menu.hidden=false;menu.setAttribute('role','menu');get(id).setAttribute('aria-expanded','true');drawMenu();anchor(menu,get(id));reveal();}
 // 悬停展开：移出按钮或菜单后收起，按钮底色保持不变。
 let menuCloseTimer=0,menuHovered=false,overVolumeButton=false,overVolumePanel=false;
 function cancelMenuClose(){clearTimeout(menuCloseTimer);}
 function scheduleMenuClose(){cancelMenuClose();menuCloseTimer=setTimeout(()=>{if(!menuHovered&&!overVolumeButton&&!overVolumePanel)closeMenu();},160);}
 menu.addEventListener('mouseenter',()=>{menuHovered=true;cancelMenuClose();});
 menu.addEventListener('mouseleave',()=>{menuHovered=false;scheduleMenuClose();});
 for(const id of hoverMenus){
   const button=get(id);
   button.addEventListener('mouseenter',()=>{cancelMenuClose();openMenu(id);});
   button.addEventListener('mouseleave',()=>{scheduleMenuClose();});
   button.addEventListener('click',()=>{cancelMenuClose();openMenu(id);});
 }
 // 音量：悬停展开竖向滑杆，点图标直接静音/恢复。
 const volumePanel=get('volume-panel'),volumeSlider=get('volume-slider'),volumeValue=get('volume-value');
 function syncVolumePanel(){const v=video.muted?0:Math.round(video.volume*100);if(volumeValue)volumeValue.textContent=String(v);if(volumeSlider){volumeSlider.value=String(v);volumeSlider.style.setProperty('--vol',v+'%');}}
 function hideVolumePanel(){overVolumeButton=false;overVolumePanel=false;if(volumePanel)volumePanel.hidden=true;}
 // 指针离开按钮或面板后 150 毫秒再收起，方便从按钮移到滑杆上。
 function scheduleVolumeHide(){setTimeout(()=>{if(!overVolumeButton&&!overVolumePanel)hideVolumePanel();},150);}
 get('volume-button').addEventListener('mouseenter',()=>{cancelMenuClose();closeMenu();if(typeof closeDm==='function')closeDm();overVolumeButton=true;if(volumePanel){volumePanel.hidden=false;anchor(volumePanel,get('volume-button'));}syncVolumePanel();reveal();});
 get('volume-button').addEventListener('mouseleave',()=>{overVolumeButton=false;scheduleVolumeHide();});
 get('volume-button').addEventListener('click',()=>{overVolumeButton=true;if(volumePanel)volumePanel.hidden=false;window.playerCommand('volume',video.muted||video.volume===0?lastVolume:0);syncVolumePanel();sync();reveal();});
 if(volumePanel){volumePanel.addEventListener('mouseenter',()=>{overVolumePanel=true;cancelMenuClose();});volumePanel.addEventListener('mouseleave',()=>{overVolumePanel=false;scheduleVolumeHide();});}
 // 滚轮调音量：每格 5%，中间弹出与 B 站一致的白底提示。
 const volumeToast=get('volume-toast'),volumeToastValue=get('volume-toast-value'),volumeToastIcon=get('volume-toast-icon');
 let toastTimer=0;
 function showVolumeToast(){
   if(!volumeToast)return;
   const percent=Math.round((video.muted?0:video.volume)*100);
   if(volumeToastValue)volumeToastValue.textContent=percent+'%';
   if(volumeToastIcon)volumeToastIcon.setAttribute('d',(video.muted||video.volume===0)?icons.mute:icons.volume);
   volumeToast.classList.add('show');
   clearTimeout(toastTimer);
   toastTimer=setTimeout(()=>volumeToast.classList.remove('show'),900);
 }
 function stepsFromWheel(event){
   if(!event||!Number.isFinite(event.deltaY))return 0;
   return event.deltaY<0?1:-1;
 }
 const onWheel=event=>{
   const steps=stepsFromWheel(event);
   if(!steps)return;
   if(event.cancelable)event.preventDefault();
   const current=video.muted?0:video.volume;
   const next=Math.min(1,Math.max(0,Math.round((current+steps*0.05)*100)/100));
   if(next>0)lastVolume=next;
   window.playerCommand('volume',next);
   syncVolumePanel();sync();showVolumeToast();reveal();
 };
 // 只监听画面本身：在选集/倍速等弹层里滚动仍然是滚动列表。
 if(typeof video.addEventListener==='function')video.addEventListener('wheel',onWheel,{passive:false});
 if(volumeSlider)volumeSlider.addEventListener('input',()=>{const value=Number(volumeSlider.value)/100;if(value>0)lastVolume=value;window.playerCommand('volume',value);syncVolumePanel();sync();reveal();});
 // 弹幕设置面板：位置、字号、不透明度和开关都由应用保存在本机。
 const dmPanel=get('danmaku-panel'),dmButton=get('danmaku-button'),dmLayer=get('danmaku-layer');
 const dmPositions=typeof document.querySelectorAll==='function'?[...document.querySelectorAll('.dm-positions button')]:[],dmSizes=typeof document.querySelectorAll==='function'?[...document.querySelectorAll('.dm-sizes button')]:[],dmSpeeds=typeof document.querySelectorAll==='function'?[...document.querySelectorAll('.dm-speeds button')]:[];
 const dmOpacity=get('dm-opacity'),dmOpacityValue=get('dm-opacity-value'),dmEnabled=get('dm-enabled');
 function applyDanmaku(){
   if(!dmLayer)return;
   dmLayer.hidden=!config.danmakuAvailable||!config.danmakuEnabled;
    if(dmButton)dmButton.hidden=!config.danmakuAvailable;
    if(!config.danmakuAvailable&&dmPanel)dmPanel.hidden=true;
   if(dmLayer.dataset){dmLayer.dataset.pos=config.danmakuPosition;dmLayer.dataset.size=config.danmakuSize;dmLayer.dataset.speed=config.danmakuSpeed;}
   if(dmLayer.style)dmLayer.style.opacity=String(Math.min(100,Math.max(10,config.danmakuOpacity))/100);
   if(dmPositions.length)for(const b of dmPositions)b.setAttribute('aria-pressed',String(b.dataset.pos===config.danmakuPosition));
   if(dmSizes.length)for(const b of dmSizes)b.setAttribute('aria-pressed',String(b.dataset.size===config.danmakuSize));
   if(dmSpeeds.length)for(const b of dmSpeeds)b.setAttribute('aria-pressed',String(b.dataset.speed===config.danmakuSpeed));
   if(dmOpacity){dmOpacity.value=String(config.danmakuOpacity);dmOpacityValue.textContent=config.danmakuOpacity+'%';dmOpacity.style.setProperty('--dm-progress',config.danmakuOpacity+'%');}
   if(dmEnabled)dmEnabled.checked=!!config.danmakuEnabled;
   if(dmButton)dmButton.setAttribute('aria-pressed',String(!!config.danmakuEnabled));
 }
 var closeDm=()=>{};
 if(dmPanel&&dmButton){
 closeDm=()=>{dmPanel.hidden=true;dmButton.setAttribute('aria-expanded','false');reveal();};
 function toggleDmPanel(forceOpen){if(!config.danmakuAvailable)return;closeMenu();hideVolumePanel();const open=forceOpen===true?true:dmPanel.hidden;dmPanel.hidden=!open;dmButton.setAttribute('aria-expanded',String(open));reveal();}
 for(const b of dmPositions)b.addEventListener('click',()=>{config.danmakuPosition=b.dataset.pos;applyDanmaku();void action('danmakuPosition',b.dataset.pos);});
 for(const b of dmSizes)b.addEventListener('click',()=>{config.danmakuSize=b.dataset.size;applyDanmaku();void action('danmakuSize',b.dataset.size);});
 for(const b of dmSpeeds)b.addEventListener('click',()=>{config.danmakuSpeed=b.dataset.speed;applyDanmaku();void action('danmakuSpeed',b.dataset.speed);});
 let dmOpLast=0,dmOpTimer=0;
 if(dmOpacity){
   const sendDmOpacity=()=>{dmOpLast=Date.now();void action('danmakuOpacity',dmOpacity.value);};
   dmOpacity.addEventListener('input',()=>{config.danmakuOpacity=Number(dmOpacity.value);applyDanmaku();clearTimeout(dmOpTimer);if(Date.now()-dmOpLast>=120){sendDmOpacity();}else{dmOpTimer=setTimeout(sendDmOpacity,120);}});
   dmOpacity.addEventListener('change',()=>{clearTimeout(dmOpTimer);sendDmOpacity();});
 }
 if(dmEnabled)dmEnabled.addEventListener('change',()=>{config.danmakuEnabled=dmEnabled.checked;applyDanmaku();void action('danmaku',dmEnabled.checked?'true':'false');});
 dmButton.addEventListener('mouseenter',()=>{cancelMenuClose();toggleDmPanel(true);anchor(dmPanel,dmButton);});
 dmButton.addEventListener('mouseleave',()=>{setTimeout(()=>{if(dmPanel.hidden)return;if(dmPanelHovered)return;dmPanel.hidden=true;dmButton.setAttribute('aria-expanded','false');reveal();},180);});
 dmPanel.addEventListener('mouseenter',()=>{dmPanelHovered=true;});
 dmPanel.addEventListener('mouseleave',()=>{dmPanelHovered=false;dmPanel.hidden=true;dmButton.setAttribute('aria-expanded','false');reveal();});
 dmButton.addEventListener('click',()=>{toggleDmPanel(true);anchor(dmPanel,dmButton);});
 }
 // 点面板外收起，但不要吃掉视频的单击手势。
 if(typeof document.addEventListener==='function'&&dmPanel&&dmButton)document.addEventListener('pointerdown',event=>{if(dmPanel.hidden)return;if(dmPanel.contains(event.target)||dmButton.contains(event.target))return;closeDm();},true);
 applyDanmaku();
 renderConfig=()=>{get('player-heading').hidden=config.windowFullscreen&&!config.fullscreen;if(ui.classList){if(config.portrait)ui.classList.add('is-portrait');else ui.classList.remove('is-portrait');}const exitPortraitBtn=get('exit-portrait');if(exitPortraitBtn)exitPortraitBtn.hidden=!config.portrait;get('player-title').textContent=config.title;get('episode-label').textContent=config.episode>0?'第 '+config.episode+' 集':'';get('quality').textContent=config.quality||'画质';get('previous').disabled=!config.canPrevious;get('next').disabled=!config.canNext;const favBtn=get('favorite-button');if(favBtn){favBtn.setAttribute('aria-pressed',String(!!config.favorited));favBtn.setAttribute('aria-label',config.favorited?'取消收藏':'收藏');favBtn.setAttribute('title',config.favorited?'已收藏（点击取消）':'收藏');icon('favorite-button',config.favorited?'heartFill':'heart');}get('fullscreen').setAttribute('aria-label',config.fullscreen?'退出全屏':'全屏');icon('fullscreen',config.fullscreen?'exit':'fullscreen');get('window-fullscreen').disabled=config.fullscreen;get('window-fullscreen').setAttribute('aria-label',config.windowFullscreen?'退出窗口全屏':'窗口全屏');get('window-fullscreen').setAttribute('title',config.windowFullscreen?'退出窗口全屏（Esc）':'窗口全屏');icon('window-fullscreen',config.windowFullscreen?'windowExit':'window');applyDanmaku();if(opened)drawMenu();scheduleIdle();};
 icon('previous','previous');icon('next','next');icon('settings','settings');
 if(get('favorite-button'))get('favorite-button').addEventListener('click',()=>{config.favorited=!config.favorited;renderConfig();void action('favorite',config.favorited?'true':'false');});
 if(get('exit-portrait'))get('exit-portrait').addEventListener('click',()=>void action('portrait',false));
 get('toggle-play').addEventListener('click',toggle);video.addEventListener('click',()=>{closeMenu();toggle();});video.addEventListener('dblclick',()=>full(!config.fullscreen));
 get('previous').addEventListener('click',()=>{if(config.canPrevious)void action('previous');});get('next').addEventListener('click',()=>{if(config.canNext)void action('next');});get('fullscreen').addEventListener('click',()=>full(!config.fullscreen));
 get('window-fullscreen').addEventListener('click',()=>{if(!config.fullscreen)void action('windowFullscreen',!config.windowFullscreen);});
 icon('pip','pip');
 get('pip').addEventListener('click',()=>{
   // 页面内能直接进画中画就自己处理；否则交给应用侧（MyGo 的 Page.TogglePictureInPicture）。
   if(typeof document.exitPictureInPicture==='function'&&document.pictureInPictureElement){void document.exitPictureInPicture();reveal();return;}
   if(typeof video.requestPictureInPicture==='function'){
     video.requestPictureInPicture().then(()=>reveal()).catch(()=>{void action('pip');});
     return;
   }
   void action('pip');
 });
 function positionPreview(ratio){if(!preview||!seek)return;const pct=Math.max(0,Math.min(1,ratio));if(seek.getBoundingClientRect&&preview.style){const r=seek.getBoundingClientRect();const pw=preview.offsetWidth||44;if(r&&r.width>0){const left=Math.max(0,Math.min(r.width-pw,pct*r.width-pw/2));preview.style.left=left+'px';}else{preview.style.left=(pct*100)+'%';}}}
 function updateSeekPreview(){if(!Number.isFinite(video.duration)||video.duration<=0)return;const ratio=Number(seek.value)/1000;const position=ratio*video.duration;seek.style.setProperty('--progress',Number(seek.value)/10+'%');preview.textContent=clock(position);preview.hidden=false;positionPreview(ratio);reveal();}
 function commitSeek(){if(!Number.isFinite(video.duration)||video.duration<=0)return;const position=Number(seek.value)/1000*video.duration;window.playerCommand('seek',position);seek.style.setProperty('--progress',Number(seek.value)/10+'%');reveal();}
 seek.addEventListener('pointerdown',()=>{dragging=true;reveal();});seek.addEventListener('input',updateSeekPreview);seek.addEventListener('change',()=>{commitSeek();dragging=false;preview.hidden=true;sync();reveal();});window.addEventListener('pointerup',()=>{if(dragging){commitSeek();dragging=false;preview.hidden=true;sync();reveal();}});window.addEventListener('pointercancel',()=>{dragging=false;preview.hidden=true;reveal();});
 seek.addEventListener('pointermove',event=>{if(dragging||!Number.isFinite(video.duration)||video.duration<=0||!seek.getBoundingClientRect)return;const r=seek.getBoundingClientRect();if(!r||r.width<=0)return;const ratio=Math.max(0,Math.min(1,(event.clientX-r.left)/r.width));preview.textContent=clock(ratio*video.duration);preview.hidden=false;positionPreview(ratio);});
 seek.addEventListener('pointerleave',()=>{if(!dragging)preview.hidden=true;});
 document.addEventListener('pointermove',reveal);document.addEventListener('pointerdown',event=>{if(!menu.contains(event.target)&&!menuButtons.some(id=>get(id).contains(event.target)))closeMenu();reveal();});ui.addEventListener('focusin',reveal);ui.addEventListener('focusout',()=>setTimeout(reveal,0));
 // 长按方向键连续快进/快退，松开即恢复；短按仍保留 5 秒微调。
 const speedToast=get('speed-toast');
 let holdKey='',holdActive=false,holdTimer=0,rewindTimer=0,holdWasPaused=false;
 function showSpeedToast(text){if(!speedToast)return;speedToast.textContent=text;speedToast.classList.add('show');}
 function hideSpeedToast(){if(speedToast)speedToast.classList.remove('show');}
 function stepSeek(delta){window.playerCommand('seek',Math.max(0,Math.min(Number.isFinite(video.duration)?video.duration:Infinity,video.currentTime+delta)));sync();}
 function startHoldRight(){
   if(holdKey!=='ArrowRight'||holdActive)return;
   holdActive=true;clearTimeout(holdTimer);holdTimer=0;
   const fast=3;
   holdWasPaused=video.paused;
   if(typeof window.playerBoostRate==='function')window.playerBoostRate(fast);else video.playbackRate=fast;
   if(holdWasPaused){try{void video.play();}catch(_){}}
   showSpeedToast(fast+'× 快进中 ››');
 }
 function startHoldLeft(){
   if(holdKey!=='ArrowLeft'||holdActive)return;
   holdActive=true;clearTimeout(holdTimer);holdTimer=0;
   showSpeedToast('‹‹ 快退中');
   stepSeek(-1.5);
   rewindTimer=setInterval(()=>stepSeek(-1.5),120);
 }
 function cancelHold(){
   clearTimeout(holdTimer);holdTimer=0;
   clearInterval(rewindTimer);rewindTimer=0;
   const wasRight=holdActive&&holdKey==='ArrowRight';
   holdKey='';holdActive=false;
   if(wasRight){
     if(typeof window.playerBoostRate==='function')window.playerBoostRate(0);
     if(holdWasPaused){try{video.pause();}catch(_){}}
   }
   holdWasPaused=false;
   hideSpeedToast();
 }
 function adjustVolumeStep(steps){const current=video.muted?0:video.volume;const next=Math.min(1,Math.max(0,Math.round((current+steps*0.05)*100)/100));if(next>0)lastVolume=next;window.playerCommand('volume',next);syncVolumePanel();sync();showVolumeToast();}
 document.addEventListener('keydown',event=>{const target=event.target,tag=target&&target.tagName;if(event.key==='Escape'){event.preventDefault();cancelHold();closeMenu();hideVolumePanel();closeDm();if(config.fullscreen)full(false);else if(config.windowFullscreen)void action('windowFullscreen',false);return;}if(event.altKey||event.ctrlKey||event.metaKey||tag==='INPUT'||tag==='TEXTAREA'||tag==='SELECT'||(target&&target.isContentEditable))return;if((event.code==='Space'||event.key===' ')&&tag==='BUTTON')return;switch(event.key){case ' ':case 'Spacebar':event.preventDefault();toggle();break;case 'ArrowUp':event.preventDefault();adjustVolumeStep(1);break;case 'ArrowDown':event.preventDefault();adjustVolumeStep(-1);break;case 'm':case 'M':event.preventDefault();window.playerCommand('volume',video.muted||video.volume===0?lastVolume:0);syncVolumePanel();sync();showVolumeToast();break;case 'd':case 'D':if(!config.danmakuAvailable)return;event.preventDefault();config.danmakuEnabled=!config.danmakuEnabled;applyDanmaku();void action('danmaku',config.danmakuEnabled?'true':'false');break;case 'n':case 'N':if(!config.canNext)return;event.preventDefault();void action('next');break;case 'p':case 'P':if(!config.canPrevious)return;event.preventDefault();void action('previous');break;case 'ArrowRight':event.preventDefault();if(holdKey&&holdKey!=='ArrowRight')cancelHold();if(!holdKey){holdKey='ArrowRight';holdActive=false;if(event.repeat)startHoldRight();else holdTimer=setTimeout(startHoldRight,220);}else if(event.repeat&&!holdActive){startHoldRight();}return;case 'ArrowLeft':event.preventDefault();if(holdKey&&holdKey!=='ArrowLeft')cancelHold();if(!holdKey){holdKey='ArrowLeft';holdActive=false;if(event.repeat)startHoldLeft();else holdTimer=setTimeout(startHoldLeft,220);}else if(event.repeat&&!holdActive){startHoldLeft();}return;case 'f':case 'F':event.preventDefault();full(!config.fullscreen);break;default:return;}reveal();});
 document.addEventListener('keyup',event=>{if(event.key!=='ArrowRight'&&event.key!=='ArrowLeft')return;if(holdKey!==event.key)return;event.preventDefault();const wasActive=holdActive,dir=event.key==='ArrowLeft'?-5:5;cancelHold();if(!wasActive){stepSeek(dir);reveal();}});
 window.addEventListener('blur',cancelHold);
 document.addEventListener('visibilitychange',()=>{if(document.hidden)cancelHold();});
 for(const event of ['timeupdate','loadedmetadata','play','pause','ended','ratechange','volumechange','seeked'])video.addEventListener(event,()=>{
  sync();
  if(event==='timeupdate')return;
  if(event==='ended'){
   if(config.autoplay&&config.canNext){
    if(idle)beginSilentSwitch();
    else scheduleIdle();
   }else{
    reveal();
   }
   return;
  }
  if(event==='pause'){
   if(switching||silentSwitch||(video.ended&&config.autoplay&&config.canNext)){
    if(!idle)scheduleIdle();
   }else{
    reveal();
   }
   return;
  }
  if(event==='play'){
   if(!switching)clearSilentSwitch();
   if(!idle)scheduleIdle();
   return;
  }
  if(!idle)scheduleIdle();
 });
 video.addEventListener('error',()=>{if(video.error&&video.error.code>1)clearSilentSwitch();});
 window.addEventListener('pagehide',()=>{clearTimeout(idleTimer);clearSilentSwitch();cancelHold();});renderConfig();sync();reveal();
}
// 弹幕层：按视频时间轴投放，按轨道调度避免重叠；排不下的直接丢弃。
var danmakuCues=[],danmakuNext=0,danmakuActive=new Map(),danmakuLanes=[],danmakuOn=true,danmakuLayer=document.getElementById('danmaku-layer'),danmakuKick=null;
// 单条弹幕从右飘到左的秒数：默认适中，比原来的 7 秒慢一些。
const DANMAKU_LIVES={slow:14,medium:10,fast:7};
function danmakuLife(){const speed=(danmakuLayer&&danmakuLayer.dataset&&danmakuLayer.dataset.speed)||'medium';return DANMAKU_LIVES[speed]||DANMAKU_LIVES.medium;}
window.playerDanmaku=cues=>{for(const n of danmakuActive.values())n.remove();danmakuActive.clear();danmakuLanes.length=0;danmakuNext=0;danmakuCues=Array.isArray(cues)?cues.filter(c=>c&&Number.isFinite(c.time)&&typeof c.text==='string'&&c.text.trim()).map(c=>({time:c.time,text:c.text})).sort((a,b)=>a.time-b.time):[];if(danmakuKick)danmakuKick();return danmakuCues.length;};
window.playerDanmakuEnabled=on=>{danmakuOn=!!on;if(danmakuLayer&&danmakuLayer.classList)danmakuLayer.classList.toggle('danmaku-off',!danmakuOn);if(danmakuKick)danmakuKick();return danmakuOn;};
if(danmakuLayer&&typeof danmakuLayer.appendChild==='function'&&typeof requestAnimationFrame==='function'){
  // 不同位置可用轨道数不同；轨道排满时丢弃新弹幕，避免糊成一片。
  function laneCount(){const pos=(danmakuLayer.dataset&&danmakuLayer.dataset.pos)||'full';return pos==='mega'?10:pos==='top'?3:pos==='half'?4:8;}
  // 轨道间隔随速度和字号变化，避免慢速时挤在一起。
  function laneGap(){const size=(danmakuLayer.dataset&&danmakuLayer.dataset.size)||'medium';const ratio=size==='large'?.22:size==='small'?.15:.18;return danmakuLife()*ratio;}
  function lowerBound(t){let lo=0,hi=danmakuCues.length;while(lo<hi){const mid=(lo+hi)>>1;if(danmakuCues[mid].time<t)lo=mid+1;else hi=mid;}return lo;}
  function clearAll(){for(const n of danmakuActive.values())n.remove();danmakuActive.clear();danmakuLanes.length=0;}
  function place(i){
    const cue=danmakuCues[i],n=laneCount();
    if(danmakuLanes.length!==n)danmakuLanes.length=n;
    let lane=-1;
    for(let k=0;k<n;k++)if((danmakuLanes[k]||0)<=cue.time){lane=k;break;}
    if(lane<0)return;
    danmakuLanes[lane]=cue.time+laneGap();
    const node=document.createElement('div');
    node.className='danmaku-item';
    node.textContent=cue.text;
    node.style.top=(lane*(100/n)+2)+'%';
    danmakuLayer.appendChild(node);
    node._dmWidth=node.offsetWidth||120;
    danmakuActive.set(i,node);
  }
  let rafRunning=false;
  function shouldRun(){return danmakuOn&&!video.paused&&!video.ended&&(danmakuActive.size>0||danmakuNext<danmakuCues.length);}
  function scheduleTick(){if(rafRunning||!shouldRun())return;rafRunning=true;requestAnimationFrame(tick);}
  danmakuKick=scheduleTick;
  function tick(){
    rafRunning=false;
    const now=video.currentTime;
    if(!danmakuOn||!Number.isFinite(now))return;
    if(danmakuNext>0&&danmakuCues[danmakuNext-1]&&danmakuCues[danmakuNext-1].time>now+0.5){clearAll();danmakuNext=lowerBound(now);}
    while(danmakuNext<danmakuCues.length&&danmakuCues[danmakuNext].time<=now){place(danmakuNext);danmakuNext++;}
    const width=danmakuLayer.clientWidth||1;
    const life=danmakuLife();
    for(const [i,node] of danmakuActive){
      const elapsed=now-danmakuCues[i].time;
      if(elapsed>life){node.remove();danmakuActive.delete(i);continue;}
      if(elapsed<0)continue;
      const travel=width+(node._dmWidth||120);
      node.style.transform='translateX('+(width-elapsed/life*travel).toFixed(1)+'px)';
    }
    if(shouldRun()){rafRunning=true;requestAnimationFrame(tick);}
  }
  scheduleTick();
  video.addEventListener('play',scheduleTick);
  video.addEventListener('playing',scheduleTick);
  video.addEventListener('seeked',()=>{clearAll();danmakuNext=lowerBound(video.currentTime);scheduleTick();});
}
