package desktoppool

import "testing"

// An intranet desktop is a desktopd the person installed on their own
// machine. Its traffic leaves from that machine, but the route is theirs to
// choose like any other desktop's.
func TestIntranetDesktopKeepsTheChosenRoute(t *testing.T) {
	rec := record{
		Servers: []Server{
			{ID: "own", Intranet: true},
			{ID: "cloud"},
		},
		Assignments: []Assignment{{Scope: ScopeUser, TargetID: "u1", ServerID: "own"}},
	}
	if !intranetDesktop(rec, "u1") || !serverIntranet(rec.Servers[0]) {
		t.Fatal("a GUI-installed desktopd is an intranet desktop")
	}
	view := applyIntranetProxy(rec, "u1", ProxyModeView{Mode: ProxyModeSmart, Route: ProxyModeSmart})
	if view.Route != ProxyModeSmart || view.Locked || !view.Intranet {
		t.Fatalf("intranet egress = %+v", view)
	}
	view = applyIntranetProxy(rec, "u1", ProxyModeView{Mode: ProxyModeProxy, Route: ProxyModeProxy})
	if view.Route != ProxyModeProxy || view.Locked {
		t.Fatalf("intranet proxy egress = %+v", view)
	}

	owned := record{
		Servers:     []Server{{ID: "old", OwnerUserID: "u1"}},
		Assignments: []Assignment{{Scope: ScopeUser, TargetID: "u1", ServerID: "old"}},
	}
	view = applyIntranetProxy(owned, "u1", ProxyModeView{Mode: ProxyModeSmart, Route: ProxyModeSmart})
	if view.Route != ProxyModeSmart || view.Locked || !view.Intranet {
		t.Fatalf("owned desktop without the new flag = %+v", view)
	}

	rec.Assignments[0].ServerID = "cloud"
	if intranetDesktop(rec, "u1") {
		t.Fatal("a tenant cloud desktop is not an intranet desktop")
	}
	view = applyIntranetProxy(rec, "u1", ProxyModeView{Mode: ProxyModeSmart, Route: ProxyModeSmart})
	if view.Route != ProxyModeSmart || view.Locked || view.Intranet {
		t.Fatalf("cloud egress = %+v", view)
	}
}
