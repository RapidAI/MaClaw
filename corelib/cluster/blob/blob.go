package blob

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/cluster/wire"
)

var (
	// ErrNotFound is returned when a content-addressed blob does not exist locally or on any reachable peer.
	ErrNotFound = errors.New("blob not found")
	// ErrIntegrityMismatch is returned if fetched/written bytes do not match their claimed SHA-256.
	ErrIntegrityMismatch = errors.New("blob sha256 integrity mismatch")
	validNamespaceRe     = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)
)

// Driver is the pluggable storage backend SPI for cluster binary objects
// (e.g., LocalFSDriver by default, or an S3/OSS driver in enterprise deployments).
type Driver interface {
	PutBytes(ctx context.Context, namespace string, data []byte) ([32]byte, error)
	PutWithHash(ctx context.Context, namespace string, hash [32]byte, data []byte) error
	GetBytes(ctx context.Context, namespace string, hash [32]byte) ([]byte, error)
	Has(ctx context.Context, namespace string, hash [32]byte) (bool, int64, error)
	Delete(ctx context.Context, namespace string, hash [32]byte) error
}

// LocalFSDriver stores immutable content-addressed blobs under <root>/<namespace>/<hh>/<sha256hex>.
type LocalFSDriver struct {
	Root string
}

// NewLocalFSDriver creates a LocalFSDriver rooted at root.
func NewLocalFSDriver(root string) (*LocalFSDriver, error) {
	if strings.TrimSpace(root) == "" {
		return nil, errors.New("blob root directory is required")
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, err
	}
	return &LocalFSDriver{Root: root}, nil
}

func validateNamespace(ns string) error {
	if !validNamespaceRe.MatchString(ns) {
		return fmt.Errorf("invalid blob namespace %q", ns)
	}
	return nil
}

func (d *LocalFSDriver) pathFor(ns string, hash [32]byte) (string, error) {
	if err := validateNamespace(ns); err != nil {
		return "", err
	}
	hexHash := hex.EncodeToString(hash[:])
	return filepath.Join(d.Root, ns, hexHash[:2], hexHash), nil
}

func (d *LocalFSDriver) PutBytes(ctx context.Context, namespace string, data []byte) ([32]byte, error) {
	sum := sha256.Sum256(data)
	if err := d.PutWithHash(ctx, namespace, sum, data); err != nil {
		return [32]byte{}, err
	}
	return sum, nil
}

func (d *LocalFSDriver) PutWithHash(ctx context.Context, namespace string, hash [32]byte, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	actual := sha256.Sum256(data)
	if actual != hash {
		return ErrIntegrityMismatch
	}
	dst, err := d.pathFor(namespace, hash)
	if err != nil {
		return err
	}
	if st, err := os.Stat(dst); err == nil && st.Size() == int64(len(data)) {
		if existing, rErr := os.ReadFile(dst); rErr == nil && sha256.Sum256(existing) == hash {
			return nil // already stored and verified
		}
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".blob-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, dst); err != nil {
		// On Windows/race a concurrent writer may have won; check if dst exists with expected size.
		if st, statErr := os.Stat(dst); statErr == nil && st.Size() == int64(len(data)) {
			return nil
		}
		return err
	}
	cleanup = false
	return nil
}

func (d *LocalFSDriver) GetBytes(ctx context.Context, namespace string, hash [32]byte) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dst, err := d.pathFor(namespace, hash)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(dst)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	actual := sha256.Sum256(data)
	if actual != hash {
		return nil, ErrIntegrityMismatch
	}
	return data, nil
}

func (d *LocalFSDriver) Has(ctx context.Context, namespace string, hash [32]byte) (bool, int64, error) {
	if err := ctx.Err(); err != nil {
		return false, 0, err
	}
	dst, err := d.pathFor(namespace, hash)
	if err != nil {
		return false, 0, err
	}
	st, err := os.Stat(dst)
	if err != nil {
		if os.IsNotExist(err) {
			return false, 0, nil
		}
		return false, 0, err
	}
	return true, st.Size(), nil
}

