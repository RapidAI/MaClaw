package im

import (
	"context"
	"errors"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agent"
)

type notifyTestPlugin struct {
	name     string
	bindings map[string]map[string]string
	sentUIDs []string
	fileUIDs []string
	sendErr  error
	fileErr  error
}

func (p *notifyTestPlugin) Name() string                         { return p.name }
func (p *notifyTestPlugin) ReceiveMessage(func(IncomingMessage)) {}
func (p *notifyTestPlugin) SendText(_ context.Context, target UserTarget, _ string) error {
	if p.sendErr != nil {
		return p.sendErr
	}
	p.sentUIDs = append(p.sentUIDs, target.PlatformUID)
	return nil
}
func (p *notifyTestPlugin) SendCard(context.Context, UserTarget, OutgoingMessage) error { return nil }
func (p *notifyTestPlugin) SendImage(context.Context, UserTarget, string, string) error { return nil }

func (p *notifyTestPlugin) SendFile(_ context.Context, target UserTarget, _, _, _ string) error {
	p.fileUIDs = append(p.fileUIDs, target.PlatformUID)
	return p.fileErr
}

func TestTargetedFileFailureDoesNotSendMisleadingCaption(t *testing.T) {
	plugin := &notifyTestPlugin{name: "feishu", fileErr: errors.New("upload failed")}
	adapter := NewAdapter(NewMessageRouter(nil), nil)
	if err := adapter.RegisterPlugin(plugin); err != nil {
		t.Fatal(err)
	}
	sender := NewProactiveSender(NewNotifyBroadcaster(adapter, nil), nil)
	err := sender.SendProactiveFileToTarget(context.Background(), "tenant_default", "u", agent.IMFileDeliveryTarget{
		Channel: "feishu", GroupID: "chat-9",
	}, "ZGF0YQ==", "report.pdf", "application/pdf", "报告已发送")
	if err == nil {
		t.Fatal("expected file upload error")
	}
	if len(plugin.sentUIDs) != 0 {
		t.Fatalf("caption must not be sent before failed media: %v", plugin.sentUIDs)
	}
}
func (p *notifyTestPlugin) ResolveUser(context.Context, string) (string, error) { return "", nil }
func (p *notifyTestPlugin) Capabilities() CapabilityDeclaration {
	return CapabilityDeclaration{SupportsFile: true}
}
func (p *notifyTestPlugin) Start(context.Context) error { return nil }
func (p *notifyTestPlugin) Stop(context.Context) error  { return nil }

func (p *notifyTestPlugin) LookupByEmail(email string) string {
	return p.LookupByTenantEmail("tenant_default", email)
}

func (p *notifyTestPlugin) LookupByTenantEmail(tenantID, email string) string {
	if p.bindings == nil || p.bindings[tenantID] == nil {
		return ""
	}
	return p.bindings[tenantID][email]
}

type notifyTestUsers struct {
	tenantID string
	email    string
}

func (u notifyTestUsers) GetEmail(_ context.Context, tenantID, _ string) (string, error) {
	if tenantID != u.tenantID {
		return "", context.Canceled
	}
	return u.email, nil
}

func TestNotifyBroadcasterUsesTenantScopedBinding(t *testing.T) {
	plugin := &notifyTestPlugin{name: "feishu", bindings: map[string]map[string]string{
		"tenant_a": {"same@example.com": "uid-a"},
		"tenant_b": {"same@example.com": "uid-b"},
	}}
	adapter := NewAdapter(NewMessageRouter(nil), nil)
	if err := adapter.RegisterPlugin(plugin); err != nil {
		t.Fatalf("RegisterPlugin: %v", err)
	}

	b := NewNotifyBroadcaster(adapter, nil)
	b.BroadcastTextForTenant(context.Background(), "tenant_b", "same@example.com", "subject", "body")

	if len(plugin.sentUIDs) != 1 || plugin.sentUIDs[0] != "uid-b" {
		t.Fatalf("expected tenant_b uid only, got %#v", plugin.sentUIDs)
	}
}

func TestProactiveSenderUsesTenantScopedBinding(t *testing.T) {
	plugin := &notifyTestPlugin{name: "feishu", bindings: map[string]map[string]string{
		"tenant_a": {"same@example.com": "uid-a"},
		"tenant_b": {"same@example.com": "uid-b"},
	}}
	adapter := NewAdapter(NewMessageRouter(nil), nil)
	if err := adapter.RegisterPlugin(plugin); err != nil {
		t.Fatalf("RegisterPlugin: %v", err)
	}
	sender := NewProactiveSender(NewNotifyBroadcaster(adapter, nil), notifyTestUsers{tenantID: "tenant_a", email: "same@example.com"})

	if err := sender.SendProactiveMessage(context.Background(), "tenant_a", "user-1", "hello"); err != nil {
		t.Fatalf("SendProactiveMessage: %v", err)
	}
	if len(plugin.sentUIDs) != 1 || plugin.sentUIDs[0] != "uid-a" {
		t.Fatalf("expected tenant_a uid only, got %#v", plugin.sentUIDs)
	}
}

