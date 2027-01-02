package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/rdprelay"
	"github.com/google/uuid"
	_ "modernc.org/sqlite"
)

// ErrAlreadyInitialized is returned by Init when the node DB already has state
// and forceReset is false (protects existing shared users from accidental wipes).
var ErrAlreadyInitialized = errors.New("rdprelay: node database already initialized (use --force-reset to overwrite)")

// NodeState holds the relational node metadata persisted in SQLite.
type NodeState struct {
	NodeID          string
	KDFSalt         string
	PasswordHash    string
	PasswordVersion int
	TLSCertPEM      string
	TLSKeyPEM       string
	TLSCertSHA256   string
	UpdatedAt       int64
}

// ConfigStore persists node identity, password hash/version, and self-signed
// TLS material in a relational SQLite table (zero JSON blobs).
type ConfigStore struct {
	db    *sql.DB
	cache rdprelay.KeyCache

	mu    sync.RWMutex
	state NodeState
}

func openConfigStore(dbPath string) (*ConfigStore, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := migrateConfigStore(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	cs := &ConfigStore{db: db}
	if st, ok, err := cs.loadFromDB(); err == nil && ok {
		cs.state = st
	}
	return cs, nil
}

func migrateConfigStore(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS rdprelay_node_config (
		id               INTEGER PRIMARY KEY CHECK (id = 1),
		relay_node_id    TEXT NOT NULL,
		kdf_salt         TEXT NOT NULL,
		password_hash    TEXT NOT NULL,
		password_version INTEGER NOT NULL DEFAULT 1,
		tls_cert_pem     TEXT NOT NULL DEFAULT '',
		tls_key_pem      TEXT NOT NULL DEFAULT '',
		tls_cert_sha256  TEXT NOT NULL DEFAULT '',
		updated_at       INTEGER NOT NULL
	)`)
	return err
}

func (s *ConfigStore) Close() error { return s.db.Close() }

func (s *ConfigStore) loadFromDB() (NodeState, bool, error) {
	var st NodeState
	err := s.db.QueryRow(`SELECT relay_node_id, kdf_salt, password_hash, password_version, tls_cert_pem, tls_key_pem, tls_cert_sha256, updated_at
		FROM rdprelay_node_config WHERE id = 1`).
		Scan(&st.NodeID, &st.KDFSalt, &st.PasswordHash, &st.PasswordVersion, &st.TLSCertPEM, &st.TLSKeyPEM, &st.TLSCertSHA256, &st.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return NodeState{}, false, nil
	}
	if err != nil {
		return NodeState{}, false, err
	}
	return st, true, nil
}

// State returns a snapshot of the current node state.
func (s *ConfigStore) State() NodeState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.state
}

// HasState reports whether the node has been initialized.
func (s *ConfigStore) HasState() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.state.NodeID != ""
}

// Init creates or (with forceReset=true) replaces the node configuration.
func (s *ConfigStore) Init(registerPassword string, forceReset bool, extraSANs []string) (NodeState, error) {
	if err := rdprelay.ValidatePassword(registerPassword); err != nil {
		return NodeState{}, err
	}
	_, exists, err := s.loadFromDB()
	if err != nil {
		return NodeState{}, err
	}
	if exists && !forceReset {
		return NodeState{}, ErrAlreadyInitialized
	}

	nodeID := "node_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
	salt, err := rdprelay.GenerateSalt()
	if err != nil {
		return NodeState{}, err
	}
	hash := rdprelay.HashPassword(registerPassword, salt)
	certPEM, keyPEM, fp, err := generateSelfSignedCert(nodeID, extraSANs)
	if err != nil {
		return NodeState{}, err
	}
	now := time.Now().UnixMilli()
	st := NodeState{
		NodeID:          nodeID,
		KDFSalt:         salt,
		PasswordHash:    hash,
		PasswordVersion: 1,
		TLSCertPEM:      certPEM,
		TLSKeyPEM:       keyPEM,
		TLSCertSHA256:   fp,
		UpdatedAt:       now,
	}
	keys, err := rdprelay.DeriveAllKeys(registerPassword, salt)
	if err != nil {
		return NodeState{}, err
	}

	_, err = s.db.Exec(`INSERT INTO rdprelay_node_config
		(id, relay_node_id, kdf_salt, password_hash, password_version, tls_cert_pem, tls_key_pem, tls_cert_sha256, updated_at)
		VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			relay_node_id = excluded.relay_node_id,
			kdf_salt = excluded.kdf_salt,
			password_hash = excluded.password_hash,
			password_version = excluded.password_version,
			tls_cert_pem = excluded.tls_cert_pem,
			tls_key_pem = excluded.tls_key_pem,
			tls_cert_sha256 = excluded.tls_cert_sha256,
			updated_at = excluded.updated_at`,
		st.NodeID, st.KDFSalt, st.PasswordHash, st.PasswordVersion,
		st.TLSCertPEM, st.TLSKeyPEM, st.TLSCertSHA256, st.UpdatedAt)
	if err != nil {
		return NodeState{}, err
	}

	s.mu.Lock()
	s.state = st
	s.mu.Unlock()
	s.cache.Set(st.PasswordVersion, keys)
	return st, nil
}

// Keys returns the derived keys for the current password version, loading from
// memory cache or deriving them once from the env-supplied password fallback.
func (s *ConfigStore) Keys(registerPassword string) (rdprelay.DerivedKeys, int, error) {
	st := s.State()
	if st.NodeID == "" {
		return rdprelay.DerivedKeys{}, 0, errors.New("rdprelay: node not initialized")
	}
	if cached, ok := s.cache.Get(st.PasswordVersion); ok {
		return cached, st.PasswordVersion, nil
	}
	if registerPassword == "" {
		return rdprelay.DerivedKeys{}, st.PasswordVersion, errors.New("rdprelay: master keys not loaded")
	}
	if rdprelay.HashPassword(registerPassword, st.KDFSalt) != st.PasswordHash {
		return rdprelay.DerivedKeys{}, st.PasswordVersion, errors.New(rdprelay.ErrCodeUnauthorized)
	}
	keys, err := rdprelay.DeriveAllKeys(registerPassword, st.KDFSalt)
	if err != nil {
		return rdprelay.DerivedKeys{}, st.PasswordVersion, err
	}
	s.cache.Set(st.PasswordVersion, keys)
	return keys, st.PasswordVersion, nil
}

// SeedKeys stores pre-derived keys for the current password version (used on startup
// when loading the persisted master key file or password env var).
func (s *ConfigStore) SeedKeys(keys rdprelay.DerivedKeys, version int) {
	s.cache.Set(version, keys)
}

// RotatePassword atomically updates the password hash and increments password_version
// if expectedPwdVer matches the current version.
func (s *ConfigStore) RotatePassword(newPassword string, expectedPwdVer int) (int, rdprelay.DerivedKeys, error) {
	if err := rdprelay.ValidatePassword(newPassword); err != nil {
		return 0, rdprelay.DerivedKeys{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if expectedPwdVer > 0 && s.state.PasswordVersion != expectedPwdVer {
		return 0, rdprelay.DerivedKeys{}, errors.New(rdprelay.ErrCodeVersionConflict)
	}
	newVer := s.state.PasswordVersion + 1
	newHash := rdprelay.HashPassword(newPassword, s.state.KDFSalt)
	newKeys, err := rdprelay.DeriveAllKeys(newPassword, s.state.KDFSalt)
	if err != nil {
		return 0, rdprelay.DerivedKeys{}, err
	}
	now := time.Now().UnixMilli()
	res, err := s.db.Exec(`UPDATE rdprelay_node_config
		SET password_hash = ?, password_version = ?, updated_at = ?
		WHERE id = 1 AND password_version = ?`,
		newHash, newVer, now, s.state.PasswordVersion)
	if err != nil {
		return 0, rdprelay.DerivedKeys{}, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return 0, rdprelay.DerivedKeys{}, errors.New(rdprelay.ErrCodeVersionConflict)
	}
	s.state.PasswordHash = newHash
	s.state.PasswordVersion = newVer
	s.state.UpdatedAt = now
	s.cache.Set(newVer, newKeys)
	return newVer, newKeys, nil
}

// generateSelfSignedCert creates a 10-year ECDSA P-256 TLS cert and returns
// (certPEM, keyPEM, certSHA256Hex).
func generateSelfSignedCert(nodeID string, extraSANs []string) (string, string, string, error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", "", "", err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return "", "", "", err
	}
	tmpl := x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "maclaw-rdprelay-" + nodeID},
		NotBefore:    time.Now().Add(-1 * time.Hour),
		NotAfter:     time.Now().Add(10 * 365 * 24 * time.Hour),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
		DNSNames:     []string{"localhost"},
	}
	for _, raw := range extraSANs {
		h := strings.TrimSpace(raw)
		if h == "" {
			continue
		}
		if ip := net.ParseIP(h); ip != nil {
			tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
		} else {
			tmpl.DNSNames = append(tmpl.DNSNames, h)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	if err != nil {
		return "", "", "", err
	}
	fp := sha256.Sum256(der)
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		return "", "", "", err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	return string(certPEM), string(keyPEM), hex.EncodeToString(fp[:]), nil
}

// writeMasterKeyFile atomically stores the current 32-byte derived master key
// in a 0600 file so crashes mid-write cannot corrupt it and restarts do not
// require storing the plaintext register password on disk.
func writeMasterKeyFile(path string, mk []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(hex.EncodeToString(mk)), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func readMasterKeyFile(path string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	mk, err := hex.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(mk) != 32 {
		return nil, fmt.Errorf("rdprelay: invalid master key file %s", path)
	}
	return mk, nil
}
