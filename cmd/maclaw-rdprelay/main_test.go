package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/rdprelay"
)

func TestConfigStoreInitIdempotentAndRotate(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "rdprelay.db")
	cs, err := openConfigStore(dbPath)
	if err != nil {
		t.Fatalf("openConfigStore: %v", err)
	}
	defer cs.Close()

	pwd1 := "InitialRelayPass123!"
	st, err := cs.Init(pwd1, false, []string{"1.2.3.4"})
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	if st.NodeID == "" || st.KDFSalt == "" || st.TLSCertSHA256 == "" || st.PasswordVersion != 1 {
		t.Fatalf("unexpected state: %+v", st)
	}
	// Idempotent protection: second init without forceReset must fail.
	if _, err := cs.Init("AnotherPass456!", false, nil); !errors.Is(err, ErrAlreadyInitialized) {
		t.Fatalf("expected ErrAlreadyInitialized, got %v", err)
	}
	// Wrong optimistic lock version must conflict.
	if _, _, err := cs.RotatePassword("NewRelayPass456!", 99); err == nil {
		t.Fatal("expected version conflict")
	}
	newVer, _, err := cs.RotatePassword("NewRelayPass456!", 1)
	if err != nil || newVer != 2 {
		t.Fatalf("RotatePassword: ver=%d err=%v", newVer, err)
	}
}

func TestAdminAPIVerifyRotateKickStats(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "rdprelay.db")
	mkPath := filepath.Join(dir, "master.key")
	cs, err := openConfigStore(dbPath)
	if err != nil {
		t.Fatalf("openConfigStore: %v", err)
	}
	defer cs.Close()

	pwd1 := "RelayAdminPwd123!"
	st, err := cs.Init(pwd1, false, nil)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	oldKeys, _, err := cs.Keys(pwd1)
	if err != nil {
		t.Fatalf("Keys: %v", err)
	}
	_ = writeMasterKeyFile(mkPath, oldKeys.Master)

	eng := rdprelay.NewEngine(rdprelay.Config{
		NodeID:   st.NodeID,
		Version:  "1.0.0",
		MaxRooms: 8,
		KeysProvider: func() ([]byte, int, error) {
			k, v, err := cs.Keys("")
			return k.Ticket, v, err
		},
	})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", eng.HealthHandler(func() (string, string) { return st.KDFSalt, st.TLSCertSHA256 }))
	api := newAdminAPI(cs, eng, mkPath)
	api.register(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	nonceSeq := 0
	signedReq := func(method, path string, adminKey []byte, body []byte) *http.Response {
		nonceSeq++
		ts := strconv.FormatInt(time.Now().Unix(), 10)
		nonce := "nonce-test-" + strconv.Itoa(nonceSeq) + "-" + strconv.FormatInt(time.Now().UnixNano(), 10)
		req, _ := http.NewRequest(method, srv.URL+path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(rdprelay.HeaderRelayTimestamp, ts)
		req.Header.Set(rdprelay.HeaderRelayNonce, nonce)
		req.Header.Set(rdprelay.HeaderRelayAuth, rdprelay.AdminMAC(adminKey, method, path, ts, nonce, body))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		return resp
	}

	// Verify succeeds with derived admin key.
	r := signedReq("POST", "/api/v1/relay/verify", oldKeys.Admin, []byte("{}"))
	if r.StatusCode != http.StatusOK {
		t.Fatalf("verify status = %d", r.StatusCode)
	}
	_ = r.Body.Close()

	// Rotate password.
	pwd2 := "RotatedRelayPwd456!"
	ct, nonce, err := rdprelay.EncryptWithKey(oldKeys.Rotate, []byte(pwd2))
	if err != nil {
		t.Fatalf("EncryptWithKey: %v", err)
	}
	rotBody, _ := json.Marshal(map[string]any{
		"expected_pwd_ver": 1,
		"ciphertext_b64":   base64.StdEncoding.EncodeToString(ct),
		"nonce_b64":        base64.StdEncoding.EncodeToString(nonce),
	})
	rr := signedReq("POST", "/api/v1/relay/rotate-password", oldKeys.Admin, rotBody)
	if rr.StatusCode != http.StatusOK {
		t.Fatalf("rotate status = %d", rr.StatusCode)
	}
	_ = rr.Body.Close()

	// Old key must now fail verify.
	rOld := signedReq("POST", "/api/v1/relay/verify", oldKeys.Admin, []byte("{}"))
	if rOld.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected old key rejected, got %d", rOld.StatusCode)
	}
	_ = rOld.Body.Close()

	// New key must succeed.
	newKeys, err := rdprelay.DeriveAllKeys(pwd2, st.KDFSalt)
	if err != nil {
		t.Fatalf("DeriveAllKeys: %v", err)
	}
	rNew := signedReq("POST", "/api/v1/relay/verify", newKeys.Admin, []byte("{}"))
	if rNew.StatusCode != http.StatusOK {
		t.Fatalf("expected new key ok, got %d", rNew.StatusCode)
	}
	_ = rNew.Body.Close()

	// Stats succeeds.
	rStats := signedReq("GET", "/api/v1/relay/stats", newKeys.Admin, nil)
	if rStats.StatusCode != http.StatusOK {
		t.Fatalf("expected stats ok, got %d", rStats.StatusCode)
	}
	_ = rStats.Body.Close()
}
