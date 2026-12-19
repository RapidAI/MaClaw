package ha

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hubcenter/internal/store"
)

// batchingOpsRepo layers the optional DB-9 batch capability on top of the
// existing fake so the batch path and both fallback paths can be exercised
// without a real SQLite database.
type batchingOpsRepo struct {
	*fakeHASyncOpRepo
	versionsRepo        *fakeHAEntityVersionRepo
	lookupsFail         bool
	bookkeepingFail     bool
	lookupCalls         int
	bookkeepingCalls    int
	bookkeepingOps      []*store.HASyncOp
	bookkeepingVersions []*store.HAEntityVersion
}

func (r *batchingOpsRepo) AppliedOpIDs(_ context.Context, opIDs []string) (map[string]bool, error) {
	r.lookupCalls++
	if r.lookupsFail {
		return nil, errors.New("lookup failed")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]bool, len(opIDs))
	for _, id := range opIDs {
		if r.applied != nil && r.applied[id] {
			out[id] = true
		}
	}
	return out, nil
}

func (r *batchingOpsRepo) EntityVersions(ctx context.Context, refs []store.HAEntityKey) (map[store.HAEntityKey]*store.HAEntityVersion, error) {
	if r.lookupsFail {
		return nil, errors.New("lookup failed")
	}
	out := make(map[store.HAEntityKey]*store.HAEntityVersion, len(refs))
	for _, ref := range refs {
		if r.versionsRepo == nil {
			continue
		}
		item, err := r.versionsRepo.Get(ctx, ref.EntityType, ref.EntityID)
		if err != nil {
			return nil, err
		}
		if item != nil {
			out[ref] = item
		}
	}
	return out, nil
}

