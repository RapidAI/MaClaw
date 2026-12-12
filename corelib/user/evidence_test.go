package user

import (
	"fmt"
	"testing"
	"time"
)

func TestNewCollector(t *testing.T) {
	m := newTestModel(t)
	c := NewCollector(m)
	if c == nil {
		t.Fatal("NewCollector returned nil")
	}
	if c.model != m {
		t.Error("collector model not set correctly")
	}
	if len(c.batchQueue) != 0 {
		t.Error("expected empty batch queue")
	}
	if len(c.sessionValues) != 0 {
		t.Error("expected empty session values")
	}
}

func TestAnalyze_ProgrammingLanguage(t *testing.T) {
	m := newTestModel(t)
	c := NewCollector(m)

	c.Analyze("I've been writing a lot of Python lately")

	p := m.GetProfile()
	if p.PreferredLanguages.Value != "Python" {
		t.Errorf("expected 'Python', got %q", p.PreferredLanguages.Value)
	}
	if p.PreferredLanguages.Confidence != 0.5 {
		t.Errorf("expected confidence 0.5, got %f", p.PreferredLanguages.Confidence)
	}
}

func TestAnalyze_GoLanguage(t *testing.T) {
	m := newTestModel(t)
	c := NewCollector(m)

	c.Analyze("This is a golang project")

	p := m.GetProfile()
	if p.PreferredLanguages.Value != "Go" {
		t.Errorf("expected 'Go', got %q", p.PreferredLanguages.Value)
	}
}

func TestAnalyze_ToolPreference(t *testing.T) {
	m := newTestModel(t)
	c := NewCollector(m)

	c.Analyze("I use vim for all my editing")

	p := m.GetProfile()
	if p.ToolPreferences.Value != "Vim" {
		t.Errorf("expected 'Vim', got %q", p.ToolPreferences.Value)
	}
}

func TestAnalyze_ExpertiseLevel(t *testing.T) {
	m := newTestModel(t)
	c := NewCollector(m)

	c.Analyze("I'm a senior developer with 10 years experience")

	p := m.GetProfile()
	if p.TechnicalLevel.Value != "senior" {
		t.Errorf("expected 'senior', got %q", p.TechnicalLevel.Value)
	}
}

func TestAnalyze_BeginnerLevel(t *testing.T) {
	m := newTestModel(t)
	c := NewCollector(m)

	c.Analyze("I'm a beginner programmer just starting out")

	p := m.GetProfile()
	if p.TechnicalLevel.Value != "beginner" {
		t.Errorf("expected 'beginner', got %q", p.TechnicalLevel.Value)
	}
}

func TestAnalyze_EmptyMessage(t *testing.T) {
	m := newTestModel(t)
	c := NewCollector(m)

	c.Analyze("")
	c.Analyze("   ")

	p := m.GetProfile()
	if p.PreferredLanguages.Value != "" {
		t.Error("expected no updates for empty messages")
	}
}

func TestAnalyze_MultiValueDimensionAccumulates(t *testing.T) {
	m := newTestModel(t)
	c := NewCollector(m)

	// First update should succeed
	c.Analyze("I love Python")
	p := m.GetProfile()
	if p.PreferredLanguages.Value != "Python" {
		t.Fatalf("expected 'Python', got %q", p.PreferredLanguages.Value)
	}

	// 多值维度：第二个取值是补充不是矛盾 —— 两个都在（§12.2）
	c.Analyze("Actually I prefer JavaScript")
	p = m.GetProfile()
	if !dimensionContainsValue(p.PreferredLanguages, "Python") || !dimensionContainsValue(p.PreferredLanguages, "JavaScript") {
		t.Errorf("expected both Python and JavaScript, got %#v", p.PreferredLanguages.Values)
	}
}

func TestAnalyze_DifferentDimensionsNotRateLimited(t *testing.T) {
	m := newTestModel(t)
	c := NewCollector(m)

	c.Analyze("I use Python and vim")

	p := m.GetProfile()
	if p.PreferredLanguages.Value != "Python" {
		t.Errorf("expected 'Python', got %q", p.PreferredLanguages.Value)
	}
	if p.ToolPreferences.Value != "Vim" {
		t.Errorf("expected 'Vim', got %q", p.ToolPreferences.Value)
	}
}

func TestAnalyze_AmbiguousSignalQueued(t *testing.T) {
	m := newTestModel(t)
	c := NewCollector(m)

	c.Analyze("I prefer to work with microservices architecture")

	c.mu.Lock()
	queueLen := len(c.batchQueue)
	c.mu.Unlock()

	if queueLen != 1 {
		t.Errorf("expected 1 queued observation, got %d", queueLen)
	}
}

func TestFlushBatch_EmptyQueue(t *testing.T) {
	m := newTestModel(t)
	c := NewCollector(m)

	_, err := c.FlushBatch(func(s string) (string, error) {
		t.Error("summarize should not be called for empty queue")
		return "", nil
	})
	if err != nil {
		t.Errorf("expected nil error, got %v", err)
	}
}