type notifyTestMailer struct {
	bodies []string
}

func (m *notifyTestMailer) Send(_ context.Context, _ []string, _, body string) error {
	m.bodies = append(m.bodies, body)
	return nil
}

func TestMultiDeviceGuideNeverFallsBackToEmail(t *testing.T) {
	plugin := &notifyTestPlugin{name: "feishu"}
	adapter := NewAdapter(NewMessageRouter(nil), nil)
	if err := adapter.RegisterPlugin(plugin); err != nil {
		t.Fatalf("RegisterPlugin: %v", err)
	}
	mailer := &notifyTestMailer{}
	sender := NewProactiveSender(NewNotifyBroadcaster(adapter, mailer), notifyTestUsers{tenantID: "tenant_default", email: "user@example.com"})

	guide := "You now have 2 devices online: Alpha, Bravo"
	if err := sender.SendProactiveMessageToActiveIM(context.Background(), "tenant_default", "user-1", guide); err != nil {
		t.Fatalf("SendProactiveMessageToActiveIM: %v", err)
	}
	if len(plugin.sentUIDs) != 0 {
		t.Fatalf("unbound user must not receive the guide on IM: %v", plugin.sentUIDs)
	}
	if len(mailer.bodies) != 0 {
		t.Fatalf("multi-device login guide must not fall back to email, got %#v", mailer.bodies)
	}
}

func TestMultiDeviceGuideUsesBoundIMChannel(t *testing.T) {
	plugin := &notifyTestPlugin{name: "feishu", bindings: map[string]map[string]string{
		"tenant_a": {"user@example.com": "uid-a"},
	}}
	adapter := NewAdapter(NewMessageRouter(nil), nil)
	if err := adapter.RegisterPlugin(plugin); err != nil {
		t.Fatalf("RegisterPlugin: %v", err)
	}
	mailer := &notifyTestMailer{}
	sender := NewProactiveSender(NewNotifyBroadcaster(adapter, mailer), notifyTestUsers{tenantID: "tenant_a", email: "user@example.com"})

	if err := sender.SendProactiveMessageToActiveIM(context.Background(), "tenant_a", "user-1", "guide"); err != nil {
		t.Fatalf("SendProactiveMessageToActiveIM: %v", err)
	}
	if len(plugin.sentUIDs) != 1 || plugin.sentUIDs[0] != "uid-a" {
		t.Fatalf("expected bound IM delivery, got %#v", plugin.sentUIDs)
	}
	if len(mailer.bodies) != 0 {
		t.Fatalf("guide with a bound IM channel must not email, got %#v", mailer.bodies)
	}
}

type notifyTestActiveProvider struct {
	platformName string
	platformUID  string
	ok           bool
}

func (p notifyTestActiveProvider) GetActiveUser(string) (string, string, bool) {
	return p.platformName, p.platformUID, p.ok
}

func TestMultiDeviceGuidePrefersActiveIMPlatform(t *testing.T) {
	plugin := &notifyTestPlugin{name: "feishu"}
	adapter := NewAdapter(NewMessageRouter(nil), nil)
	if err := adapter.RegisterPlugin(plugin); err != nil {
		t.Fatalf("RegisterPlugin: %v", err)
	}
	mailer := &notifyTestMailer{}
	broadcaster := NewNotifyBroadcaster(adapter, mailer)
	broadcaster.SetActiveUserProvider(notifyTestActiveProvider{platformName: "feishu", platformUID: "uid-active", ok: true})
	sender := NewProactiveSender(broadcaster, notifyTestUsers{tenantID: "tenant_default", email: "user@example.com"})

	if err := sender.SendProactiveMessageToActiveIM(context.Background(), "tenant_default", "user-1", "guide"); err != nil {
		t.Fatalf("SendProactiveMessageToActiveIM: %v", err)
	}
	if len(plugin.sentUIDs) != 1 || plugin.sentUIDs[0] != "uid-active" {
		t.Fatalf("expected active platform delivery, got %#v", plugin.sentUIDs)
	}
	if len(mailer.bodies) != 0 {
		t.Fatalf("guide on an active IM platform must not email, got %#v", mailer.bodies)
	}
}