func (r *batchingOpsRepo) RecordRemoteBookkeeping(_ context.Context, ops []*store.HASyncOp, versions []*store.HAEntityVersion, applied []*store.HAAppliedOp) error {
	r.bookkeepingCalls++
	if r.bookkeepingFail {
		return errors.New("bookkeeping failed")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, op := range ops {
		cp := *op
		r.bookkeepingOps = append(r.bookkeepingOps, &cp)
		duplicate := false
		for _, existing := range r.remoteOps {
			if existing.OpID == op.OpID {
				duplicate = true
				break
			}
		}
		if !duplicate {
			r.remoteOps = append(r.remoteOps, &cp)
		}
	}
	for _, version := range versions {
		cp := *version
		r.bookkeepingVersions = append(r.bookkeepingVersions, &cp)
		if r.versionsRepo != nil {
			_ = r.versionsRepo.Upsert(context.Background(), &cp)
		}
	}
	if r.applied == nil {
		r.applied = map[string]bool{}
	}
	for _, item := range applied {
		r.applied[item.OpID] = true
	}
	return nil
}

func newBatchTestOp(opID, email string, version int64, at time.Time) *store.HASyncOp {
	payload := `{"email":"` + email + `"}`
	return &store.HASyncOp{
		OpID:          opID,
		SourceNodeID:  "hc-2",
		EntityType:    EntityBlockedEmail,
		EntityID:      email,
		OpType:        OpUpsert,
		EntityVersion: version,
		OccurredAt:    at,
		PayloadJSON:   payload,
		PayloadHash:   testPayloadHash(payload),
	}
}

func TestApplyRemoteOpsBatchUsesBulkBookkeeping(t *testing.T) {
	versionsRepo := &fakeHAEntityVersionRepo{items: map[string]*store.HAEntityVersion{}}
	opsRepo := &batchingOpsRepo{fakeHASyncOpRepo: &fakeHASyncOpRepo{}, versionsRepo: versionsRepo}
	svc := &Service{nodeID: "hc-1", ops: opsRepo, versions: versionsRepo}
	now := time.Now().UTC()
	ops := []*store.HASyncOp{
		newBatchTestOp("op-b1", "a@example.com", 1, now),
		newBatchTestOp("op-b2", "a@example.com", 2, now.Add(time.Second)),
		newBatchTestOp("op-b3", "b@example.com", 1, now),
	}
	if err := svc.ApplyRemoteOps(context.Background(), ops); err != nil {
		t.Fatalf("ApplyRemoteOps() error = %v", err)
	}
	if opsRepo.lookupCalls != 1 {
		t.Fatalf("bulk applied lookup calls = %d, want 1", opsRepo.lookupCalls)
	}
	if opsRepo.bookkeepingCalls != 1 {
		t.Fatalf("batch bookkeeping calls = %d, want 1", opsRepo.bookkeepingCalls)
	}
	if len(opsRepo.remoteOps) != 3 {
		t.Fatalf("recorded remote ops = %d, want 3", len(opsRepo.remoteOps))
	}
	if len(opsRepo.bookkeepingVersions) != 3 {
		t.Fatalf("batch version rows = %d, want 3", len(opsRepo.bookkeepingVersions))
	}
	for _, op := range ops {
		applied, err := opsRepo.HasApplied(context.Background(), op.OpID)
		if err != nil || !applied {
			t.Fatalf("op %s applied = %v, err = %v, want true", op.OpID, applied, err)
		}
	}
	got, err := versionsRepo.Get(context.Background(), EntityBlockedEmail, "a@example.com")
	if err != nil {
		t.Fatalf("version Get() error = %v", err)
	}
	if got == nil || got.Version != 2 {
		t.Fatalf("entity a version = %+v, want 2", got)
	}
}

func TestApplyRemoteOpsBatchSkipsObsoleteOpAndRecordsMarkerOnly(t *testing.T) {
	now := time.Now().UTC()
	versionsRepo := &fakeHAEntityVersionRepo{items: map[string]*store.HAEntityVersion{
		EntityBlockedEmail + ":a@example.com": {EntityType: EntityBlockedEmail, EntityID: "a@example.com", Version: 5, UpdatedAt: now, UpdatedByNodeID: "hc-1"},
	}}
	opsRepo := &batchingOpsRepo{fakeHASyncOpRepo: &fakeHASyncOpRepo{}, versionsRepo: versionsRepo}
	svc := &Service{nodeID: "hc-1", ops: opsRepo, versions: versionsRepo}
	obsolete := newBatchTestOp("op-old", "a@example.com", 4, now)
	if err := svc.ApplyRemoteOps(context.Background(), []*store.HASyncOp{obsolete}); err != nil {
		t.Fatalf("ApplyRemoteOps() error = %v", err)
	}
	if len(opsRepo.bookkeepingOps) != 0 {
		t.Fatalf("obsolete op logged = %d, want 0", len(opsRepo.bookkeepingOps))
	}
	if len(opsRepo.bookkeepingVersions) != 0 {
		t.Fatalf("obsolete op version rows = %d, want 0", len(opsRepo.bookkeepingVersions))
	}
	applied, err := opsRepo.HasApplied(context.Background(), "op-old")
	if err != nil || !applied {
		t.Fatalf("obsolete op applied marker = %v, err = %v, want true", applied, err)
	}
	got, err := versionsRepo.Get(context.Background(), EntityBlockedEmail, "a@example.com")
	if err != nil {
		t.Fatalf("version Get() error = %v", err)
	}
	if got == nil || got.Version != 5 {
		t.Fatalf("obsolete op overwrote version: %+v", got)
	}
}

func TestApplyRemoteOpsBatchFallsBackToPerOpBookkeeping(t *testing.T) {
	versionsRepo := &fakeHAEntityVersionRepo{items: map[string]*store.HAEntityVersion{}}
	opsRepo := &batchingOpsRepo{fakeHASyncOpRepo: &fakeHASyncOpRepo{}, versionsRepo: versionsRepo, bookkeepingFail: true}
	svc := &Service{nodeID: "hc-1", ops: opsRepo, versions: versionsRepo}
	op := newBatchTestOp("op-fallback-write", "w@example.com", 1, time.Now().UTC())
	if err := svc.ApplyRemoteOps(context.Background(), []*store.HASyncOp{op}); err != nil {
		t.Fatalf("ApplyRemoteOps() error = %v", err)
	}
	if opsRepo.bookkeepingCalls != 1 {
		t.Fatalf("batch bookkeeping calls = %d, want 1", opsRepo.bookkeepingCalls)
	}
	if len(opsRepo.remoteOps) != 1 {
		t.Fatalf("per-op fallback recorded remote ops = %d, want 1", len(opsRepo.remoteOps))
	}
	applied, err := opsRepo.HasApplied(context.Background(), op.OpID)
	if err != nil || !applied {
		t.Fatalf("per-op fallback applied = %v, err = %v, want true", applied, err)
	}
	got, err := versionsRepo.Get(context.Background(), op.EntityType, op.EntityID)
	if err != nil {
		t.Fatalf("version Get() error = %v", err)
	}
	if got == nil || got.Version != 1 {
		t.Fatalf("per-op fallback version = %+v, want 1", got)
	}
}

func TestApplyRemoteOpsBatchFallsBackToPerOpWhenLookupFails(t *testing.T) {
	versionsRepo := &fakeHAEntityVersionRepo{items: map[string]*store.HAEntityVersion{}}
	opsRepo := &batchingOpsRepo{fakeHASyncOpRepo: &fakeHASyncOpRepo{}, versionsRepo: versionsRepo, lookupsFail: true}
	svc := &Service{nodeID: "hc-1", ops: opsRepo, versions: versionsRepo}
	op := newBatchTestOp("op-fallback-lookup", "l@example.com", 1, time.Now().UTC())
	if err := svc.ApplyRemoteOps(context.Background(), []*store.HASyncOp{op}); err != nil {
		t.Fatalf("ApplyRemoteOps() error = %v", err)
	}
	if opsRepo.bookkeepingCalls != 0 {
		t.Fatalf("batch bookkeeping calls = %d, want 0", opsRepo.bookkeepingCalls)
	}
	if len(opsRepo.remoteOps) != 1 {
		t.Fatalf("per-op fallback recorded remote ops = %d, want 1", len(opsRepo.remoteOps))
	}
	applied, err := opsRepo.HasApplied(context.Background(), op.OpID)
	if err != nil || !applied {
		t.Fatalf("per-op fallback applied = %v, err = %v, want true", applied, err)
	}
}
