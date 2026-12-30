package wire

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	HeaderNodeID      = "X-Cluster-Node"
	HeaderClusterID   = "X-Cluster-ID"
	HeaderTimestamp   = "X-Cluster-Timestamp"
	HeaderNonce       = "X-Cluster-Nonce"
	HeaderBodyHash    = "X-Cluster-Body-Hash"
	HeaderSignatureV2 = "X-Cluster-Signature-V2"
	HeaderSecretMAC   = "X-Cluster-Secret-MAC"

	// DefaultReplayWindowSec rejects signed requests outside ±60s of receiver clock.
	DefaultReplayWindowSec int64 = 60
)

// NodeKeyMaterial holds a node's Ed25519 identity keypair.
type NodeKeyMaterial struct {
	PrivateKey   ed25519.PrivateKey
	PublicKey    ed25519.PublicKey
	PublicKeyDER []byte
	KeyPath      string
}

// GenerateEphemeralKeyPair creates an in-memory Ed25519 keypair (useful for tests).
func GenerateEphemeralKeyPair() (*NodeKeyMaterial, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return nil, err
	}
	return &NodeKeyMaterial{
		PrivateKey:   priv,
		PublicKey:    pub,
		PublicKeyDER: der,
	}, nil
}

// EnsureNodeKeyPair loads an Ed25519 PKCS#8 private key from path or generates one.
func EnsureNodeKeyPair(path string) (*NodeKeyMaterial, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, errors.New("private key path is required")
	}
	if data, err := os.ReadFile(path); err == nil {
		block, _ := pem.Decode(data)
		if block == nil {
			return nil, fmt.Errorf("invalid PEM in %s", path)
		}
		parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("parse pkcs8 key %s: %w", path, err)
		}
		priv, ok := parsed.(ed25519.PrivateKey)
		if !ok {
			return nil, fmt.Errorf("key %s is not Ed25519", path)
		}
		pub := priv.Public().(ed25519.PublicKey)
		der, err := x509.MarshalPKIXPublicKey(pub)
		if err != nil {
			return nil, err
		}
		return &NodeKeyMaterial{PrivateKey: priv, PublicKey: pub, PublicKeyDER: der, KeyPath: path}, nil
	} else if !os.IsNotExist(err) {
		return nil, err
	}

	km, err := GenerateEphemeralKeyPair()
	if err != nil {
		return nil, err
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(km.PrivateKey)
	if err != nil {
		return nil, err
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8})
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return nil, err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(pemBytes); err != nil {
		_ = tmp.Close()
		return nil, err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return nil, err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		return nil, err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return nil, err
	}
	cleanup = false
	km.KeyPath = path
	return km, nil
}

// ParsePublicKeyDER parses a PKIX DER-encoded Ed25519 public key.
func ParsePublicKeyDER(der []byte) (ed25519.PublicKey, error) {
	if len(der) == 0 {
		return nil, errors.New("empty public key DER")
	}
	raw, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil, err
	}
	pub, ok := raw.(ed25519.PublicKey)
	if !ok {
		return nil, errors.New("public key is not Ed25519")
	}
	return pub, nil
}

// NonceCache prevents replay of signed requests within the timestamp window.
type NonceCache struct {
	mu      sync.Mutex
	entries map[string]int64 // nonce -> expiry unix sec
	maxSize int
	clock   Clock
}

// NewNonceCache creates a bounded replay-protection cache.
func NewNonceCache(clk Clock, maxSize int) *NonceCache {
	if clk == nil {
		clk = NewRealClock()
	}
	if maxSize <= 0 {
		maxSize = 65536
	}
	return &NonceCache{
		entries: make(map[string]int64, 1024),
		maxSize: maxSize,
		clock:   clk,
	}
}

// CheckAndRecord returns false if nonce was already seen and not yet expired.
func (nc *NonceCache) CheckAndRecord(key string, ttlSec int64) bool {
	if ttlSec <= 0 {
		ttlSec = DefaultReplayWindowSec * 2
	}
	nowSec := nc.clock.NowMilli() / 1000
	nc.mu.Lock()
	defer nc.mu.Unlock()

	if exp, exists := nc.entries[key]; exists && exp > nowSec {
		return false
	}
	if len(nc.entries) >= nc.maxSize {
		for k, exp := range nc.entries {
			if exp <= nowSec {
				delete(nc.entries, k)
			}
		}
		// If still full under extreme burst, evict a small fraction of oldest-seen entries.
		if len(nc.entries) >= nc.maxSize {
			removed := 0
			target := nc.maxSize / 8
			if target < 1 {
				target = 1
			}
			for k := range nc.entries {
				delete(nc.entries, k)
				removed++
				if removed >= target {
					break
				}
			}
		}
	}
	nc.entries[key] = nowSec + ttlSec
	return true
}

