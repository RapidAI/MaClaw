//go:build !windows

package guiapp

import "errors"

func captureDesktopFrameJPEG(maxWidth, quality int) (desktopFrameResult, error) {
	return desktopFrameResult{}, errors.New("当前平台暂不支持远控画面采集")
}

func applyRemoteDesktopInput(ev desktopInputEvent) error {
	return errors.New("当前平台暂不支持远控键鼠输入")
}