func (d *LocalFSDriver) Delete(ctx context.Context, namespace string, hash [32]byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	dst, err := d.pathFor(namespace, hash)
	if err != nil {
		return err
	}
	err = os.Remove(dst)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// PeerEndpoint identifies a peer capable of storing/serving replicated blobs.
type PeerEndpoint struct {
	NodeID       string
	AdvertiseURL string
}

// ReplicaIndex tracks which nodes hold each (namespace, sha256) blob.
// Typically backed by the replicated SQLite `cluster_blob_replicas` table.
type ReplicaIndex interface {
	RecordReplica(ctx context.Context, namespace string, hash [32]byte, nodeID string, sizeBytes int64) error
	ListHolders(ctx context.Context, namespace string, hash [32]byte) ([]string, error)
}

// PeerProvider returns currently reachable peer endpoints for replication and Read-Through.
type PeerProvider func() []PeerEndpoint

// Config configures PeerReplicatedStore.
type Config struct {
	SelfNodeID          string
	ReplicationFactor   int
	MaxSyncBandwidthBPS int64 // 0 = unlimited
	MaxBlobBytes        int64
}

type blobFlight struct {
	done chan struct{}
	data []byte
	err  error
}

// PeerReplicatedStore layers async peer replication + transparent Read-Through
// over any Driver SPI, with bandwidth throttling, singleflight fetch coalescing,
// and SHA-256 verification.
type PeerReplicatedStore struct {
	driver    Driver
	transport wire.Transport
	index     ReplicaIndex
	peers     PeerProvider
	cfg       Config

	bwMu        sync.Mutex
	bwNextAllow time.Time

	flightMu sync.Mutex
	flights  map[string]*blobFlight

	asyncSem   chan struct{}
	closeMu    sync.RWMutex
	closed     bool
	stopCtx    context.Context
	stopCancel context.CancelFunc
	wg         sync.WaitGroup
}

// NewPeerReplicatedStore constructs a PeerReplicatedStore.
func NewPeerReplicatedStore(driver Driver, transport wire.Transport, index ReplicaIndex, peers PeerProvider, cfg Config) *PeerReplicatedStore {
	if cfg.ReplicationFactor <= 0 {
		cfg.ReplicationFactor = 2
	}
	if cfg.MaxBlobBytes <= 0 {
		cfg.MaxBlobBytes = 32 << 20
	}
	stopCtx, stopCancel := context.WithCancel(context.Background())
	return &PeerReplicatedStore{
		driver:     driver,
		transport:  transport,
		index:      index,
		peers:      peers,
		cfg:        cfg,
		flights:    make(map[string]*blobFlight),
		asyncSem:   make(chan struct{}, 8),
		stopCtx:    stopCtx,
		stopCancel: stopCancel,
	}
}

// Close cancels any in-flight async peer replications and waits for them to exit cleanly.
func (s *PeerReplicatedStore) Close() {
	if s == nil {
		return
	}
	s.closeMu.Lock()
	s.closed = true
	if s.stopCancel != nil {
		s.stopCancel()
	}
	s.closeMu.Unlock()
	s.wg.Wait()
}

func (s *PeerReplicatedStore) throttle(ctx context.Context, n int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.cfg.MaxSyncBandwidthBPS <= 0 || n <= 0 {
		return nil
	}
	dur := time.Duration(float64(n) / float64(s.cfg.MaxSyncBandwidthBPS) * float64(time.Second))
	if dur <= 0 {
		return nil
	}
	s.bwMu.Lock()
	now := time.Now()
	waitUntil := s.bwNextAllow
	if waitUntil.Before(now) {
		waitUntil = now
	}
	s.bwNextAllow = waitUntil.Add(dur)
	wait := waitUntil.Sub(now)
	s.bwMu.Unlock()

	if wait <= 0 {
		return nil
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// Put stores data locally, records the replica index, and asynchronously pushes
// to peers up to ReplicationFactor - 1.
func (s *PeerReplicatedStore) Put(ctx context.Context, namespace string, data []byte) ([32]byte, error) {
	if int64(len(data)) > s.cfg.MaxBlobBytes {
		return [32]byte{}, fmt.Errorf("blob size %d exceeds max %d", len(data), s.cfg.MaxBlobBytes)
	}
	hash, err := s.driver.PutBytes(ctx, namespace, data)
	if err != nil {
		return [32]byte{}, err
	}
	if s.index != nil && s.cfg.SelfNodeID != "" {
		_ = s.index.RecordReplica(ctx, namespace, hash, s.cfg.SelfNodeID, int64(len(data)))
	}
	if s.cfg.ReplicationFactor > 1 && s.transport != nil && s.peers != nil {
		s.closeMu.RLock()
		if !s.closed {
			select {
			case s.asyncSem <- struct{}{}:
				cp := make([]byte, len(data))
				copy(cp, data)
				s.wg.Add(1)
				go func() {
					defer s.wg.Done()
					defer func() { <-s.asyncSem }()
					repCtx, cancel := context.WithTimeout(s.stopCtx, 30*time.Second)
					defer cancel()
					_ = s.ReplicateSync(repCtx, namespace, hash, cp, s.cfg.ReplicationFactor-1)
				}()
			default:
				// Backpressure: rely on Read-Through if async replication slots are full.
			}
		}
		s.closeMu.RUnlock()
	}
	return hash, nil
}

// ReplicateSync synchronously pushes a blob to at least targetPeers healthy peers.
func (s *PeerReplicatedStore) ReplicateSync(ctx context.Context, namespace string, hash [32]byte, data []byte, targetPeers int) error {
	if err := validateNamespace(namespace); err != nil {
		return err
	}
	if s.cfg.MaxBlobBytes > 0 && int64(len(data)) > s.cfg.MaxBlobBytes {
		return fmt.Errorf("blob size %d exceeds max %d", len(data), s.cfg.MaxBlobBytes)
	}
	if sha256.Sum256(data) != hash {
		return ErrIntegrityMismatch
	}
	if targetPeers <= 0 || s.transport == nil || s.peers == nil {
		return nil
	}
	hexHash := hex.EncodeToString(hash[:])
	path := "/api/internal/cluster/blob?ns=" + url.QueryEscape(namespace) + "&sha256=" + hexHash
	replicated := 0
	seenPeers := make(map[string]bool)
	var lastErr error
	for _, p := range s.peers() {
		if p.NodeID == "" || p.NodeID == s.cfg.SelfNodeID || p.AdvertiseURL == "" || seenPeers[p.NodeID] {
			continue
		}
		seenPeers[p.NodeID] = true
		if s.transport.CircuitState(p.NodeID) == wire.CircuitOpen {
			lastErr = wire.ErrCircuitOpen
			continue
		}
		if err := s.throttle(ctx, int64(len(data))); err != nil {
			return err
		}
		resp, err := s.transport.Do(ctx, p.NodeID, p.AdvertiseURL, http.MethodPut, path, data, "application/octet-stream")
		if err != nil {
			lastErr = err
			continue
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			replicated++
			if s.index != nil {
				_ = s.index.RecordReplica(ctx, namespace, hash, p.NodeID, int64(len(data)))
			}
			if replicated >= targetPeers {
				return nil
			}
		} else {
			lastErr = fmt.Errorf("peer %s returned %d", p.NodeID, resp.StatusCode)
		}
	}
	if replicated == 0 && lastErr != nil {
		return lastErr
	}
	return nil
}

// Get retrieves a blob locally; on miss or local corruption (ErrIntegrityMismatch),
// performs singleflight-coalesced transparent Read-Through from known holders (or active
// peers), verifies SHA-256, and caches/heals locally.
func (s *PeerReplicatedStore) Get(ctx context.Context, namespace string, hash [32]byte) ([]byte, error) {
	data, err := s.driver.GetBytes(ctx, namespace, hash)
	if err == nil {
		return data, nil
	}
	localCorrupt := errors.Is(err, ErrIntegrityMismatch)
	if !errors.Is(err, ErrNotFound) && !localCorrupt {
		return nil, err
	}
	if localCorrupt {
		// Remove corrupt local copy so a verified peer copy can overwrite it cleanly.
		_ = s.driver.Delete(ctx, namespace, hash)
	}
	if s.transport == nil || s.peers == nil {
		if localCorrupt {
			return nil, ErrIntegrityMismatch
		}
		return nil, ErrNotFound
	}

	hexHash := hex.EncodeToString(hash[:])
	flightKey := namespace + "\x00" + hexHash

	s.flightMu.Lock()
	if existing, ok := s.flights[flightKey]; ok {
		s.flightMu.Unlock()
		select {
		case <-existing.done:
			if existing.err != nil {
				return nil, existing.err
			}
			return append([]byte(nil), existing.data...), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	fl := &blobFlight{done: make(chan struct{})}
	s.flights[flightKey] = fl
	s.flightMu.Unlock()

	s.closeMu.RLock()
	if s.closed {
		s.closeMu.RUnlock()
		fl.err = context.Canceled
		s.flightMu.Lock()
		if s.flights[flightKey] == fl {
			delete(s.flights, flightKey)
		}
		s.flightMu.Unlock()
		close(fl.done)
		return nil, context.Canceled
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer func() {
			s.flightMu.Lock()
			if s.flights[flightKey] == fl {
				delete(s.flights, flightKey)
			}
			s.flightMu.Unlock()
			close(fl.done)
		}()
		fetchCtx, cancel := context.WithTimeout(s.stopCtx, 30*time.Second)
		defer cancel()
		fl.data, fl.err = s.fetchFromPeers(fetchCtx, namespace, hash, hexHash, localCorrupt)
	}()
	s.closeMu.RUnlock()

	select {
	case <-fl.done:
		if fl.err != nil {
			return nil, fl.err
		}
		return append([]byte(nil), fl.data...), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *PeerReplicatedStore) fetchFromPeers(ctx context.Context, namespace string, hash [32]byte, hexHash string, localCorrupt bool) ([]byte, error) {
	// Prioritize peers known to hold the blob via ReplicaIndex.
	peerMap := make(map[string]PeerEndpoint)
	allPeers := s.peers()
	for _, p := range allPeers {
		if p.NodeID != "" && p.NodeID != s.cfg.SelfNodeID && p.AdvertiseURL != "" {
			peerMap[p.NodeID] = p
		}
	}
	ordered := make([]PeerEndpoint, 0, len(peerMap))
	seen := make(map[string]bool, len(peerMap))
	if s.index != nil {
		if holders, idxErr := s.index.ListHolders(ctx, namespace, hash); idxErr == nil {
			for _, id := range holders {
				if p, ok := peerMap[id]; ok && !seen[id] {
					ordered = append(ordered, p)
					seen[id] = true
				}
			}
		}
	}
	for _, p := range allPeers {
		if p.NodeID != "" && p.NodeID != s.cfg.SelfNodeID && p.AdvertiseURL != "" && !seen[p.NodeID] {
			ordered = append(ordered, p)
			seen[p.NodeID] = true
		}
	}

	path := "/api/internal/cluster/blob?ns=" + url.QueryEscape(namespace) + "&sha256=" + hexHash
	for _, p := range ordered {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		resp, err := s.transport.Do(ctx, p.NodeID, p.AdvertiseURL, http.MethodGet, path, nil, "")
		if err != nil || resp.StatusCode != http.StatusOK {
			continue
		}
		if s.cfg.MaxBlobBytes > 0 && int64(len(resp.Body)) > s.cfg.MaxBlobBytes {
			continue
		}
		if sha256.Sum256(resp.Body) != hash {
			continue
		}
		if err := s.driver.PutWithHash(ctx, namespace, hash, resp.Body); err == nil {
			if s.index != nil && s.cfg.SelfNodeID != "" {
				_ = s.index.RecordReplica(ctx, namespace, hash, s.cfg.SelfNodeID, int64(len(resp.Body)))
			}
		}
		return resp.Body, nil
	}
	if localCorrupt {
		return nil, ErrIntegrityMismatch
	}
	return nil, ErrNotFound
}

// HandleHTTP serves GET (fetch local blob) and PUT (store replicated blob) for
// /api/internal/cluster/blob. Caller middleware must authenticate the peer first.
func (s *PeerReplicatedStore) HandleHTTP(w http.ResponseWriter, r *http.Request) {
	ns := strings.TrimSpace(r.URL.Query().Get("ns"))
	hexHash := strings.TrimSpace(r.URL.Query().Get("sha256"))
	if err := validateNamespace(ns); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	rawHash, err := hex.DecodeString(hexHash)
	if err != nil || len(rawHash) != 32 {
		http.Error(w, "invalid sha256", http.StatusBadRequest)
		return
	}
	var hash [32]byte
	copy(hash[:], rawHash)

	switch r.Method {
	case http.MethodGet:
		data, err := s.driver.GetBytes(r.Context(), ns, hash)
		if errors.Is(err, ErrIntegrityMismatch) {
			// Evict corrupt local file and report 404 so the caller moves to the next
			// healthy holder without falsely tripping our peer CircuitBreaker with 500.
			_ = s.driver.Delete(r.Context(), ns, hash)
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		if errors.Is(err, ErrNotFound) {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.Copy(w, bytes.NewReader(data))

	case http.MethodPut:
		body, err := io.ReadAll(io.LimitReader(r.Body, s.cfg.MaxBlobBytes+1))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if int64(len(body)) > s.cfg.MaxBlobBytes {
			http.Error(w, "blob too large", http.StatusRequestEntityTooLarge)
			return
		}
		if err := s.driver.PutWithHash(r.Context(), ns, hash, body); err != nil {
			if errors.Is(err, ErrIntegrityMismatch) {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if s.index != nil && s.cfg.SelfNodeID != "" {
			_ = s.index.RecordReplica(r.Context(), ns, hash, s.cfg.SelfNodeID, int64(len(body)))
		}
		w.WriteHeader(http.StatusNoContent)

	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}
