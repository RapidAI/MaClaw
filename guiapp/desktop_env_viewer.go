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
<html lang="zh"><head><meta charset="utf-8"><title>电脑画面</title>
<style>html,body{margin:0;height:100%;background:#111;color:#eee}body{display:flex;align-items:center;justify-content:center}img{max-width:100%;max-height:100%;object-fit:contain;touch-action:none;outline:none;display:none}img.on{display:block}#hint{margin:0;font:13px/1.6 system-ui,-apple-system,"Segoe UI",sans-serif;color:#9aa4b2;letter-spacing:.02em}</style>
</head><body><img id="frame" alt="电脑画面" tabindex="0"><p id="hint">正在获取画面…</p><script>
const img=document.getElementById('frame'), hint=document.getElementById('hint');
const watch=new URLSearchParams(location.search).get('view_only')==='1';
let press=null, url='', scale=1, originX=0, originY=0, composing=false;
function point(ev){const b=img.getBoundingClientRect();return {x:Math.round((ev.clientX-b.left)*(img.naturalWidth/b.width)),y:Math.round((ev.clientY-b.top)*(img.naturalHeight/b.height))};}
async function send(body){await fetch('input',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(body)});}
const named={Backspace:'backspace',Delete:'delete',Enter:'enter',Escape:'escape',Tab:'tab',ArrowUp:'up',ArrowDown:'down',ArrowLeft:'left',ArrowRight:'right',Home:'home',End:'end',PageUp:'pageup',PageDown:'pagedown',Insert:'insert'};
if(!watch){
img.addEventListener('pointerdown',ev=>{img.focus();if(img.naturalWidth)press=point(ev);});
img.addEventListener('pointerup',ev=>{if(!press)return;const end=point(ev),start=press;press=null;const dx=end.x-start.x,dy=end.y-start.y;if(dx*dx+dy*dy<144)send({action:'click',x:start.x,y:start.y,scale:scale,origin_x:originX,origin_y:originY});else send({action:'scroll',x:start.x,y:start.y,dy:start.y-end.y,scale:scale,origin_x:originX,origin_y:originY});});
window.addEventListener('compositionstart',()=>{composing=true;});
window.addEventListener('compositionend',ev=>{composing=false;if(ev.data)send({action:'type',text:ev.data});});
window.addEventListener('keydown',ev=>{
if(composing||ev.isComposing)return;
if(ev.ctrlKey||ev.metaKey||ev.altKey){
const k=(ev.key||'').toLowerCase();
if(k.length!==1)return;
ev.preventDefault();
const parts=[];
if(ev.ctrlKey)parts.push('ctrl');
if(ev.metaKey)parts.push('meta');
if(ev.altKey)parts.push('alt');
if(ev.shiftKey)parts.push('shift');
parts.push(k);
send({action:'key',key:parts.join(' ')});
return;}
if(named[ev.key]){ev.preventDefault();send({action:'key',key:named[ev.key]});return;}
if(/^F([1-9]|1[0-2])$/.test(ev.key)){ev.preventDefault();send({action:'key',key:ev.key.toLowerCase()});return;}
if(ev.key&&ev.key.length===1){ev.preventDefault();send({action:'type',text:ev.key});}
});
}
async function tick(){try{const res=await fetch('frame.png?ts='+Date.now());if(!res.ok){if(!img.classList.contains('on'))hint.textContent='暂时取不到画面（HTTP '+res.status+'），正在重试…';return;}const sc=parseFloat(res.headers.get('X-Desktop-Shot-Scale'));if(sc>0)scale=sc;const region=(res.headers.get('X-Desktop-Shot-Region')||'').split(',');if(region.length===4){originX=+region[0]||0;originY=+region[1]||0;}const blob=await res.blob();const next=URL.createObjectURL(blob);img.onload=()=>{if(url)URL.revokeObjectURL(url);url=next;img.classList.add('on');hint.style.display='none';};img.src=next;}catch(e){if(!img.classList.contains('on'))hint.textContent='正在获取画面…';}}
(function loop(){tick().finally(()=>setTimeout(loop,500));})();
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
