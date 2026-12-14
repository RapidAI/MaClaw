package remote

import "testing"

// TestShellPromptStructureRule pins the tightened "命令已结束" judgement.
//
// The old rule accepted any line whose prefix contained "@" ":" or "~", so a
// remote command's own output ("build: 50%", "price: 100$") passed the check
// and the wait implementation read it as "the command finished". The
// structure rule only accepts prefixes that look like a real shell prompt.
func TestShellPromptStructureRule(t *testing.T) {
	accepted := []string{
		"root@server:~# ",
		"user@host:~/project$ ",
		"[root@host ~]# ",
		"user@host % ",
		"user@host ~/dir> ",
		"~$ ",
		"/root# ",
		"$ ",
		"# ",
		"% ",
	}
	for _, line := range accepted {
		if !looksLikeShellPrompt([]string{line}) {
			t.Errorf("a real prompt %q was rejected by the structure rule", line)
		}
	}

	rejected := []string{
		"build: 50%",
		"price: 100$",
		"progress: 42%",
		"price is 100$",
		"comment #",
		"</div>",
		">",
		"> ",
		"total 48",
	}
	for _, line := range rejected {
		if looksLikeShellPrompt([]string{line}) {
			t.Errorf("command output %q was accepted as a prompt", line)
		}
	}
}

// TestLooseShellPromptFallbackKeepsNonStandardPrompts documents the fallback
// used for sessions that never showed a structured prompt. The old judgement
// is kept there so a non-standard prompt ("sh:/tmp$") is not lost.
func TestLooseShellPromptFallbackKeepsNonStandardPrompts(t *testing.T) {
	if !looksLikeLooseShellPrompt([]string{"sh:/tmp$ "}) {
		t.Fatal("the loose fallback must still recognise a non-standard prompt")
	}
	if !looksLikeLooseShellPrompt([]string{"build: 50%"}) {
		t.Fatal("the loose fallback must keep the old behaviour it exists for")
	}
	if looksLikeLooseShellPrompt([]string{"total 48"}) {
		t.Fatal("plain output is not a prompt")
	}
}

// TestSessionPromptJudgementFollowsTheSessionShape checks that the session
// picks the structure rule once it has seen a structured prompt, and keeps the
// loose rule until then.
func TestSessionPromptJudgementFollowsTheSessionShape(t *testing.T) {
	s := &SSHManagedSession{}

	// No structured prompt seen yet: the non-standard prompt must survive.
	if !s.lineIsPrompt("sh:/tmp$ ") {
		t.Fatal("a non-standard prompt was lost in a session without a structured prompt")
	}

	s.mu.Lock()
	s.learnStructuredPromptLocked([]string{"Welcome to Ubuntu 22.04", "root@server:~# "})
	s.mu.Unlock()
	if !s.structuredPromptSeen {
		t.Fatal("the structured prompt in the login banner was not learned")
	}
	if s.lineIsPrompt("build: 50%") {
		t.Fatal("command output was accepted as a prompt after the session shape was learned")
	}
	if !s.lineIsPrompt("root@server:~# ") {
		t.Fatal("the session's own prompt was rejected")
	}
}

// TestSessionDoesNotLearnPromptShapeFromCommandOutput checks that a
// prompt-shaped line produced by a command is never taken for the session's
// own prompt shape.
func TestSessionDoesNotLearnPromptShapeFromCommandOutput(t *testing.T) {
	s := &SSHManagedSession{}
	s.markCommandWritten()

	s.mu.Lock()
	s.learnStructuredPromptLocked([]string{"root@server:~# "})
	s.mu.Unlock()
	if s.structuredPromptSeen {
		t.Fatal("a prompt-shaped command output was learned as the session prompt shape")
	}
	if !s.lineIsPrompt("sh:/tmp$ ") {
		t.Fatal("a session without a learned prompt shape must keep the loose fallback")
	}
}

// TestMarkCommandWrittenLearnsTheBufferedBannerPrompt checks the banner that
// arrived before the first command is still learned when the command is sent.
func TestMarkCommandWrittenLearnsTheBufferedBannerPrompt(t *testing.T) {
	s := &SSHManagedSession{PreviewLines: []string{"Welcome to Ubuntu 22.04", "root@server:~# "}}
	s.markCommandWritten()
	if !s.structuredPromptSeen {
		t.Fatal("the buffered banner prompt was not learned when the first command was written")
	}
	if s.lineIsPrompt("build: 50%") {
		t.Fatal("command output was accepted as a prompt")
	}
}

// TestCompletionSignalIgnoresLooseCommandOutput checks the completion signal
// end to end: command output that only looks like a prompt is not a completion,
// the real prompt is.
func TestCompletionSignalIgnoresLooseCommandOutput(t *testing.T) {
	s := &SSHManagedSession{PreviewLines: []string{"root@server:~# "}}
	s.mu.Lock()
	s.structuredPromptSeen = true
	s.PreviewLines = append(s.PreviewLines, "build: 50%", "price: 100$")
	s.mu.Unlock()

	if sig := s.completionSignalSince(1); sig.hasPrompt {
		t.Fatal("command output was read as a returned prompt")
	}

	s.mu.Lock()
	s.PreviewLines = append(s.PreviewLines, "root@server:~# ")
	s.mu.Unlock()
	if sig := s.completionSignalSince(1); !sig.hasPrompt {
		t.Fatal("the real prompt after the command was ignored")
	}
}

// TestCompletionSignalKeepsLooseRuleWithoutAStructuredPrompt documents the
// remaining gap: a session whose prompt was never seen structured keeps the
// old judgement, so its own output can still be read as a prompt.
func TestCompletionSignalKeepsLooseRuleWithoutAStructuredPrompt(t *testing.T) {
	s := &SSHManagedSession{PreviewLines: []string{"Welcome", "running", "build: 50%"}}
	if sig := s.completionSignalSince(1); !sig.hasPrompt {
		t.Fatal("a session without a learned prompt shape must keep the loose rule")
	}
}
