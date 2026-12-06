package httpapi

import (
	_ "embed"
	"net/http"
)

//go:embed hub-install.md
var hubInstallDoc []byte

// serveHubInstallDoc is the Hub install and Hub Center registration runbook.
// It is public so an agent on the target machine can read it. It contains no secrets.
func serveHubInstallDoc(w http.ResponseWriter, r *http.Request) {
	writePlainDoc(w, hubInstallDoc)
}
