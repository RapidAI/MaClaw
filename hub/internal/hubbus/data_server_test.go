package hubbus

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	cb "github.com/RapidAI/CodeClaw/corelib/hubbus"
)

type bytesReadSeekCloser struct {
	*bytes.Reader
}

func (bytesReadSeekCloser) Close() error { return nil }

func TestDataServerDirectRangeRevokeAndNATUpload(t *testing.T) {
	ctx := context.Background()
	content := []byte("0123456789abcdef-knowledge-pack")
	opener := func(_ context.Context, kind, id string) (io.ReadSeekCloser, AssetMeta, error) {
		return bytesReadSeekCloser{bytes.NewReader(content)}, AssetMeta{
			Name: "pack.bin", MIME: "application/octet-stream",
		}, nil
	}

	mux := http.NewServeMux()
	ds := NewDataServer("hub_a", "", nil, opener)
	ds.RegisterDirectRoutes(mux)
	directSrv := httptest.NewServer(mux)
	defer directSrv.Close()
	ds.directBase = directSrv.URL

	ticket, err := ds.IssueGrant(ctx, "hub_b", "bob", "scope_1", "knowledge", "k_1", time.Minute)
	if err != nil {
		t.Fatal(err)
	}

	dc := NewDataClient(staticCreds{hubID: "hub_b", secret: "sec_b"})
	var buf bytes.Buffer
	path, err := dc.Fetch(ctx, ticket, &buf)
	if err != nil || path != "direct" || !bytes.Equal(buf.Bytes(), content) {
		t.Fatalf("direct fetch failed: path=%q err=%v", path, err)
	}

	// Range download returns exact slice.
	buf.Reset()
	path, err = dc.FetchRange(ctx, ticket, "bytes=10-15", &buf)
	if err != nil || path != "direct" || buf.String() != "abcdef" {
		t.Fatalf("range direct fetch failed: path=%q got=%q err=%v", path, buf.String(), err)
	}

	// NAT HandleStreamOpen actively pushes bytes to HubCenter /upload.
	var uploaded []byte
	var gotSess, gotTok string
	hcSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotSess = r.Header.Get("X-Stream-Session-ID")
		gotTok = r.Header.Get("X-Upload-Token")
		uploaded, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer hcSrv.Close()

	tr := NewHTTPTransport(staticCreds{centerURL: hcSrv.URL, hubID: "hub_a", secret: "sec_a"})
	if err := ds.HandleStreamOpen(ctx, tr, cb.DataStreamOpenPayload{
		GrantID:         ticket.GrantID,
		StreamSessionID: "str_1",
		UploadToken:     "up_1",
		Range:           "bytes=17-",
	}); err != nil {
		t.Fatalf("HandleStreamOpen failed: %v", err)
	}
	if gotSess != "str_1" || gotTok != "up_1" || string(uploaded) != "knowledge-pack" {
		t.Fatalf("unexpected upload: sess=%q tok=%q body=%q", gotSess, gotTok, string(uploaded))
	}

	// Revoked grant rejects both direct and upload immediately.
	ds.RevokeGrant(ticket.GrantID)
	buf.Reset()
	if _, err := dc.Fetch(ctx, ticket, &buf); cb.ErrorCodeOf(err) != cb.ErrCodeScopeRevoked {
		t.Fatalf("expected BUS_SCOPE_REVOKED after revoke, got %v", err)
	}
	if err := ds.HandleStreamOpen(ctx, tr, cb.DataStreamOpenPayload{GrantID: ticket.GrantID}); cb.ErrorCodeOf(err) != cb.ErrCodeScopeRevoked {
		t.Fatalf("expected stream_open revoked, got %v", err)
	}
}
