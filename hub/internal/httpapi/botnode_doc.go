package httpapi

import (
	_ "embed"
	"net/http"
)

//go:embed botnode.md
var botnodeDoc []byte

//go:embed maclawsrv_only.md
var maclawsrvOnlyDoc []byte

// serveBotnodeDoc serves the merged node/desktop runbook: the 自装内网桌面
// part (formerly /docs/self-desktopd) followed by the Bot 节点 part for a
// private tunnel or a public address. It is public so an agent on that
// machine can read it. It contains no secrets.
func serveBotnodeDoc(w http.ResponseWriter, r *http.Request) {
	writePlainDoc(w, botnodeDoc)
}

// serveMaclawsrvOnlyDoc is the 私有云端服务 runbook: MaClawSrv + botnode
// tunnel only, no desktopd. Same public runbook rules as botnode.
func serveMaclawsrvOnlyDoc(w http.ResponseWriter, r *http.Request) {
	writePlainDoc(w, maclawsrvOnlyDoc)
}

// legacySelfDesktopdDocPath is the old desktop-client one-click install
// runbook URL. That runbook is now the 自装内网桌面 part of botnode.md;
// existing desktop clients and bookmarks still request the old path, so it
// redirects to the merged runbook.
const legacySelfDesktopdDocPath = "/docs/self-desktopd"

// registerLegacySelfDesktopdDoc keeps the old runbook URLs working as
// redirects to the merged botnode runbook (both bare and .md forms).
func registerLegacySelfDesktopdDoc(mux *http.ServeMux) {
	redirect := func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/docs/botnode", http.StatusMovedPermanently)
	}
	mux.HandleFunc("GET "+legacySelfDesktopdDocPath, redirect)
	mux.HandleFunc("GET "+legacySelfDesktopdDocPath+".md", redirect)
}
