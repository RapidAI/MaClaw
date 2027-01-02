package httpapi

import (
	_ "embed"
	"net/http"
)

//go:embed rdprelay.md
var rdprelayDoc []byte

// serveRDPRelayDoc serves the standalone MRDP/3 relay installation runbook.
// It is public so the SSH install agent can read it directly and contains no secrets.
func serveRDPRelayDoc(w http.ResponseWriter, r *http.Request) {
	writePlainDoc(w, rdprelayDoc)
}

func registerRDPRelayDoc(mux *http.ServeMux) {
	mux.HandleFunc("GET /docs/rdprelay", serveRDPRelayDoc)
	mux.HandleFunc("GET /docs/rdprelay.md", serveRDPRelayDoc)
}
