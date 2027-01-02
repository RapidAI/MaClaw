package guiapp

import (
	"math"
	"net/http"
	"strings"
)

// desktopEnvViewerPage reports whether the path asks for the viewer page
// instead of the picture itself. Both names answer the same page: a hub
// before the viewer page existed published the other one.
func desktopEnvViewerPage(urlPath string) bool {
	return strings.HasSuffix(urlPath, "vnc.html") || strings.HasSuffix(urlPath, "view.html")
}

// writeDesktopEnvViewer serves a viewer page. The page asks for the
// picture by a relative path, so the same page works on the machine and
// behind the hub proxy, which keeps the directory.
func writeDesktopEnvViewer(w http.ResponseWriter, page string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(page))
}

// desktopEnvHostViewerHTML is the page a person watches their own computer
// through. The picture is a PNG snapshot, refreshed while the page stays
// open: the hub keeps the same address for the life of the ticket, so one
// load would freeze the screen. A watch (view_only=1) only shows the
// picture. Takeover drops that flag and the page sends clicks and
// keystrokes, mapped from the picture's pixels onto the screen. A watch
// page does not listen for either.
func desktopEnvHostViewerHTML() string {
	return `<!doctype html>
<html lang="zh"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1,maximum-scale=1,user-scalable=no"><title>电脑画面</title>
<style>html,body{margin:0;width:100%;height:100%;background:#111;color:#eee;overflow:hidden}body{display:flex;align-items:center;justify-content:center}canvas{width:100%;height:100%;object-fit:contain;touch-action:none;outline:none;display:none}canvas.on{display:block}#hint{margin:0;font:13px/1.6 system-ui,-apple-system,"Segoe UI",sans-serif;color:#9aa4b2;letter-spacing:.02em;position:absolute}#banner{position:fixed;top:56px;left:50%;transform:translateX(-50%);max-width:min(92vw,680px);text-align:center;padding:6px 14px;border-radius:16px;background:rgba(20,24,32,.92);border:1px solid rgba(255,255,255,.16);color:#fde68a;font:12px/1.4 system-ui,-apple-system,"Segoe UI",sans-serif;display:none;z-index:5;pointer-events:none}.ripple{position:fixed;width:20px;height:20px;margin:-10px 0 0 -10px;border-radius:50%;border:2px solid rgba(96,165,250,.9);pointer-events:none;z-index:4;animation:rip .32s ease-out forwards}@keyframes rip{from{transform:scale(.4);opacity:.95}to{transform:scale(1.8);opacity:0}}</style>
</head><body><canvas id="frame" tabindex="0"></canvas><p id="hint">正在获取画面…</p><div id="banner"></div><script>
const view=document.getElementById('frame'), ctx=view.getContext('2d'), hint=document.getElementById('hint'), banner=document.getElementById('banner');
let watch=new URLSearchParams(location.search).get('view_only')==='1', bannerTimer=0;
function showBanner(text,ms){if(!banner)return;clearTimeout(bannerTimer);banner.textContent=text||'';banner.style.display=text?'block':'none';if(text&&ms>0)bannerTimer=setTimeout(()=>{banner.style.display='none';},ms);}
let press=null, pressBtn=0, lastClickAt=0, lastClickPt=null, moveTimer=0, pendingMove=null;
let scale=1, originX=0, originY=0, composing=false, gen=0, ready=false, frameW=0, frameH=0, delay=0;
let ws=null, wsLive=false, wsFails=0, pollActive=false, paintChain=Promise.resolve(), wheelAcc=[0,0];
const cid=Math.random().toString(36).slice(2)+Date.now().toString(36);
function wantWidth(){
  const dpr=Math.max(1,Math.min(2,window.devicePixelRatio||1));
  const cssW=Math.max(document.documentElement.clientWidth||0,window.innerWidth||0);
  if(!cssW)return 1920;
  return Math.max(1280,Math.min(2560,Math.round(cssW*dpr/2)*2));
}
function point(ev){
  const b=view.getBoundingClientRect();
  const w=frameW||view.width||1, h=frameH||view.height||1;
  const s=Math.min(b.width/w,b.height/h)||1, ox=(b.width-w*s)/2, oy=(b.height-h*s)/2;
  return {x:Math.min(w-1,Math.max(0,Math.round((ev.clientX-b.left-ox)/s))),y:Math.min(h-1,Math.max(0,Math.round((ev.clientY-b.top-oy)/s)))};
}
function send(body){
  if(watch)return;
  if(body&&body.action!=='move')showBanner('');
  if(ws&&ws.readyState===1){try{ws.send(JSON.stringify(Object.assign({type:'input'},body)));return;}catch(_){}}
  fetch('input',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(body)}).then(r=>{
    if(!r.ok&&body&&body.action!=='move'){r.text().then(t=>showBanner((t||'输入被拒绝 (HTTP '+r.status+')').trim(),3000)).catch(()=>{});}
  }).catch(()=>{});
}
const named={Backspace:'backspace',Delete:'delete',Enter:'enter',Escape:'escape',Tab:'tab',ArrowUp:'up',ArrowDown:'down',ArrowLeft:'left',ArrowRight:'right',Home:'home',End:'end',PageUp:'pageup',PageDown:'pagedown',Insert:'insert'};
function showRipple(cx,cy){
  const el=document.createElement('div');
  el.className='ripple';el.style.left=cx+'px';el.style.top=cy+'px';
  document.body.appendChild(el);setTimeout(()=>el.remove(),340);
}
if(!watch){
window.__maclawTypeText=function(text){if(text)send({action:'type',text:String(text)});};
view.addEventListener('contextmenu',ev=>ev.preventDefault());
view.addEventListener('pointerdown',ev=>{
  view.focus();
  showRipple(ev.clientX,ev.clientY);
  try{view.setPointerCapture(ev.pointerId);}catch(_){}
  if(frameW){
    press=point(ev);pressBtn=ev.button||0;
    // Send right/left clicks immediately on pointerdown to eliminate release lag.
    if(pressBtn===2){
      send({action:'right_click',x:press.x,y:press.y,scale:scale,origin_x:originX,origin_y:originY});
      press=null;
    }else if(pressBtn===0){
      const now=Date.now();
      if(lastClickPt&&(now-lastClickAt)<350&&Math.abs(press.x-lastClickPt.x)<12&&Math.abs(press.y-lastClickPt.y)<12){
        lastClickAt=0;lastClickPt=null;
        send({action:'double_click',x:press.x,y:press.y,scale:scale,origin_x:originX,origin_y:originY});
        press=null;
      }
    }
  }
  ev.preventDefault();
});
view.addEventListener('pointermove',ev=>{
  if(!frameW||press)return;
  pendingMove=point(ev);
  if(!moveTimer){
    moveTimer=setTimeout(()=>{
      moveTimer=0;
      if(!pendingMove)return;
      const p=pendingMove;pendingMove=null;
      send({action:'move',x:p.x,y:p.y,scale:scale,origin_x:originX,origin_y:originY});
    },25);
  }
});
view.addEventListener('pointerup',ev=>{
  if(!press)return;
  const end=point(ev), start=press, btn=pressBtn;
  press=null; pressBtn=0;
  const dx=end.x-start.x, dy=end.y-start.y;
  if(btn===2){send({action:'right_click',x:end.x,y:end.y,scale:scale,origin_x:originX,origin_y:originY});ev.preventDefault();return;}
  if(dx*dx+dy*dy<144){
    const now=Date.now();
    if(lastClickPt&&(now-lastClickAt)<350&&Math.abs(end.x-lastClickPt.x)<12&&Math.abs(end.y-lastClickPt.y)<12){
      lastClickAt=0;lastClickPt=null;
      send({action:'double_click',x:end.x,y:end.y,scale:scale,origin_x:originX,origin_y:originY});
    }else{
      lastClickAt=now;lastClickPt=end;
      send({action:'click',x:end.x,y:end.y,scale:scale,origin_x:originX,origin_y:originY});
    }
  }else{
    lastClickAt=0;lastClickPt=null;
    send({action:'drag',x:start.x,y:start.y,x2:end.x,y2:end.y,scale:scale,origin_x:originX,origin_y:originY});
  }
  ev.preventDefault();
});
view.addEventListener('pointercancel',()=>{press=null;pressBtn=0;});
view.addEventListener('wheel',ev=>{
  ev.preventDefault();
  if(!frameW)return;
  const p=point(ev);
  const k=ev.deltaMode===1?33:ev.deltaMode===2?400:1;
  wheelAcc[0]+=(ev.deltaX||0)*k;
  wheelAcc[1]+=(ev.deltaY||0)*k;
  const nx=Math.max(-5,Math.min(5,Math.trunc(wheelAcc[0]/100)));
  const ny=Math.max(-5,Math.min(5,Math.trunc(wheelAcc[1]/100)));
  if(!nx&&!ny)return;
  wheelAcc[0]-=nx*100;
  wheelAcc[1]-=ny*100;
  const sc=scale>0?scale:1;
  send({action:'scroll',x:p.x,y:p.y,dx:Math.round(nx*sc),dy:Math.round(-ny*sc),scale:sc,origin_x:originX,origin_y:originY});
},{passive:false});
window.addEventListener('compositionstart',()=>{composing=true;});
window.addEventListener('compositionend',ev=>{composing=false;if(ev.data)send({action:'type',text:ev.data});});
window.addEventListener('keydown',ev=>{
if(composing||ev.isComposing)return;
if(ev.ctrlKey||ev.metaKey||ev.altKey){
const k=(ev.key||'').toLowerCase();
if(k.length!==1&&!named[ev.key])return;
ev.preventDefault();
const parts=[];
if(ev.ctrlKey)parts.push('ctrl');
if(ev.metaKey)parts.push('meta');
if(ev.altKey)parts.push('alt');
if(ev.shiftKey)parts.push('shift');
parts.push(named[ev.key]||k);
send({action:'key',key:parts.join(' ')});
return;}
if(named[ev.key]){ev.preventDefault();send({action:'key',key:named[ev.key]});return;}
if(/^F([1-9]|1[0-2])$/.test(ev.key)){ev.preventDefault();send({action:'key',key:ev.key.toLowerCase()});return;}
if(ev.key&&ev.key.length===1){ev.preventDefault();send({action:'type',text:ev.key});}
});
}
function decodeFrame(blob){
  function viaImg(){
    return new Promise((resolve,reject)=>{
      const u=URL.createObjectURL(blob), im=new Image();
      im.onload=()=>{URL.revokeObjectURL(u);resolve(im);};
      im.onerror=()=>{URL.revokeObjectURL(u);reject(new Error('decode failed'));};
      im.src=u;
    });
  }
  if(typeof createImageBitmap==='function'){
    return createImageBitmap(blob).catch(()=>viaImg());
  }
  return viaImg();
}
function showFrame(){if(ready)return;ready=true;view.classList.add('on');hint.style.display='none';if(!watch){try{view.focus();}catch(_){}}}
function ack(seq){if(ws&&ws.readyState===1){try{ws.send(JSON.stringify({type:'frame_ack',seq:seq}));}catch(_){}}}
function onStreamBinary(buf){
  const dv=new DataView(buf), hl=dv.getUint32(0);
  const h=JSON.parse(new TextDecoder().decode(new Uint8Array(buf,4,hl)));
  if(h.scale>0)scale=h.scale;
  if(typeof h.ox==='number')originX=h.ox;
  if(typeof h.oy==='number')originY=h.oy;
  if(h.w>0)frameW=h.w;
  if(h.h>0)frameH=h.h;
  if(h.mode==='rects'&&Array.isArray(h.rects)&&h.rects.length){
    let off=4+hl;
    const jobs=[];
    for(const rc of h.rects){
      const x=rc[0],y=rc[1],len=rc[4];
      const blob=new Blob([new Uint8Array(buf,off,len)],{type:h.mime||'image/jpeg'});
      off+=len;
      jobs.push(decodeFrame(blob).then(bmp=>({bmp:bmp,x:x,y:y})));
    }
    const decoded=Promise.all(jobs);
    paintChain=paintChain.then(()=>decoded).then(parts=>{
      if(h.w>0&&h.h>0&&(view.width!==h.w||view.height!==h.h)){view.width=h.w;view.height=h.h;}
      for(const p of parts){ctx.drawImage(p.bmp,p.x,p.y);if(p.bmp.close)p.bmp.close();}
      showFrame();wsLive=true;wsFails=0;ack(h.seq);
    }).catch(()=>{if(!ready)hint.textContent='画面解码失败，正在重试…';ack(h.seq);});
    return;
  }
  const blob=new Blob([new Uint8Array(buf,4+hl)],{type:h.mime||'image/jpeg'});
  const decoded=decodeFrame(blob);
  paintChain=paintChain.then(()=>decoded).then(bmp=>{
    const bw=bmp.naturalWidth||bmp.width, bh=bmp.naturalHeight||bmp.height;
    if(view.width!==bw||view.height!==bh){view.width=bw;view.height=bh;}
    ctx.drawImage(bmp,0,0);if(bmp.close)bmp.close();
    showFrame();wsLive=true;wsFails=0;ack(h.seq);
  }).catch(()=>{if(!ready)hint.textContent='画面解码失败，正在重试…';ack(h.seq);});
}
async function tick(){
if(wsLive)return;
try{
const res=await fetch('live?ts='+Date.now()+'&w='+wantWidth()+'&v='+gen+'&cid='+cid);
if(!res.ok){if(!ready)hint.textContent='暂时取不到画面（HTTP '+res.status+'），正在重试…';delay=400;return;}
const buf=await res.arrayBuffer();
if(buf.byteLength<54)return;
const dv=new DataView(buf);
if(dv.getUint32(0,true)!==0x3146424d)return;
const mode=dv.getUint8(4), fw=dv.getUint16(6,true), fh=dv.getUint16(8,true), tile=dv.getUint16(10,true);
const nextGen=dv.getUint32(14,true);
originX=dv.getInt32(26,true); originY=dv.getInt32(30,true);
const sc=dv.getFloat64(42,true); if(sc>0)scale=sc;
if(mode===0){delay=Math.min(220,delay+60);return;}
if(mode===1){
const bmp=await decodeFrame(new Blob([new Uint8Array(buf,54)],{type:'image/jpeg'}));
if(view.width!==fw||view.height!==fh){view.width=fw;view.height=fh;}
ctx.drawImage(bmp,0,0); if(bmp.close)bmp.close();
frameW=fw; frameH=fh; gen=nextGen; showFrame(); delay=0; return;
}
const count=dv.getUint32(50,true); let off=54; const jobs=[];
for(let i=0;i<count;i++){
const tx=dv.getUint16(off,true), ty=dv.getUint16(off+2,true), len=dv.getUint32(off+4,true); off+=8;
jobs.push(decodeFrame(new Blob([new Uint8Array(buf,off,len)],{type:'image/jpeg'})).then(bmp=>({bmp:bmp,x:tx*tile,y:ty*tile})));
off+=len;
}
const tiles=await Promise.all(jobs);
for(const t of tiles){ctx.drawImage(t.bmp,t.x,t.y);if(t.bmp.close)t.bmp.close();}
gen=nextGen; showFrame(); delay=0;
}catch(e){delay=500;}
}
function startLiveFallback(){
  if(pollActive)return;
  pollActive=true;
  (function loop(){if(wsLive){pollActive=false;return;}tick().finally(()=>setTimeout(loop,delay));})();
}
function connectStream(){
  if(typeof WebSocket==='undefined'){startLiveFallback();return;}
  const base=new URL('stream',location.href);
  base.protocol=location.protocol==='https:'?'wss:':'ws:';
  lastSentW=wantWidth();
  base.search='w='+lastSentW+(watch?'&view_only=1':'');
  ws=new WebSocket(base.href);ws.binaryType='arraybuffer';
  ws.onopen=()=>{
    const w=wantWidth();
    if(w!==lastSentW){try{ws.send(JSON.stringify({type:'resize',w:w}));lastSentW=w;}catch(_){}}
  };
  ws.onmessage=ev=>{
    if(ev.data instanceof ArrayBuffer){onStreamBinary(ev.data);return;}
    if(typeof ev.data==='string'){
      try{
        const m=JSON.parse(ev.data);
        if(m.type==='stream_error'){
          const reason=String(m.reason||'');
          if(!ready)hint.textContent='暂时取不到画面：'+(reason||'截屏失败');
          else showBanner('画面暂停：'+(reason||'截屏失败'),5000);
        }
        else if(m.type==='idle_warning'){showBanner('长时间未操作，将在 '+(m.seconds||30)+' 秒后自动交还控制权',0);}
        else if(m.type==='control_revoked'){watch=true;showBanner(m.reason==='idle_timeout'?'长时间未操作，已自动交还控制权':'控制权已释放',5000);try{parent.postMessage({type:'maclaw-host-control-revoked',reason:m.reason||''},'*');}catch(_){}}
        else if(m.type==='input_denied'){
          const reason=String(m.reason||'');
          if(reason==='bot_active')showBanner('Bot 正在操作这台电脑，暂不可抢占',2500);
          else if(reason.indexOf('administrator privileges')>=0)showBanner('目标窗口为管理员权限，普通权限的 MaClaw 无法向其输入（请切换到普通窗口，或在被控电脑上以管理员身份运行 MaClaw）',6000);
          else if(reason.indexOf('desktop input denied')>=0)showBanner('输入被目标系统拒绝：目标电脑可能处于锁屏、远程桌面已断开，或前台为管理员窗口（请解锁/保持控制台在线，或以管理员身份运行 MaClaw）',6000);
          else showBanner('输入未生效：'+(reason||'无权限'),3000);
        }
      }catch(_){}
    }
  };
  ws.onclose=()=>{
    ws=null;wsLive=false;wsFails++;
    if(wsFails>=2)startLiveFallback();
    setTimeout(connectStream,Math.min(5000,500*wsFails));
  };
  ws.onerror=()=>{};
}
let resizeTimer=0, lastSentW=0;
function notifyResize(){
  clearTimeout(resizeTimer);
  resizeTimer=setTimeout(()=>{
    const w=wantWidth();
    if(w===lastSentW)return;
    if(ws&&ws.readyState===1){try{ws.send(JSON.stringify({type:'resize',w:w}));lastSentW=w;}catch(_){}}
  },150);
}
window.addEventListener('resize',notifyResize);
if(typeof ResizeObserver==='function'){try{new ResizeObserver(notifyResize).observe(document.documentElement);}catch(_){}}
document.addEventListener('visibilitychange',()=>{
  if(ws&&ws.readyState===1){try{ws.send(JSON.stringify({type:'pause',paused:!!document.hidden}));}catch(_){}}
});
connectStream();
</script></body></html>`
}

// desktopEnvViewerKeys splits a chord the viewer page typed. "ctrl c" and
// "ctrl+c" are the same chord.
func desktopEnvViewerKeys(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	return strings.Fields(strings.ReplaceAll(raw, "+", " "))
}

// desktopEnvViewerPoint maps a point on the picture onto the screen.
// scale is picture pixels per screen pixel. A missing scale is one picture
// pixel per screen pixel.
func desktopEnvViewerPoint(x, y int, scale float64, originX, originY int) (int, int) {
	if scale <= 0 {
		scale = 1
	}
	return originX + int(math.Round(float64(x)/scale)), originY + int(math.Round(float64(y)/scale))
}

// desktopEnvViewerDelta maps a picture-pixel distance onto the screen.
func desktopEnvViewerDelta(delta int, scale float64) int {
	if scale <= 0 {
		scale = 1
	}
	return int(math.Round(float64(delta) / scale))
}
