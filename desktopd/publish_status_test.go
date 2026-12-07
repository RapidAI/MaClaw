package desktopd

import "testing"

func TestPublishStatusNamesTheAddressTheDesktopHandsOut(t *testing.T) {
	t.Setenv("DESKTOPD_ADDR", "127.0.0.1:18081")
	intranet := (&Service{Intranet: true}).PublishStatus()
	if !intranet.Intranet || !intranet.Publishable {
		t.Fatalf("intranet status = %+v", intranet)
	}
	if intranet.PublicBase != "http://127.0.0.1:18081" {
		t.Fatalf("intranet base = %q", intranet.PublicBase)
	}
	if intranet.PublishBind != "127.0.0.1" {
		t.Fatalf("intranet bind = %q", intranet.PublishBind)
	}
	public := (&Service{AdvertiseHost: "desk.example"}).PublishStatus()
	if !public.Publishable || public.PublicBase != "https://desk.example" {
		t.Fatalf("public status = %+v", public)
	}
	if public.AdvertiseHost != "desk.example" {
		t.Fatalf("public host = %q", public.AdvertiseHost)
	}
	silent := (&Service{}).PublishStatus()
	if silent.Publishable || silent.Detail == "" {
		t.Fatalf("a desktop with no address must say why = %+v", silent)
	}
}
