package agentservice

import (
	"strings"
	"testing"
	"time"
)

func TestUnverifiedReminderIncludesLatestResultExcerpt(t *testing.T) {
	svc, store, p, inst, sess := setupCommitmentVerificationService(t, &verificationTestExecutor{})
	defer svc.Close()

	// Seed an assistant message with the actual result (download links).
	const resultText = "v1.0.1 四个平台的包都已经构建完成，下载链接如下：\n- Android APK: https://github.com/example/app/actions/runs/1/artifacts/2"
	if err := store.SaveMessage(Message{
		ID:         "msg_result_1",
		SessionID:  sess.ID,
		TenantID:   p.TenantID,
		UserID:     p.UserID,
		InstanceID: inst.ID,
		Role:       MessageRoleAssistant,
		Content:    resultText,
		Metadata:   map[string]string{"send_to_user": resultText},
		CreatedAt:  time.Now().UTC().Add(-24 * time.Hour),
	}); err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}

	c := Commitment{
		ID:              "commitment_unverified_reminder_test",
		TenantID:        p.TenantID,
		UserID:          p.UserID,
		BotID:           inst.ID,
		SessionID:       sess.ID,
		Title:           "钻石迷情 v1.0.1 安装包下载链接",
		OriginalRequest: "钻石迷情 v1.0.1 安装包下载链接",
		Status:          CommitmentStatusWaiting,
		WaitReason:      CommitmentWaitUserInput,
	}
	c.OpenQuestion = commitmentActionablePromptForOutcome(c, TaskOutcomeUnverified)
	if !isHostOutcomeResultPrompt(c, c.OpenQuestion) {
		t.Fatalf("expected isHostOutcomeResultPrompt=true for %q", c.OpenQuestion)
	}

	excerpt := svc.latestCommitmentResultExcerpt(c, c.OpenQuestion)
	if !strings.Contains(excerpt, "https://github.com/example/app/actions/runs/1/artifacts/2") {
		t.Fatalf("expected latestCommitmentResultExcerpt to include download link, got %q", excerpt)
	}

	// Verify that a previously appended enriched reminder message (even without
	// reminder metadata) is skipped so repeated reminders never nest prefixes.
	if err := store.SaveMessage(Message{
		ID:         "msg_reminder_1",
		SessionID:  sess.ID,
		TenantID:   p.TenantID,
		UserID:     p.UserID,
		InstanceID: inst.ID,
		Role:       MessageRoleAssistant,
		Content:    commitmentResultExcerptPrefix + excerpt + "\n\n" + c.OpenQuestion,
		CreatedAt:  time.Now().UTC(),
	}); err != nil {
		t.Fatalf("SaveMessage reminder: %v", err)
	}
	excerpt2 := svc.latestCommitmentResultExcerpt(c, c.OpenQuestion)
	if excerpt2 != excerpt {
		t.Fatalf("expected enriched reminder message to be skipped, got %q want %q", excerpt2, excerpt)
	}
}
