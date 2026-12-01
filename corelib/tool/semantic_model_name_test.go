package tool

import (
	"strings"
	"testing"
)

func TestSemanticModelFunctionNameIsStableAndIgnoresGrantTokens(t *testing.T) {
	if got := SemanticModelFunctionName("semantic_search_trusted_web"); got != "web_search" {
		t.Fatalf("search=%q", got)
	}
	if got := SemanticModelFunctionName("generate_pdf"); got != "generate_pdf" {
		t.Fatalf("pdf=%q", got)
	}
	if got := SemanticModelFunctionName("semantic_deliver_current_file"); got != "send_file" {
		t.Fatalf("deliver=%q", got)
	}
	if got := SemanticModelFunctionName("semantic_deliver_specified_target"); got != "send_to_im" {
		t.Fatalf("specified=%q", got)
	}
	if got := SemanticModelFunctionName("semantic_send_trusted_im"); got != "send_im_text" {
		t.Fatalf("message=%q", got)
	}
	if got := SemanticModelFunctionName("semantic_send_trusted_mailbox"); got != "mailbox_send" {
		t.Fatalf("mailbox send=%q", got)
	}
	if got := SemanticModelFunctionName("semantic_configure_trusted_mailbox"); got != "mailbox_configure" {
		t.Fatalf("configure model name=%q", got)
	}
	if got := SemanticModelFunctionName("semantic_delete_trusted_mailbox"); got != "mailbox_delete" {
		t.Fatalf("delete model name=%q", got)
	}
	if got := SemanticModelFunctionName("semantic_read_trusted_document"); got != "read_attachment" {
		t.Fatalf("document=%q", got)
	}
	if got := SemanticModelFunctionName("host_document_read_local"); got != "read_attachment" {
		t.Fatalf("host document=%q", got)
	}
	if got := RenderedSemanticFunctionName("semantic_read_trusted_document", "invoke_turn_a"); got != "read_attachment" {
		t.Fatalf("document render=%q", got)
	}
	if got := SemanticModelFunctionName("tts_render"); got != "tts_render" {
		t.Fatalf("speech render=%q", got)
	}
	if got := SemanticModelFunctionName("host_audio_render_speech"); got != "tts_render" {
		t.Fatalf("host speech render=%q", got)
	}
	if got := RenderedSemanticFunctionName("tts_render", "invoke_turn_a"); got != "tts_render" {
		t.Fatalf("speech token render=%q", got)
	}
	if got := SemanticModelFunctionName("tts_local"); got != "tts_local" {
		t.Fatalf("local speech=%q", got)
	}
	if got := SemanticModelFunctionName("host_audio_synthesize_local"); got != "tts_local" {
		t.Fatalf("host local speech=%q", got)
	}
	if got := RenderedSemanticFunctionName("tts_local", "invoke_turn_a"); got != "tts_local" {
		t.Fatalf("local speech token render=%q", got)
	}
	if got := SemanticModelFunctionName("semantic_render_trusted_live_data"); got != "semantic_render_trusted_live_data" {
		t.Fatalf("live chart=%q", got)
	}
	if got := RenderedSemanticFunctionName("semantic_render_trusted_live_data", "invoke_turn_a"); got != "semantic_render_trusted_live_data" {
		t.Fatalf("live chart token render=%q", got)
	}
	if got := SemanticModelFunctionName("semantic_schedule_dispatch"); got != "schedule_dispatch" {
		t.Fatalf("dispatch=%q", got)
	}
	if got := SemanticModelFunctionName("host_schedule_dispatch_channel"); got != "schedule_dispatch" {
		t.Fatalf("host dispatch=%q", got)
	}
	if got := RenderedSemanticFunctionName("semantic_schedule_dispatch", "invoke_turn_a"); got != "schedule_dispatch" {
		t.Fatalf("dispatch token render=%q", got)
	}
	sendA := RenderedSemanticFunctionName("semantic_send_trusted_mailbox", "invoke_turn_a")
	sendB := RenderedSemanticFunctionName("semantic_send_trusted_mailbox", "invoke_turn_b")
	if sendA != "mailbox_send" || sendB != "mailbox_send" {
		t.Fatalf("mailbox send tokens rendered %q and %q", sendA, sendB)
	}
	if got := RenderedSemanticFunctionName("mailbox_query", "invoke_token"); got != "mailbox_query" {
		t.Fatalf("mailbox query render=%q", got)
	}
	if got := SemanticModelFunctionName("mcp.acme.ping"); got != "" {
		t.Fatalf("dynamic adapters must not invent a prompt name: %q", got)
	}
	if got := RenderedSemanticFunctionName("semantic_search_trusted_web", "invoke_token"); got != "web_search" {
		t.Fatalf("search render=%q", got)
	}
	if got := RenderedSemanticFunctionName("mcp.acme.ping", "invoke_token"); got != "invoke_token" {
		t.Fatalf("dynamic render=%q", got)
	}
	installed := "installed-mcp:tengyun__post_work_log_add:dynamic_mcp_abc"
	if got := RenderedSemanticFunctionName(installed, "invoke_turn_a"); got != "tengyun__post_work_log_add" {
		t.Fatalf("installed mcp rendered as %q", got)
	}
	if got := RenderedSemanticFunctionName(installed, "invoke_turn_b"); got != "tengyun__post_work_log_add" {
		t.Fatalf("installed mcp name changed with the grant token: %q", got)
	}
	plugin := "installed-plugin:plugin__hello__echo:dynamic_plugin_abc"
	if got := RenderedSemanticFunctionName(plugin, "invoke_turn_a"); got != "plugin__hello__echo" {
		t.Fatalf("installed plugin rendered as %q", got)
	}
	if got := RenderedSemanticFunctionName(plugin, "invoke_turn_b"); got != "plugin__hello__echo" {
		t.Fatalf("installed plugin name changed with the grant token: %q", got)
	}
	if got := InstalledPluginModelFunctionName("hello", "echo"); got != "plugin__hello__echo" {
		t.Fatalf("installed plugin function = %q", got)
	}
	if got := InstalledMCPModelFunctionName("tengyun-mt0y9cwv", "post_work_log_add"); got != "tengyun-mt0y9cwv__post_work_log_add" {
		t.Fatalf("installed mcp function = %q", got)
	}
	if got := RenderedSemanticFunctionName("reviewed-prompt:web_search:dynamic_mcp_abc", "invoke_token"); got != "web_search" {
		t.Fatalf("reviewed search render=%q", got)
	}
	if got := RenderedSemanticFunctionName("reviewed-prompt:bash:dynamic_mcp_abc", "invoke_token"); got != "invoke_token" {
		t.Fatalf("unreviewed prompt render=%q", got)
	}
	if got := SemanticModelFunctionName("reviewed-prompt:web_search:bash"); got != "" {
		t.Fatalf("prompt prefix without a dynamic adapter=%q", got)
	}
	if got := RenderedSemanticFunctionName("host_information_search_web", "invoke_token"); got != "web_search" {
		t.Fatalf("srv search render=%q", got)
	}
	if got := RenderedSemanticFunctionName("host_document_generate_file", "invoke_token"); got != "generate_pdf" {
		t.Fatalf("srv pdf render=%q", got)
	}
	if got := RenderedSemanticFunctionName("host_visual_capture_desktop", "invoke_token"); got != "screenshot" {
		t.Fatalf("srv screenshot render=%q", got)
	}
}

