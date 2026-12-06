package httpapi

import (
	_ "embed"
	"net/http"
)

//go:embed self_desktopd.md
var selfDesktopdDoc []byte

// serveSelfDesktopdDoc is the desktop client's one-click install runbook.
// It is public so the installing agent can read it. It contains no secrets.
func serveSelfDesktopdDoc(w http.ResponseWriter, r *http.Request) {
	writePlainDoc(w, selfDesktopdDoc)
}
