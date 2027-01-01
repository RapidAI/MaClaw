package guiapp

import (
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/guiautomation"
)

// rdpdFallbackInputSimulator routes MBot physical-PC desktop input through the
// local MaClawRDPD SYSTEM service when available (so clicks/typing work across
// elevated administrator windows, UAC prompts, and desktop switches without
// Windows UIPI blocking), falling back seamlessly to the in-process simulator.
type rdpdFallbackInputSimulator struct {
	base   guiautomation.InputSimulator
	bridge *localRDPDBridge
}

func newRDPDFallbackInputSimulator(base guiautomation.InputSimulator) guiautomation.InputSimulator {
	return &rdpdFallbackInputSimulator{
		base:   base,
		bridge: defaultRDPDBridge,
	}
}

func (s *rdpdFallbackInputSimulator) Click(x, y int) error {
	if s.bridge != nil && s.bridge.tryPixelInput("click", float64(x), float64(y), 0, 0, "", "") {
		return nil
	}
	if s.base == nil {
		return guiautomation.ErrUnsupportedPlatform
	}
	return s.base.Click(x, y)
}

func (s *rdpdFallbackInputSimulator) RightClick(x, y int) error {
	if s.bridge != nil && s.bridge.tryPixelInput("click", float64(x), float64(y), 0, 2, "", "") {
		return nil
	}
	if s.base == nil {
		return guiautomation.ErrUnsupportedPlatform
	}
	return s.base.RightClick(x, y)
}

func (s *rdpdFallbackInputSimulator) DoubleClick(x, y int) error {
	if s.bridge != nil && s.bridge.tryPixelInput("double_click", float64(x), float64(y), 0, 0, "", "") {
		return nil
	}
	if s.base == nil {
		return guiautomation.ErrUnsupportedPlatform
	}
	return s.base.DoubleClick(x, y)
}

func (s *rdpdFallbackInputSimulator) Move(x, y int) error {
	if s.bridge != nil && s.bridge.tryPixelInput("move", float64(x), float64(y), 0, 0, "", "") {
		return nil
	}
	if s.base == nil {
		return guiautomation.ErrUnsupportedPlatform
	}
	return s.base.Move(x, y)
}

func (s *rdpdFallbackInputSimulator) Type(text string) error {
	if text == "" {
		return nil
	}
	if s.bridge != nil && s.bridge.tryPixelInput("text_commit", 0, 0, 0, 0, "", text) {
		return nil
	}
	if s.base == nil {
		return guiautomation.ErrUnsupportedPlatform
	}
	return s.base.Type(text)
}

func (s *rdpdFallbackInputSimulator) KeyCombo(keys ...string) error {
	if len(keys) == 0 {
		return nil
	}
	combo := strings.Join(keys, "+")
	if s.bridge != nil && s.bridge.tryPixelInput("key", 0, 0, 0, 0, combo, "") {
		return nil
	}
	if s.base == nil {
		return guiautomation.ErrUnsupportedPlatform
	}
	return s.base.KeyCombo(keys...)
}

func (s *rdpdFallbackInputSimulator) Scroll(x, y, deltaX, deltaY int) error {
	if deltaX == 0 && deltaY == 0 {
		return nil
	}
	// guiautomation.Scroll uses positive deltaY = scroll up (notches);
	// rdpd wheel uses positive deltaY = scroll down (browser pixels, * -1.2).
	if deltaX == 0 && s.bridge != nil && s.bridge.tryPixelInput("wheel", float64(x), float64(y), float64(-deltaY*100), 0, "", "") {
		return nil
	}
	if s.base == nil {
		return guiautomation.ErrUnsupportedPlatform
	}
	return s.base.Scroll(x, y, deltaX, deltaY)
}

func (s *rdpdFallbackInputSimulator) DragDrop(fromX, fromY, toX, toY int) error {
	if s.bridge != nil && s.bridge.tryPixelInput("down", float64(fromX), float64(fromY), 0, 0, "", "") {
		midX := (fromX + toX) / 2
		midY := (fromY + toY) / 2
		moved := s.bridge.tryPixelInput("move", float64(midX), float64(midY), 0, 0, "", "") &&
			s.bridge.tryPixelInput("move", float64(toX), float64(toY), 0, 0, "", "")
		time.Sleep(15 * time.Millisecond)
		// Always release the button if down succeeded so the mouse never sticks down.
		released := s.bridge.tryPixelInput("up", float64(toX), float64(toY), 0, 0, "", "")
		if moved && released {
			return nil
		}
	}
	if s.base == nil {
		return guiautomation.ErrUnsupportedPlatform
	}
	return s.base.DragDrop(fromX, fromY, toX, toY)
}

func (s *rdpdFallbackInputSimulator) DragPath(points [][2]int) error {
	if len(points) < 2 {
		return nil
	}
	if s.bridge != nil && s.bridge.tryPixelInput("down", float64(points[0][0]), float64(points[0][1]), 0, 0, "", "") {
		ok := true
		lastX, lastY := points[0][0], points[0][1]
		for i := 1; i < len(points); i++ {
			if !s.bridge.tryPixelInput("move", float64(points[i][0]), float64(points[i][1]), 0, 0, "", "") {
				ok = false
				break
			}
			lastX, lastY = points[i][0], points[i][1]
		}
		time.Sleep(15 * time.Millisecond)
		// Always release the button if down succeeded so the mouse never sticks down.
		released := s.bridge.tryPixelInput("up", float64(lastX), float64(lastY), 0, 0, "", "")
		if ok && released {
			return nil
		}
	}
	if s.base == nil {
		return guiautomation.ErrUnsupportedPlatform
	}
	return s.base.DragPath(points)
}