func TestSemanticModelFunctionNamesShareOnlyAcrossHostCatalogs(t *testing.T) {
	byName := map[string][]string{}
	for adapter, name := range semanticModelFunctionNames {
		if name == "" {
			t.Fatalf("adapter %q mapped to empty name", adapter)
		}
		byName[name] = append(byName[name], adapter)
	}
	for name, adapters := range byName {
		if len(adapters) == 1 {
			continue
		}
		if len(adapters) != 2 {
			t.Fatalf("prompt name %q has %d adapters: %v", name, len(adapters), adapters)
		}
		gui, srv := false, false
		for _, adapter := range adapters {
			switch {
			case strings.HasPrefix(adapter, "semantic_"):
				gui = true
			case strings.HasPrefix(adapter, "host_"):
				srv = true
			}
		}
		if !gui || !srv {
			t.Fatalf("prompt name %q must pair a GUI semantic adapter with an srv host adapter, got %v", name, adapters)
		}
	}
	if SemanticModelFunctionName("semantic_send_trusted_im") == SemanticModelFunctionName("semantic_deliver_specified_target") {
		t.Fatal("text IM send and specified-target file delivery must not share a model name")
	}
	if SemanticModelFunctionName("host_information_search_web") != "web_search" {
		t.Fatal("srv web search must use the GUI prompt name")
	}
}