// Signer signs and verifies V2 body-bound inter-node requests using Ed25519 +
// dual-secret HMAC (supporting zero-downtime secret rotation) + Nonce replay cache.
type Signer struct {
	ClusterID         string
	NodeID            string
	ClusterSecret     string
	PrevClusterSecret string // optional previous secret accepted during rolling rotation
	Keys              *NodeKeyMaterial
	Clock             Clock
	ReplayWindowSec   int64
	Nonces            *NonceCache

	mu       sync.RWMutex
	peerKeys map[string]ed25519.PublicKey
}

// NewSigner constructs a request Signer.
func NewSigner(clusterID, nodeID, secret string, keys *NodeKeyMaterial, clk Clock) *Signer {
	if clk == nil {
		clk = NewRealClock()
	}
	return &Signer{
		ClusterID:       clusterID,
		NodeID:          nodeID,
		ClusterSecret:   secret,
		Keys:            keys,
		Clock:           clk,
		ReplayWindowSec: DefaultReplayWindowSec,
		Nonces:          NewNonceCache(clk, 65536),
		peerKeys:        make(map[string]ed25519.PublicKey),
	}
}

// SetPeerPublicKey registers or updates a peer node's Ed25519 public key.
func (s *Signer) SetPeerPublicKey(nodeID string, pub ed25519.PublicKey) {
	nodeID = strings.TrimSpace(nodeID)
	if s == nil || nodeID == "" || len(pub) != ed25519.PublicKeySize {
		return
	}
	cp := make(ed25519.PublicKey, ed25519.PublicKeySize)
	copy(cp, pub)
	s.mu.Lock()
	s.peerKeys[nodeID] = cp
	s.mu.Unlock()
}

func (s *Signer) nowSec() int64 {
	if s != nil && s.Clock != nil {
		return s.Clock.NowMilli() / 1000
	}
	return time.Now().Unix()
}

// SignRequest attaches V2 body-bound authentication headers to req.
func (s *Signer) SignRequest(req *http.Request, body []byte) error {
	if s == nil || req == nil {
		return errors.New("nil signer or request")
	}
	tsSec := s.nowSec()
	tsStr := strconv.FormatInt(tsSec, 10)

	var nonceBytes [12]byte
	if _, err := rand.Read(nonceBytes[:]); err != nil {
		return err
	}
	nonce := hex.EncodeToString(nonceBytes[:])

	bodyHash := sha256.Sum256(body)
	bodyHashHex := hex.EncodeToString(bodyHash[:])

	canonical := canonicalSignString(s.ClusterID, s.NodeID, req.Method, req.URL.RequestURI(), tsStr, nonce, bodyHashHex)

	req.Header.Set(HeaderClusterID, s.ClusterID)
	req.Header.Set(HeaderNodeID, s.NodeID)
	req.Header.Set(HeaderTimestamp, tsStr)
	req.Header.Set(HeaderNonce, nonce)
	req.Header.Set(HeaderBodyHash, bodyHashHex)

	if s.ClusterSecret != "" {
		mac := computeSecretMAC(s.ClusterSecret, canonical)
		req.Header.Set(HeaderSecretMAC, mac)
	}
	if s.Keys != nil && len(s.Keys.PrivateKey) == ed25519.PrivateKeySize {
		sig := ed25519.Sign(s.Keys.PrivateKey, []byte(canonical))
		req.Header.Set(HeaderSignatureV2, base64.StdEncoding.EncodeToString(sig))
	}
	return nil
}

// VerifyRequest authenticates an inbound inter-node request against body bytes.
// Returns the authenticated peer node ID.
func (s *Signer) VerifyRequest(req *http.Request, body []byte, allowUnknownPeerKey bool) (string, error) {
	return s.verifyRequest(req, body, allowUnknownPeerKey, false)
}

// VerifyJoinRequest authenticates an inbound /membership/join request. When a
// shared ClusterSecret is configured, a valid ClusterSecret (or PrevClusterSecret)
// HMAC + timestamp + body hash + nonce allows a rebuilt node reusing the same
// node_id to re-enroll with a fresh Ed25519 keypair; callers MUST still verify
// proof-of-possession of any advertised PublicKeyDER via VerifyKeyProofOfPossession.
func (s *Signer) VerifyJoinRequest(req *http.Request, body []byte) (string, error) {
	return s.verifyRequest(req, body, true, true)
}

// VerifyKeyProofOfPossession verifies that X-Cluster-Signature-V2 on req was
// signed by the private key corresponding to pub.
func (s *Signer) VerifyKeyProofOfPossession(req *http.Request, body []byte, pub ed25519.PublicKey) error {
	if s == nil || req == nil || len(pub) != ed25519.PublicKeySize {
		return errors.New("invalid proof-of-possession arguments")
	}
	clusterID := strings.TrimSpace(req.Header.Get(HeaderClusterID))
	peerID := strings.TrimSpace(req.Header.Get(HeaderNodeID))
	tsStr := strings.TrimSpace(req.Header.Get(HeaderTimestamp))
	nonce := strings.TrimSpace(req.Header.Get(HeaderNonce))
	bodyHash := sha256.Sum256(body)
	bodyHashHex := hex.EncodeToString(bodyHash[:])
	canonical := canonicalSignString(clusterID, peerID, req.Method, req.URL.RequestURI(), tsStr, nonce, bodyHashHex)

	sigB64 := strings.TrimSpace(req.Header.Get(HeaderSignatureV2))
	sig, err := base64.StdEncoding.DecodeString(sigB64)
	if err != nil || !ed25519.Verify(pub, []byte(canonical), sig) {
		return errors.New("ed25519 proof-of-possession signature verification failed")
	}
	return nil
}

