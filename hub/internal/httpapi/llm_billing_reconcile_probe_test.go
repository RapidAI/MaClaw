package httpapi

import (
	"context"
	"errors"
	"testing"

	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

type reconcileProbeRepo struct {
	store.LLMServiceRegistryRepository
	sent        bool
	probeErr    error
	configLoads int
}

func (r *reconcileProbeRepo) HasSentBillingReservations(context.Context, string, string) (bool, error) {
	return r.sent, r.probeErr
}

func (r *reconcileProbeRepo) LoadLLMServiceRegistryConfig(context.Context, string, string) (*store.LLMServiceRegistryState, error) {
	r.configLoads++
	return &store.LLMServiceRegistryState{}, nil
}

func (r *reconcileProbeRepo) LoadLLMServiceRegistry(context.Context, string, string) (*store.LLMServiceRegistryState, error) {
	r.configLoads++
	return &store.LLMServiceRegistryState{}, nil
}

type reconcileProbeSystem struct {
	repo *reconcileProbeRepo
}

func (s *reconcileProbeSystem) Set(context.Context, string, string) error { return nil }

func (s *reconcileProbeSystem) Get(context.Context, string) (string, error) { return "", nil }

func (s *reconcileProbeSystem) LLMServiceRegistryRepository() store.LLMServiceRegistryRepository {
	return s.repo
}

func TestReconcileOfficialBillingReservationsSkipsLoadWithoutSentReservation(t *testing.T) {
	repo := &reconcileProbeRepo{}
	system := &reconcileProbeSystem{repo: repo}
	result, err := ReconcileSentOfficialBillingReservations(context.Background(), system)
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if result != (OfficialBillingReconciliationResult{}) {
		t.Fatalf("result = %+v, want zero when no sent reservation is pending", result)
	}
	if repo.configLoads != 0 {
		t.Fatalf("registry loaded %d times with no sent reservation, want 0", repo.configLoads)
	}
}

func TestReconcileOfficialBillingReservationsLoadsWhenProbeReportsPending(t *testing.T) {
	repo := &reconcileProbeRepo{sent: true}
	system := &reconcileProbeSystem{repo: repo}
	result, err := ReconcileSentOfficialBillingReservations(context.Background(), system)
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if result != (OfficialBillingReconciliationResult{}) {
		t.Fatalf("result = %+v, want zero for an empty registry", result)
	}
	if repo.configLoads == 0 {
		t.Fatal("registry was not loaded although the probe reported a pending sent reservation")
	}
}

func TestReconcileOfficialBillingReservationsFallsBackWhenProbeFails(t *testing.T) {
	repo := &reconcileProbeRepo{probeErr: errors.New("probe unavailable")}
	system := &reconcileProbeSystem{repo: repo}
	result, err := ReconcileSentOfficialBillingReservations(context.Background(), system)
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if result != (OfficialBillingReconciliationResult{}) {
		t.Fatalf("result = %+v, want zero for an empty registry", result)
	}
	if repo.configLoads == 0 {
		t.Fatal("registry was not loaded after a probe error; recovery would be skipped")
	}
}
