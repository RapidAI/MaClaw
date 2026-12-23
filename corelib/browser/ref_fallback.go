package browser

import (
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"
)

// Ref click fallback. A probe ref can come without any selector or backend
// node (seen live 10-22 on Zhihu's 发布 / topic controls: "ref @e42 has no
// selector candidates; run probe again", twice in one run). Instead of
// failing, the element is found again by its accessible name (and role) on
// the live page and clicked at its center with real mouse events; when no
// element by that name is visible, the probe bounding-box center is used.

const refByNameExpr = `(function(name, role){
const norm=s=>(s||"").replace(/\s+/g," ").trim().toLowerCase();
const want=norm(name); if(!want) return JSON.stringify({});
const sel='button,a[href],input,textarea,select,summary,label,[role],[tabindex],[contenteditable=""],[contenteditable=true]';
let best=null,score=0;
for(const el of document.querySelectorAll(sel)){
  const r=el.getBoundingClientRect(); if(r.width<1||r.height<1) continue;
  const st=getComputedStyle(el); if(st.visibility==="hidden"||st.display==="none") continue;
  const label=norm(el.getAttribute("aria-label")||el.getAttribute("placeholder")||el.innerText||el.value||el.title);
  let sc=0; if(label===want) sc=3; else if(label.startsWith(want)&&label.length<=want.length+4) sc=1; else continue;
  if(role && norm(el.getAttribute("role")||el.tagName)===norm(role)) sc+=1;
  if(sc>score){score=sc;best=el}
}
if(!best) return JSON.stringify({});
best.scrollIntoView({block:"center",inline:"center"});
const r=best.getBoundingClientRect();
const top=document.elementFromPoint(r.left+r.width/2,r.top+r.height/2);
return JSON.stringify({x:r.left+r.width/2,y:r.top+r.height/2,found:true,disabled:!!(best.disabled||best.getAttribute("aria-disabled")==="true"),covered:!!(top&&top!==best&&!best.contains(top))});
})(%s,%s)`

type refPoint struct {
	X        float64 `json:"x"`
	Y        float64 `json:"y"`
	Found    bool    `json:"found"`
	Disabled bool    `json:"disabled"`
	Covered  bool    `json:"covered"`
}

// refFallbackPoint locates a selector-less ref on the live page.
func (s *Session) refFallbackPoint(resolved *BrowserElementRef) (refPoint, string, error) {
	var p refPoint
	if resolved == nil {
		return p, "", fmt.Errorf("browser ref is nil")
	}
	name := strings.TrimSpace(resolved.Name)
	if name == "" {
		name = strings.TrimSpace(resolved.Text)
	}
	if name != "" && (resolved.FrameID == "" || resolved.FrameID == "main") {
		n, _ := json.Marshal(name)
		r, _ := json.Marshal(resolved.Role)
		if raw, err := s.eval(fmt.Sprintf(refByNameExpr, n, r), false, 3*time.Second); err == nil && json.Unmarshal([]byte(raw), &p) == nil && p.Found {
			if p.Disabled {
				return p, "name", fmt.Errorf("ref %s (%q) is disabled on the page; it cannot be clicked yet", resolved.Ref, name)
			}
			return p, "name", nil
		}
	}
	b := resolved.BoundingBox
	if b.Width >= 1 && b.Height >= 1 {
		x, y := b.X+b.Width/2, b.Y+b.Height/2
		inside, measured := refPointInsideViewport(s, x, y)
		if !inside {
			if measured {
				return p, "", fmt.Errorf("ref %s probe box is outside the current viewport at %.0f,%.0f; run probe again instead of clicking a stale off-screen point", resolved.Ref, x, y)
			}
			return p, "", fmt.Errorf("ref %s probe box has a negative viewport coordinate at %.0f,%.0f; run probe again instead of clicking a stale off-screen point", resolved.Ref, x, y)
		}
		return refPoint{X: x, Y: y}, "bbox", nil
	}
	return p, "", fmt.Errorf("ref %s has no selector candidates and no name or box to find it again; run probe again", resolved.Ref)
}

// refPointInsideViewport keeps the bbox fallback from synthesizing real mouse
// clicks outside the visible viewport. Probe boxes are viewport coordinates,
// not document coordinates: after scrolling, a negative or huge center is a
// stale point, not a valid click target.
func refPointInsideViewport(s *Session, x, y float64) (inside, measured bool) {
	if x < 0 || y < 0 {
		return false, false
	}
	if s == nil {
		return true, false
	}
	raw, err := s.eval(`JSON.stringify({w:innerWidth,h:innerHeight})`, false, 2*time.Second)
	if err != nil {
		return true, false
	}
	var vp struct {
		W float64 `json:"w"`
		H float64 `json:"h"`
	}
	if json.Unmarshal([]byte(raw), &vp) != nil || vp.W <= 0 || vp.H <= 0 {
		return true, false
	}
	return x <= vp.W && y <= vp.H, true
}