func TestProactiveMessageStillFallsBackToEmail(t *testing.T) {
	plugin := &notifyTestPlugin{name: "feishu"}
	adapter := NewAdapter(NewMessageRouter(nil), nil)
	if err := adapter.RegisterPlugin(plugin); err != nil {
		t.Fatalf("RegisterPlugin: %v", err)
	}
	mailer := &notifyTestMailer{}
	sender := NewProactiveSender(NewNotifyBroadcaster(adapter, mailer), notifyTestUsers{tenantID: "tenant_default", email: "user@example.com"})

	if err := sender.SendProactiveMessage(context.Background(), "tenant_default", "user-1", "任务完成"); err != nil {
		t.Fatalf("SendProactiveMessage: %v", err)
	}
	if len(plugin.sentUIDs) != 0 {
		t.Fatalf("unbound user must not receive an IM message: %v", plugin.sentUIDs)
	}
	if len(mailer.bodies) != 1 || mailer.bodies[0] != "任务完成" {
		t.Fatalf("task results keep the email fallback, got %#v", mailer.bodies)
	}
}

func TestProactiveMessageFallsBackToEmailWhenIMSendFails(t *testing.T) {
	plugin := &notifyTestPlugin{name: "feishu", sendErr: errors.New("im down")}
	adapter := NewAdapter(NewMessageRouter(nil), nil)
	if err := adapter.RegisterPlugin(plugin); err != nil {
		t.Fatalf("RegisterPlugin: %v", err)
	}
	mailer := &notifyTestMailer{}
	sender := NewProactiveSender(NewNotifyBroadcaster(adapter, mailer), notifyTestUsers{tenantID: "tenant_default", email: "user@example.com"})

	if err := sender.SendProactiveMessage(context.Background(), "tenant_default", "user-1", "任务完成"); err != nil {
		t.Fatalf("SendProactiveMessage: %v", err)
	}
	if len(mailer.bodies) != 1 || mailer.bodies[0] != "任务完成" {
		t.Fatalf("failed IM delivery must fall back to email for task results, got %#v", mailer.bodies)
	}
}

func TestMultiDeviceGuideDoesNotEmailWhenIMSendFails(t *testing.T) {
	plugin := &notifyTestPlugin{name: "feishu", bindings: map[string]map[string]string{
		"tenant_default": {"user@example.com": "uid-a"},
	}, sendErr: errors.New("im down")}
	adapter := NewAdapter(NewMessageRouter(nil), nil)
	if err := adapter.RegisterPlugin(plugin); err != nil {
		t.Fatalf("RegisterPlugin: %v", err)
	}
	mailer := &notifyTestMailer{}
	sender := NewProactiveSender(NewNotifyBroadcaster(adapter, mailer), notifyTestUsers{tenantID: "tenant_default", email: "user@example.com"})

	if err := sender.SendProactiveMessageToActiveIM(context.Background(), "tenant_default", "user-1", "guide"); err != nil {
		t.Fatalf("SendProactiveMessageToActiveIM: %v", err)
	}
	if len(plugin.sentUIDs) != 0 {
		t.Fatalf("failed send must not be recorded as delivered: %v", plugin.sentUIDs)
	}
	if len(mailer.bodies) != 0 {
		t.Fatalf("login guide must stay silent when IM delivery fails, got %#v", mailer.bodies)
	}
}

func TestProactiveSenderTargetsOneFileConversation(t *testing.T) {
	feishu := &notifyTestPlugin{name: "feishu"}
	qq := &notifyTestPlugin{name: "qqbot"}
	adapter := NewAdapter(NewMessageRouter(nil), nil)
	if err := adapter.RegisterPlugin(feishu); err != nil {
		t.Fatal(err)
	}
	if err := adapter.RegisterPlugin(qq); err != nil {
		t.Fatal(err)
	}
	sender := NewProactiveSender(NewNotifyBroadcaster(adapter, nil), nil)
	err := sender.SendProactiveFileToTarget(context.Background(), "tenant_default", "u", agent.IMFileDeliveryTarget{
		Channel: "feishu", GroupID: "chat-9",
	}, "ZGF0YQ==", "report.pdf", "application/pdf", "")
	if err != nil {
		t.Fatalf("SendProactiveFileToTarget: %v", err)
	}
	if len(feishu.fileUIDs) != 1 || feishu.fileUIDs[0] != "chat-9" {
		t.Fatalf("feishu targets=%v", feishu.fileUIDs)
	}
	if len(qq.fileUIDs) != 0 {
		t.Fatalf("qq must not receive targeted file: %v", qq.fileUIDs)
	}
}
