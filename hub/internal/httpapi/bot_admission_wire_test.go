package httpapi

import (
	"net/http"
	"testing"

	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
)

func TestBotAdmissionWireResponsePreservesAskUserFields(t *testing.T) {
	adm := botmgmt.BotAdmission{
		Accepted: true,
		Settled:  true,
		Kind:     "ask",
		Ack:      "这条消息是在回复哪一项？",
		Reply: botmgmt.Reply{
			Text:               "这条消息是在回复哪一项？",
			AskUserQuestion:    "这条消息是在回复哪一项？",
			AskUserInputType:   "choice",
			AskUserSecretName:  "PAYMENT_PASSWORD_JD_COM",
			AskUserOptionsJSON: `["选项A","选项B"]`,
		},
	}
	status, body := botAdmissionWireResponse(adm)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	if body["ask_user_question"] != "这条消息是在回复哪一项？" {
		t.Fatalf("ask_user_question = %v", body["ask_user_question"])
	}
	if body["ask_user_input_type"] != "choice" {
		t.Fatalf("ask_user_input_type = %v", body["ask_user_input_type"])
	}
	if body["ask_user_secret_name"] != "PAYMENT_PASSWORD_JD_COM" {
		t.Fatalf("ask_user_secret_name = %v", body["ask_user_secret_name"])
	}
	if body["ask_user_options_json"] != `["选项A","选项B"]` {
		t.Fatalf("ask_user_options_json = %v", body["ask_user_options_json"])
	}
}
