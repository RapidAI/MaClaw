package main

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/desktop/computeruse"
)

var errHostDesktopNoXdotool = errors.New("host desktop steps do not use xdotool argv")

func desktopComputerStepAct(ctx context.Context, scope agentruntime.Scope, display string, frame *desktopFrame, step computeruse.Step) (string, error) {
	shot, _ := frame.get()
	req, err := computeruse.ComputerStepCtlRequest(step, shot)
	if err != nil {
		return "", err
	}
	out, err := computeruse.CtlOK(desktopCtlCall(ctx, scope, display, req))
	if err != nil {
		return "", err
	}
	if step.Kind == "cursor_position" {
		x, xok := computeruse.Number(out["x"])
		y, yok := computeruse.Number(out["y"])
		if !xok || !yok {
			return "", fmt.Errorf("cursor_position returned no coordinates")
		}
		return fmt.Sprintf("X=%d\nY=%d", int(math.Round(x)), int(math.Round(y))), nil
	}
	return "", nil
}
