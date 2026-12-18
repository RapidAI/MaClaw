package computeruse

import (
	"fmt"
	"math"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// ComputerStepCtlRequest builds the ctl body for one native step on the host
// screen. Coordinates in the request are screen pixels.
func ComputerStepCtlRequest(step Step, frame desktop.Shot) (map[string]any, error) {
	req := map[string]any{"op": desktop.CtlComputerStep, "kind": step.Kind}
	if step.HasXY {
		sx, sy := int(math.Round(step.X)), int(math.Round(step.Y))
		if !step.ScreenPixels {
			sx, sy = frame.ToScreen(step.X, step.Y)
		}
		req["x"] = sx
		req["y"] = sy
	}
	if step.Name != "" {
		req["name"] = step.Name
	}
	if step.Text != "" {
		req["text"] = step.Text
	}
	if len(step.Keys) > 0 {
		req["keys"] = append([]string(nil), step.Keys...)
	}
	if step.Button != 0 {
		req["button"] = step.Button
	}
	if step.Clicks != 0 {
		req["clicks"] = step.Clicks
	}
	if len(step.Modifiers) > 0 {
		req["modifiers"] = append([]string(nil), step.Modifiers...)
	}
	if step.Direction != "" {
		req["direction"] = step.Direction
	}
	if step.Amount != 0 {
		req["amount"] = step.Amount
	}
	if step.Repeat != 0 {
		req["repeat"] = step.Repeat
	}
	if len(step.Path) > 0 {
		pts := make([][]int, 0, len(step.Path))
		for _, p := range step.Path {
			sx, sy := int(math.Round(p[0])), int(math.Round(p[1]))
			if !step.ScreenPixels {
				sx, sy = frame.ToScreen(p[0], p[1])
			}
			pts = append(pts, []int{sx, sy})
		}
		req["path"] = pts
	}
	switch step.Kind {
	case "mouse_down", "mouse_up", "hold_key":
		return req, fmt.Errorf("step %s is not available on this computer", step.Kind)
	}
	return req, nil
}