// clickPoint sends a real left click at viewport coordinates.
func (s *Session) clickPoint(x, y float64) error {
	s.mu.Lock()
	client := s.client
	s.mu.Unlock()
	if client == nil {
		return fmt.Errorf("browser session not connected")
	}
	emulatePageFocus(client, "")
	_, _ = client.Send("Input.dispatchMouseEvent", map[string]interface{}{"type": "mouseMoved", "x": x, "y": y}, DefaultCmdTimeout)
	if _, err := client.Send("Input.dispatchMouseEvent", map[string]interface{}{"type": "mousePressed", "x": x, "y": y, "button": "left", "clickCount": 1}, DefaultCmdTimeout); err != nil {
		return fmt.Errorf("mousePressed: %w", err)
	}
	_, err := client.Send("Input.dispatchMouseEvent", map[string]interface{}{"type": "mouseReleased", "x": x, "y": y, "button": "left", "clickCount": 1}, DefaultCmdTimeout)
	return err
}

// clickRefFallback clicks a ref that has no selector and no backend node.
func (s *BrowserAgentSession) clickRefFallback(resolved *BrowserElementRef) (string, error) {
	if s == nil || s.session == nil {
		return "", fmt.Errorf("browser session not connected")
	}
	p, how, err := s.session.refFallbackPoint(resolved)
	if err != nil {
		return "", err
	}
	if err := s.session.clickPoint(p.X, p.Y); err != nil {
		return "", err
	}
	log.Printf("[browser] ref %s had no selector; clicked by %s at %.0f,%.0f", resolved.Ref, how, p.X, p.Y)
	return fmt.Sprintf("%s (by %s at %.0f,%.0f)", resolved.Ref, how, p.X, p.Y), nil
}

// typeRefFallback focuses a selector-less ref by clicking its live center and
// types into it via CDP Input.insertText, mirroring clickRefFallback so
// probe refs without CSS selector candidates work reliably for action=type
// instead of failing immediately with "no usable selector candidates".
func (s *BrowserAgentSession) typeRefFallback(resolved *BrowserElementRef, text string, appendText bool) (string, error) {
	if s == nil || s.session == nil {
		return "", fmt.Errorf("browser session not connected")
	}
	p, how, err := s.session.refFallbackPoint(resolved)
	if err != nil {
		return "", err
	}
	if err := s.session.clickPoint(p.X, p.Y); err != nil {
		return "", err
	}
	s.session.mu.Lock()
	client := s.session.client
	s.session.mu.Unlock()
	if client == nil {
		return "", fmt.Errorf("browser session not connected")
	}
	if !appendText {
		// Select-all + Backspace clears standard inputs and contenteditable fields.
		_, _ = client.Send("Input.dispatchKeyEvent", map[string]interface{}{
			"type": "rawKeyDown", "key": "a", "code": "KeyA", "windowsVirtualKeyCode": 65, "modifiers": 2,
		}, DefaultCmdTimeout)
		_, _ = client.Send("Input.dispatchKeyEvent", map[string]interface{}{
			"type": "keyUp", "key": "a", "code": "KeyA", "windowsVirtualKeyCode": 65, "modifiers": 2,
		}, DefaultCmdTimeout)
		_, _ = client.Send("Input.dispatchKeyEvent", map[string]interface{}{
			"type": "rawKeyDown", "key": "Backspace", "code": "Backspace", "windowsVirtualKeyCode": 8,
		}, DefaultCmdTimeout)
		_, _ = client.Send("Input.dispatchKeyEvent", map[string]interface{}{
			"type": "keyUp", "key": "Backspace", "code": "Backspace", "windowsVirtualKeyCode": 8,
		}, DefaultCmdTimeout)
	}
	if text != "" {
		if _, err := client.Send("Input.insertText", map[string]interface{}{"text": text}, DefaultCmdTimeout); err != nil {
			return "", fmt.Errorf("Input.insertText: %w", err)
		}
	}
	log.Printf("[browser] ref %s had no selector; typed by %s at %.0f,%.0f", resolved.Ref, how, p.X, p.Y)
	return fmt.Sprintf("%s (by %s at %.0f,%.0f)", resolved.Ref, how, p.X, p.Y), nil
}

// refFindableAgain reports a selector-less ref that the fallback can still
// locate (by name or by its probe box).
func refFindableAgain(r *BrowserElementRef) bool {
	if r == nil {
		return false
	}
	return strings.TrimSpace(r.Name) != "" || strings.TrimSpace(r.Text) != "" || (r.BoundingBox.Width >= 1 && r.BoundingBox.Height >= 1)
}
