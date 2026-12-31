//go:build !windows && !darwin

package main

import (
	"context"
	"errors"
)

type unsupportedDriver struct{}

func newUIDriver(_ Config) (UIDriver, error) {
	return unsupportedDriver{}, nil
}

var errUnsupported = errors.New("Gemini 桌面端 UI 自动化仅支持 Windows 与 macOS")

func (unsupportedDriver) Status(context.Context) (UIStatus, error) { return UIStatus{}, nil }
func (unsupportedDriver) RestoreNoActivate(context.Context) (bool, error) {
	return false, errUnsupported
}
func (unsupportedDriver) Minimize(context.Context) error            { return errUnsupported }
func (unsupportedDriver) NewChat(context.Context) error             { return errUnsupported }
func (unsupportedDriver) SelectMode(context.Context, string) error  { return errUnsupported }
func (unsupportedDriver) SelectModel(context.Context, string) error { return errUnsupported }
func (unsupportedDriver) OpenFolderMenu(context.Context) (FolderMenu, error) {
	return FolderMenu{}, errUnsupported
}
func (unsupportedDriver) ChooseFolder(context.Context, string) (bool, error) {
	return false, errUnsupported
}
func (unsupportedDriver) AddFolder(context.Context, string) (bool, error) {
	return false, errUnsupported
}
func (unsupportedDriver) SetComposer(context.Context, string) (ComposerResult, error) {
	return ComposerResult{}, errUnsupported
}
func (unsupportedDriver) Send(context.Context) error              { return errUnsupported }
func (unsupportedDriver) Stop(context.Context) (bool, error)      { return false, errUnsupported }
func (unsupportedDriver) CopyLatest(context.Context) (int, error) { return 0, errUnsupported }
func (unsupportedDriver) FallbackReplyText(context.Context) (string, error) {
	return "", errUnsupported
}
func (unsupportedDriver) ClipboardGet(context.Context) (string, bool, error) {
	return "", false, errUnsupported
}
func (unsupportedDriver) ClipboardSet(context.Context, string) error { return errUnsupported }
func (unsupportedDriver) Close() error                               { return nil }