func (s *Signer) verifyRequest(req *http.Request, body []byte, allowUnknownPeerKey bool, allowKeyReenroll bool) (string, error) {
	if s == nil || req == nil {
		return "", errors.New("nil signer or request")
	}
	clusterID := strings.TrimSpace(req.Header.Get(HeaderClusterID))
	if clusterID != s.ClusterID {
		return "", fmt.Errorf("cluster_id mismatch: got %q want %q", clusterID, s.ClusterID)
	}
	peerID := strings.TrimSpace(req.Header.Get(HeaderNodeID))
	if peerID == "" {
		return "", errors.New("missing peer node id")
	}
	tsStr := strings.TrimSpace(req.Header.Get(HeaderTimestamp))
	tsSec, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		return "", errors.New("invalid timestamp")
	}
	win := s.ReplayWindowSec
	if win <= 0 {
		win = DefaultReplayWindowSec
	}
	nowSec := s.nowSec()
	diff := nowSec - tsSec
	if diff < 0 {
		diff = -diff
	}
	if diff > win {
		return "", fmt.Errorf("timestamp outside replay window: diff=%ds window=%ds", diff, win)
	}

	nonce := strings.TrimSpace(req.Header.Get(HeaderNonce))
	if len(nonce) < 12 || len(nonce) > 128 {
		return "", errors.New("invalid nonce length")
	}

	bodyHash := sha256.Sum256(body)
	bodyHashHex := hex.EncodeToString(bodyHash[:])
	if subtle.ConstantTimeCompare([]byte(bodyHashHex), []byte(strings.TrimSpace(req.Header.Get(HeaderBodyHash)))) != 1 {
		return "", errors.New("body hash mismatch")
	}

	canonical := canonicalSignString(clusterID, peerID, req.Method, req.URL.RequestURI(), tsStr, nonce, bodyHashHex)

	// Verify cluster secret MAC (supports dual-secret rotation).
	if s.ClusterSecret != "" {
		gotMAC := strings.TrimSpace(req.Header.Get(HeaderSecretMAC))
		ok := subtle.ConstantTimeCompare([]byte(gotMAC), []byte(computeSecretMAC(s.ClusterSecret, canonical))) == 1
		if !ok && s.PrevClusterSecret != "" {
			ok = subtle.ConstantTimeCompare([]byte(gotMAC), []byte(computeSecretMAC(s.PrevClusterSecret, canonical))) == 1
		}
		if !ok {
			return "", errors.New("cluster secret MAC verification failed")
		}
	}

	// Verify peer Ed25519 signature if we know its public key (or strictly require it).
	// For /membership/join with a valid ClusterSecret HMAC, allowKeyReenroll skips the
	// old cached peer key so a rebuilt machine reusing node_id can rotate its Ed25519 key;
	// handleMembershipJoin still verifies proof-of-possession against the newly presented key.
	s.mu.RLock()
	peerPub, hasKey := s.peerKeys[peerID]
	s.mu.RUnlock()

	if hasKey && !(allowKeyReenroll && s.ClusterSecret != "") {
		if len(peerPub) != ed25519.PublicKeySize {
			return "", fmt.Errorf("invalid cached peer public key length for node %q", peerID)
		}
		sigB64 := strings.TrimSpace(req.Header.Get(HeaderSignatureV2))
		sig, err := base64.StdEncoding.DecodeString(sigB64)
		if err != nil || !ed25519.Verify(peerPub, []byte(canonical), sig) {
			return "", errors.New("ed25519 V2 signature verification failed")
		}
	} else if !hasKey && !allowUnknownPeerKey {
		return "", fmt.Errorf("unknown peer public key for node %q", peerID)
	} else if !hasKey && s.ClusterSecret == "" {
		return "", fmt.Errorf("cannot authenticate unknown peer %q without cluster_secret", peerID)
	}

	// Record nonce only AFTER cryptographic checks succeed so unauthenticated traffic cannot pollute the cache.
	if s.Nonces != nil {
		if !s.Nonces.CheckAndRecord(peerID+":"+nonce, win*2+10) {
			return "", errors.New("replayed request nonce")
		}
	}
	return peerID, nil
}

func canonicalSignString(clusterID, nodeID, method, reqURI, ts, nonce, bodyHashHex string) string {
	return "v2\n" + clusterID + "\n" + nodeID + "\n" + method + "\n" + reqURI + "\n" + ts + "\n" + nonce + "\n" + bodyHashHex
}

func computeSecretMAC(secret, canonical string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(canonical))
	return hex.EncodeToString(mac.Sum(nil))
}
