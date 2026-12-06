package guiapp

import "testing"

func TestResolveFrontendConfirmDeliversAnswer(t *testing.T) {
	ch := make(chan bool, 1)
	frontendConfirmMu.Lock()
	frontendConfirmWaiters["frontend_confirm_test"] = ch
	frontendConfirmMu.Unlock()
	t.Cleanup(func() {
		frontendConfirmMu.Lock()
		delete(frontendConfirmWaiters, "frontend_confirm_test")
		frontendConfirmMu.Unlock()
	})
	if err := resolveFrontendConfirm("frontend_confirm_test", true); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	select {
	case got := <-ch:
		if !got {
			t.Fatal("expected confirmed=true")
		}
	default:
		t.Fatal("waiter was not signalled")
	}
	if err := resolveFrontendConfirm("frontend_confirm_test", false); err == nil {
		t.Fatal("second resolve must fail")
	}
}

func TestResolveAndroidQRScanDeliversChoice(t *testing.T) {
	ch := make(chan AndroidQRScanResult, 1)
	frontendConfirmMu.Lock()
	androidQRWaiters["android_qr_test"] = ch
	frontendConfirmMu.Unlock()
	t.Cleanup(func() {
		frontendConfirmMu.Lock()
		delete(androidQRWaiters, "android_qr_test")
		frontendConfirmMu.Unlock()
	})
	if err := (&App{}).ResolveAndroidQRScan("android_qr_test", "camera", false); err != nil {
		t.Fatal(err)
	}
	got := <-ch
	if got.Cancelled || got.Source != "camera" {
		t.Fatalf("result %#v", got)
	}
	if _, err := (&App{}).askAndroidQRScan("bot", "扫码", "to_android"); err == nil {
		t.Fatal("popup must fail without a window")
	}
}

func TestAskFrontendConfirmKeepsLocalWithoutWailsContext(t *testing.T) {
	app := &App{}
	if !app.askFrontendConfirm("t", "m", "ok", "cancel", false, true) {
		t.Fatal("unavailable UI should keep local")
	}
	if app.askFrontendConfirm("t", "m", "ok", "cancel", true, false) {
		t.Fatal("unavailable UI should not steal")
	}
}
