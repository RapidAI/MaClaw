package main

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

func startupPortClaimConfig(dataRoot string) agentservice.Config {
	return agentservice.Config{
		DataRoot:         dataRoot,
		TokenSecret:      "maclaw-token-secret-0123456789",
		TokenTTL:         time.Hour,
		CredentialPepper: "maclaw-pepper-0123456789",
		StoreBackend:     "sqlite",
	}
}

// A second maclawsrv on the same host used to open the shared stores
// first: agentservice.NewService reconciles the runs a previous process left
// behind, so the second instance marked the live instance's in-flight runs as
// orphans and took their one-shot restart-resume claim before it died on
// "bind: address already in use" (2026-12-04: 430 restarts, every task lost
// with "interrupted by restart"). The port is claimed first, so a process
// that cannot serve never opens the store.
func TestStartupPortClaimFailsWhenThePortIsTaken(t *testing.T) {
	live, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer live.Close()
	addr := live.Addr().String()

	listener, err := bindServicePort(addr)
	if err == nil {
		_ = listener.Close()
		t.Fatalf("a second instance on %s should not be able to bind", addr)
	}
	if listener != nil {
		t.Fatalf("a failed bind must not hand back a listener")
	}
	if !strings.Contains(err.Error(), "listen on "+addr) {
		t.Fatalf("the error should name the address it could not bind: %v", err)
	}
}

func TestStartupPortClaimOpensTheStoreWithAnOwnedPort(t *testing.T) {
	dataRoot := t.TempDir()
	listener, err := bindServicePort("127.0.0.1:0")
	if err != nil {
		t.Fatalf("bind: %v", err)
	}
	svc, err := createServiceOnListener(startupPortClaimConfig(dataRoot), &agentservice.CoreAgentExecutor{}, listener)
	if err != nil {
		t.Fatalf("create service: %v", err)
	}
	defer svc.Close()
	if _, statErr := os.Stat(filepath.Join(dataRoot, "state", "service.db")); statErr != nil {
		t.Fatalf("the service should own a store under the data root: %v", statErr)
	}
}

// The ordering is the contract and it lives in runServer: the port is
// claimed before the agent service (and therefore the run store) exists. A
// run-time test cannot reach that order without starting the whole host, so
// the source order is pinned here.
func TestStartupPortClaimPrecedesTheAgentService(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(src)
	claim := strings.Index(text, "listener, err := bindServicePort(addr)")
	create := strings.Index(text, "createServiceOnListener(agentservice.Config{")
	if claim < 0 || create < 0 {
		t.Fatalf("startup seams not found: claim=%d create=%d", claim, create)
	}
	if claim > create {
		t.Fatalf("the port must be claimed before the agent service is created (claim=%d create=%d)", claim, create)
	}
}
