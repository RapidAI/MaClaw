package guiapp

import (
	"strings"
	"testing"
)

func TestStartRemoteSessionForProjectRefusesExternalProgrammingTools(t *testing.T) {
	app := &App{}
	_, err := app.StartRemoteSessionForProject(RemoteStartSessionRequest{
		Tool:            "claude",
		ProjectID:       "p1",
		ResumeSessionID: "resume-123",
	})
	if err == nil || !strings.Contains(err.Error(), "external programming tools are disabled") {
		t.Fatalf("StartRemoteSessionForProject error = %v", err)
	}
}
