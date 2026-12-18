package guiapp

import (
	"fmt"
	"testing"
)

func TestSkillAutoSummaryProcessedSessionsStayBounded(t *testing.T) {
	p := &SkillAutoSummaryPipeline{}
	p.mu.Lock()
	for i := 0; i < maxProcessedAutoSummarySessions+20; i++ {
		p.rememberProcessedLocked(fmt.Sprintf("owner|session-%d", i))
	}
	kept := len(p.processed)
	p.mu.Unlock()
	if kept > maxProcessedAutoSummarySessions {
		t.Fatalf("processed sessions = %d, want <= %d", kept, maxProcessedAutoSummarySessions)
	}
}