func TestFlushBatch_ProcessesQueue(t *testing.T) {
	m := newTestModel(t)
	c := NewCollector(m)

	// Queue some observations
	c.mu.Lock()
	c.batchQueue = append(c.batchQueue, pendingObservation{
		Message:   "I prefer functional programming patterns",
		Timestamp: time.Now(),
	})
	c.batchQueue = append(c.batchQueue, pendingObservation{
		Message:   "My workflow involves TDD",
		Timestamp: time.Now(),
	})
	c.mu.Unlock()

	called := false
	_, err := c.FlushBatch(func(text string) (string, error) {
		called = true
		if text == "" {
			t.Error("expected non-empty text")
		}
		// Return structured updates
		return "work_patterns:TDD practitioner", nil
	})

	if err != nil {
		t.Fatalf("FlushBatch error: %v", err)
	}
	if !called {
		t.Error("summarize callback was not called")
	}

	p := m.GetProfile()
	if p.WorkPatterns.Value != "TDD practitioner" {
		t.Errorf("expected 'TDD practitioner', got %q", p.WorkPatterns.Value)
	}

	// Queue should be cleared
	c.mu.Lock()
	if len(c.batchQueue) != 0 {
		t.Error("expected empty queue after flush")
	}
	c.mu.Unlock()
}

func TestFlushBatch_SummarizeError(t *testing.T) {
	m := newTestModel(t)
	c := NewCollector(m)

	c.mu.Lock()
	c.batchQueue = append(c.batchQueue, pendingObservation{
		Message:   "some observation",
		Timestamp: time.Now(),
	})
	c.mu.Unlock()

	_, err := c.FlushBatch(func(s string) (string, error) {
		return "", fmt.Errorf("LLM timeout")
	})

	if err == nil {
		t.Error("expected error from FlushBatch")
	}

	// 队列要留着那一批：抽取失败不该把用户说过的话弄丢
	// （§18.3：预算只降级质量，不降级可用性）。以前这里是「失败即丢弃」。
	c.mu.Lock()
	if len(c.batchQueue) != 1 {
		t.Errorf("expected the observation to survive a failed flush, got %d queued", len(c.batchQueue))
	}
	c.mu.Unlock()
}

func TestFlushBatch_MultiValueDimensionAccumulates(t *testing.T) {
	m := newTestModel(t)
	c := NewCollector(m)

	// First, do a direct update to preferred_languages
	c.Analyze("I use Python")

	// Now queue an observation and flush with a result that adds another value
	c.mu.Lock()
	c.batchQueue = append(c.batchQueue, pendingObservation{
		Message:   "some observation",
		Timestamp: time.Now(),
	})
	c.mu.Unlock()

	c.FlushBatch(func(s string) (string, error) {
		return "preferred_languages:JavaScript", nil
	})

	// 多值维度：LLM 补的取值与已有取值并存（§12.2）
	p := m.GetProfile()
	if !dimensionContainsValue(p.PreferredLanguages, "Python") || !dimensionContainsValue(p.PreferredLanguages, "JavaScript") {
		t.Errorf("expected both Python and JavaScript, got %#v", p.PreferredLanguages.Values)
	}
}

func TestResetSession(t *testing.T) {
	m := newTestModel(t)
	c := NewCollector(m)

	// Do an update
	c.Analyze("I use Python")
	p := m.GetProfile()
	if p.PreferredLanguages.Value != "Python" {
		t.Fatal("setup failed")
	}

	// Queue something
	c.mu.Lock()
	c.batchQueue = append(c.batchQueue, pendingObservation{Message: "test", Timestamp: time.Now()})
	c.mu.Unlock()

	// Reset session
	c.ResetSession()

	// Verify counts are cleared
	c.mu.Lock()
	if len(c.sessionValues) != 0 {
		t.Error("expected empty session values after reset")
	}
	// 批量队列留着：那些是用户说过的话（偏好），不是会话状态 ——
	// 会话结束不该把它们扔掉（抽取失败时尤其不能扔）。
	if len(c.batchQueue) != 1 {
		t.Errorf("expected the queued observation to survive the reset, got %d queued", len(c.batchQueue))
	}
	c.mu.Unlock()

	// Now we should be able to update the same dimension again
	c.Analyze("Actually I prefer JavaScript")
	p = m.GetProfile()
	if !dimensionContainsValue(p.PreferredLanguages, "JavaScript") {
		t.Errorf("expected 'JavaScript' after session reset, got %#v", p.PreferredLanguages.Values)
	}
}

func TestAnalyze_NoMatchNoUpdate(t *testing.T) {
	m := newTestModel(t)
	c := NewCollector(m)

	c.Analyze("Hello, how are you today?")

	p := m.GetProfile()
	if p.PreferredLanguages.Value != "" {
		t.Error("expected no language update")
	}
	if p.ToolPreferences.Value != "" {
		t.Error("expected no tool update")
	}
	if p.TechnicalLevel.Value != "" {
		t.Error("expected no expertise update")
	}
}

func TestAnalyze_Docker(t *testing.T) {
	m := newTestModel(t)
	c := NewCollector(m)

	c.Analyze("I deploy everything with docker and kubernetes")

	p := m.GetProfile()
	if p.ToolPreferences.Value != "Docker" {
		t.Errorf("expected 'Docker', got %q", p.ToolPreferences.Value)
	}
}

func TestAnalyze_VSCode(t *testing.T) {
	m := newTestModel(t)
	c := NewCollector(m)

	c.Analyze("I use vscode as my primary editor")

	p := m.GetProfile()
	if p.ToolPreferences.Value != "VS Code" {
		t.Errorf("expected 'VS Code', got %q", p.ToolPreferences.Value)
	}
}
