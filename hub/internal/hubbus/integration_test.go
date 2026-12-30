package hubbus

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cb "github.com/RapidAI/CodeClaw/corelib/hubbus"
	_ "modernc.org/sqlite"
)

type staticCreds struct {
	centerURL string
	hubID     string
	secret    string
	nodeID    string
}

func (c staticCreds) ActiveCenterURL() string { return c.centerURL }
func (c staticCreds) HubID() string           { return c.hubID }
func (c staticCreds) HubSecret() string       { return c.secret }
func (c staticCreds) NodeID() string          { return c.nodeID }

type collabCapture struct {
	count int64
	last  cb.CollabMsgPayload
}

func (c *collabCapture) HandleCollabEvent(_ context.Context, _ cb.AuthzContext, _ cb.BusEnvelope, p cb.CollabMsgPayload) (cb.BusResponse, error) {
	atomic.AddInt64(&c.count, 1)
	c.last = p
	return cb.BusResponse{OK: true}, nil
}

func openHubDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// mockHubCenter speaks the exact /api/v1/hub-bus/* protocol to test Dual-Hub
// flows inside hub/internal/hubbus without violating Go internal/ boundaries.
func startMockHubCenter(t *testing.T) *httptest.Server {
	t.Helper()
	var (
		mu      sync.Mutex
		queues  = map[string][]cb.WireEnvelope{}
		pVer    = int64(1)
		sVer    = int64(1)
		rules   = []cb.PolicyRule{
			{ID: "p1", SrcHubID: "hub_a", DstHubID: "hub_b", Topic: "collab", Enabled: true, RequireMutualTrust: true},
			{ID: "p2", SrcHubID: "hub_b", DstHubID: "hub_a", Topic: "collab", Enabled: true, RequireMutualTrust: true},
		}
		scopes  []cb.ScopeRecord
		members []cb.ScopeMember
	)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/hub-bus/send", func(w http.ResponseWriter, r *http.Request) {
		hubID := r.Header.Get("X-Hub-ID")
		var req struct {
			Envelopes []cb.WireEnvelope `json:"envelopes"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		defer mu.Unlock()
		results := make([]cb.EnvelopeResult, 0, len(req.Envelopes))
		for _, we := range req.Envelopes {
			we.From.HubID = hubID
			queues[we.To.HubID] = append(queues[we.To.HubID], we)
			if we.Kind == cb.KindCollabInvite {
				scopes = append(scopes, cb.ScopeRecord{ScopeID: we.ScopeID, Topic: cb.TopicCollab, OwnerHubID: we.From.HubID, OwnerUserID: we.From.UserID, Status: cb.ScopeStatusPending})
				members = append(members,
					cb.ScopeMember{ScopeID: we.ScopeID, HubID: we.From.HubID, UserID: we.From.UserID, BotID: we.From.BotID, Role: "inviter", Permissions: "send,read,delegate", Status: cb.MemberActive},
					cb.ScopeMember{ScopeID: we.ScopeID, HubID: we.To.HubID, UserID: we.To.UserID, BotID: we.To.BotID, Role: "invitee", Permissions: "send,read,delegate", Status: cb.MemberActive},
				)
				sVer++
			}
			if we.Kind == cb.KindCollabInviteRespond {
				for i := range scopes {
					if scopes[i].ScopeID == we.ScopeID {
						scopes[i].Status = cb.ScopeStatusAccepted
					}
				}
				sVer++
			}
			results = append(results, cb.EnvelopeResult{EnvelopeID: we.EnvelopeID, Status: "accepted"})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"results": results})
	})
	mux.HandleFunc("POST /api/v1/hub-bus/pull", func(w http.ResponseWriter, r *http.Request) {
		hubID := r.Header.Get("X-Hub-ID")
		mu.Lock()
		out := queues[hubID]
		delete(queues, hubID)
		w.Header().Set("X-Bus-Policy-Version", strconv.FormatInt(pVer, 10))
		w.Header().Set("X-Bus-Scope-Version", strconv.FormatInt(sVer, 10))
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"envelopes": out})
	})
	mux.HandleFunc("POST /api/v1/hub-bus/ack", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	})
	mux.HandleFunc("GET /api/v1/hub-bus/sync-state", func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"policy_version": pVer, "scope_version": sVer,
			"policies": rules, "scopes": scopes, "members": members,
		})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestDualHubEndToEndCollabAndFastPath(t *testing.T) {
	ctx := context.Background()
	hcSrv := startMockHubCenter(t)

	dbA, dbB := openHubDB(t), openHubDB(t)
	stA, stB := NewStore(dbA, dbA), NewStore(dbB, dbB)
	if err := stA.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := stB.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	trA := NewHTTPTransport(staticCreds{centerURL: hcSrv.URL, hubID: "hub_a", secret: "sec_a", nodeID: "node_a1"})
	trB := NewHTTPTransport(staticCreds{centerURL: hcSrv.URL, hubID: "hub_b", secret: "sec_b", nodeID: "node_b1"})
	busA := NewLocalBus("hub_a", stA, trA)
	busB := NewLocalBus("hub_b", stB, trB)

	capA, capB := &collabCapture{}, &collabCapture{}
	_ = MountStandardExecutors(busA, StandardHandlers{Collab: capA})
	_ = MountStandardExecutors(busB, StandardHandlers{Collab: capB})

	// Seed Hub A policies via sync-state.
	if pv, sv, rules, scopes, members, err := trA.SyncState(ctx); err == nil {
		_ = stA.ReplaceSnapshot(ctx, pv, sv, rules, scopes, members, time.Now().UTC())
		_ = busA.ReloadSnapshot(ctx)
	}

	// Test WithTx: rollback must NOT deliver intra-Hub event.
	_ = busA.WithTx(ctx, dbA, func(_ *sql.Tx, emit cb.TxEmitter) error {
		_, _ = emit.Emit(ctx, cb.BusEnvelope{
			Topic: cb.TopicCollab, Kind: cb.KindCollabInvite, ScopeID: "local_c1",
			From: cb.BusAddress{HubID: "hub_a", UserID: "alice"},
			To:   cb.BusAddress{HubID: "hub_a", UserID: "a2"},
		})
		return cb.NewBusError(cb.ErrCodeInvalidInput, "force rollback")
	})
	if atomic.LoadInt64(&capA.count) != 0 {
		t.Fatalf("rolled-back WithTx must not dispatch intra-Hub event")
	}

	// Cross-Hub collab invite -> accept -> message.
	if _, err := busA.Emit(ctx, cb.BusEnvelope{
		EnvelopeID: "inv_1", Topic: cb.TopicCollab, Kind: cb.KindCollabInvite, ScopeID: "c_x1",
		From:    cb.BusAddress{HubID: "hub_a", UserID: "alice", BotID: "bot_a1"},
		To:      cb.BusAddress{HubID: "hub_b", UserID: "bob", BotID: "bot_b1"},
		Payload: cb.CollabMsgPayload{CollabAction: "invite", FromLabel: "alice@a"},
	}); err != nil {
		t.Fatalf("emit invite failed: %v", err)
	}
	if err := FlushOutboxOnce(ctx, busA, trA); err != nil {
		t.Fatalf("flush invite failed: %v", err)
	}
	if err := PullAndProcessOnce(ctx, busB, trB, 1); err != nil {
		t.Fatalf("hub_b pull invite failed: %v", err)
	}
	if atomic.LoadInt64(&capB.count) != 1 {
		t.Fatalf("expected hub_b to receive invite, count=%d", capB.count)
	}

	// Hub B accepts the invite.
	if _, err := busB.Emit(ctx, cb.BusEnvelope{
		EnvelopeID: "acc_1", Topic: cb.TopicCollab, Kind: cb.KindCollabInviteRespond, ScopeID: "c_x1",
		From:    cb.BusAddress{HubID: "hub_b", UserID: "bob", BotID: "bot_b1"},
		To:      cb.BusAddress{HubID: "hub_a", UserID: "alice", BotID: "bot_a1"},
		Payload: cb.CollabMsgPayload{Decision: "accept", SharedBotID: "bot_b1", BotName: "BobBot", BotColor: "#7c3aed", BotShape: "cloud", FromLabel: "BobBot#bob@b"},
	}); err != nil {
		t.Fatalf("emit accept failed: %v", err)
	}
	if err := FlushOutboxOnce(ctx, busB, trB); err != nil {
		t.Fatalf("flush accept failed: %v", err)
	}
	if err := PullAndProcessOnce(ctx, busA, trA, 1); err != nil {
		t.Fatalf("hub_a pull accept failed: %v", err)
	}

	// Hub A now has remote shadow bot persisted in collab_remote_bots.
	rb, ok, err := stA.GetRemoteBot(ctx, "c_x1", "hub_b", "bot_b1")
	if err != nil || !ok || rb.Name != "BobBot" || rb.Color != "#7c3aed" {
		t.Fatalf("expected remote bot shadow in collab_remote_bots, got ok=%v bot=%+v err=%v", ok, rb, err)
	}

	// Hub A sends message across Hub -> Hub B receives & executes.
	if _, err := busA.Emit(ctx, cb.BusEnvelope{
		EnvelopeID: "msg_1", Topic: cb.TopicCollab, Kind: cb.KindCollabMessage, ScopeID: "c_x1",
		From:    cb.BusAddress{HubID: "hub_a", UserID: "alice", BotID: "bot_a1"},
		To:      cb.BusAddress{HubID: "hub_b", UserID: "bob", BotID: "bot_b1"},
		Payload: cb.CollabMsgPayload{Text: "你好，跨 Hub 协作！"},
	}); err != nil {
		t.Fatalf("emit message failed: %v", err)
	}
	if err := FlushOutboxOnce(ctx, busA, trA); err != nil {
		t.Fatalf("flush message failed: %v", err)
	}
	if err := PullAndProcessOnce(ctx, busB, trB, 1); err != nil {
		t.Fatalf("hub_b pull message failed: %v", err)
	}
	if atomic.LoadInt64(&capB.count) != 2 || capB.last.Text != "你好，跨 Hub 协作！" {
		t.Fatalf("expected hub_b to execute collab message, count=%d last=%+v", capB.count, capB.last)
	}

	// Unauthorized outsider message must be blocked at Hub A bus before entering outbox.
	if _, err := busA.Emit(ctx, cb.BusEnvelope{
		EnvelopeID: "bad_1", Topic: cb.TopicCollab, Kind: cb.KindCollabMessage, ScopeID: "c_x1",
		From:    cb.BusAddress{HubID: "hub_a", UserID: "alice", BotID: "bot_a1"},
		To:      cb.BusAddress{HubID: "hub_b", UserID: "mallory", BotID: "bot_m"},
		Payload: cb.CollabMsgPayload{Text: "leak"},
	}); cb.ErrorCodeOf(err) != cb.ErrCodeScopeDenied {
		t.Fatalf("expected unauthorized recipient blocked with BUS_SCOPE_DENIED, got %v", err)
	}
}

func TestDataClientDirectFirstAndRelayFallback(t *testing.T) {
	body := []byte("knowledge-base-archive-content")
	sum := sha256.Sum256(body)
	shaHex := hex.EncodeToString(sum[:])

	directSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Data-Ticket") != "tk_ok" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_, _ = w.Write(body)
	}))
	defer directSrv.Close()

	relaySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(body)
	}))
	defer relaySrv.Close()

	dc := NewDataClient(staticCreds{centerURL: relaySrv.URL, hubID: "hub_b", secret: "sec_b"})

	var buf bytes.Buffer
	path, err := dc.Fetch(context.Background(), cb.DataGrantTicket{
		GrantID: "g1", TicketToken: "tk_ok", SrcHubID: "hub_a",
		SHA256: shaHex, SizeBytes: int64(len(body)),
		DirectURLs: []string{directSrv.URL + "/file"},
		RelayURL:   relaySrv.URL + "/relay",
	}, &buf)
	if err != nil || path != "direct" || !bytes.Equal(buf.Bytes(), body) {
		t.Fatalf("expected direct success, path=%q err=%v", path, err)
	}

	buf.Reset()
	_, err = dc.Fetch(context.Background(), cb.DataGrantTicket{
		GrantID: "g1", TicketToken: "tk_revoked", SrcHubID: "hub_a",
		DirectURLs: []string{directSrv.URL + "/file"},
		RelayURL:   relaySrv.URL + "/relay",
	}, &buf)
	if cb.ErrorCodeOf(err) != cb.ErrCodeScopeRevoked {
		t.Fatalf("expected BUS_SCOPE_REVOKED, got %v", err)
	}

	buf.Reset()
	path, err = dc.Fetch(context.Background(), cb.DataGrantTicket{
		GrantID: "g2", TicketToken: "tk_ok", SrcHubID: "hub_nat",
		SHA256: shaHex, SizeBytes: int64(len(body)),
		DirectURLs: []string{"http://127.0.0.1:1/unreachable"},
		RelayURL:   relaySrv.URL + "/relay",
	}, &buf)
	if err != nil || path != "relay" || !bytes.Equal(buf.Bytes(), body) {
		t.Fatalf("expected relay fallback success, path=%q err=%v", path, err)
	}

	// Range header propagation works cleanly without triggering full-file hash mismatch.
	buf.Reset()
	rangeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "bytes=10-" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(body[10:])
	}))
	defer rangeSrv.Close()
	path, err = dc.FetchRange(context.Background(), cb.DataGrantTicket{
		GrantID: "g3", TicketToken: "tk_ok", SrcHubID: "hub_range",
		SHA256: shaHex, SizeBytes: int64(len(body)),
		DirectURLs: []string{rangeSrv.URL + "/file"},
	}, "bytes=10-", &buf)
	if err != nil || path != "direct" || !bytes.Equal(buf.Bytes(), body[10:]) {
		t.Fatalf("expected range direct success, path=%q got=%q err=%v", path, buf.String(), err)
	}
}
