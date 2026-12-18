//go:build !windows

package guiapp

func init() {
	skydiveHideCircle = func() {}
	skydiveShowCircle = func() {}
	skydivePlaceCircle = func(int, int) {}
}
