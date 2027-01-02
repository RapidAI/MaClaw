//go:build !windows && !darwin && !linux

package guiapp

import (
	"errors"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
)

func enumLocalMonitors() []mrdp.Monitor { return nil }

func captureDesktopFrameROICrop(req desktopFrameRequest, showCursor bool) (desktopFrameResult, error) {
	return desktopFrameResult{}, errors.New("当前平台暂不支持远控画面采集")
}

func captureDesktopFrameJPEG(maxWidth, quality int, showCursor bool, displayID string) (desktopFrameResult, error) {
	return desktopFrameResult{}, errors.New("当前平台暂不支持远控画面采集")
}

func captureDesktopTileFrame(maxWidth, quality int, forceFull, showCursor bool) (any, error) {
	return nil, errors.New("当前平台暂不支持远控画面采集")
}

func applyRemoteDesktopInput(ev desktopInputEvent) error {
	return errors.New("当前平台暂不支持远控键鼠输入")
}

func captureDesktopAudioChunk() desktopAudioResult {
	return desktopAudioResult{MIME: "audio/wav"}
}
