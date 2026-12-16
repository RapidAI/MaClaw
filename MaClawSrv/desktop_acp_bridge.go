package main

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/MaClawSrv/relayservice"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/localrelay"
)

// desktopACPBridgeFromEnv returns the local-bridge ACP dialer for this
// server. The cloud bot (CoreAgentExecutor) calls it when its ACP transport
// is "localrelay": the grant is minted through Hub with this server's
// desktop credential, and the stream reaches the local ACP host on the
// person's computer through their MaClaw GUI.
func desktopACPBridgeFromEnv() agentservice.ACPBridge {
	return desktopACPBridgeDial
}

func desktopACPBridgeDial(ctx context.Context, req agentservice.ACPBridgeRequest) (net.Conn, error) {
	client := desktopHubClientFromEnv()
	if client == nil {
		return nil, &localrelay.Err{
			Code:    localrelay.CodeFailed,
			Message: "this server is not connected to Hub, so the person's computer cannot be reached through the local bridge",
		}
	}
	tenant := strings.TrimSpace(req.TenantID)
	user := strings.TrimSpace(req.UserID)
	instanceID := strings.TrimSpace(req.InstanceID)
	if tenant == "" || user == "" || instanceID == "" {
		return nil, &localrelay.Err{
			Code:    localrelay.CodeFailed,
			Message: "this turn is not bound to a Hub person, so the local bridge cannot reach the person's computer",
		}
	}
	body := map[string]any{
		"tenant_id":   tenant,
		"user_id":     user,
		"instance_id": instanceID,
		"run_id":      strings.TrimSpace(req.RunID),
	}
	if machine := strings.TrimSpace(req.Machine); machine != "" {
		body["machine"] = machine
	}
	target := strings.ToLower(strings.TrimSpace(req.Target))
	if target == "" {
		target = localrelay.ACPTargetDefault
	}
	body["target"] = target
	mint := func(mctx context.Context) (localrelay.Reply, error) {
		reply, err := relayservice.PostHub(mctx, relayservice.PostOptions{
			BaseURL: client.baseURL,
			Token:   client.token,
			// The person may be asked on their computer before the grant is
			// minted; the desktop approval prompt waits up to 10 minutes.
			Timeout: 12 * time.Minute,
		}, "", "acp_grant", body)
		if err != nil {
			return localrelay.Reply{}, err
		}
		if !reply.OK {
			msg := strings.TrimSpace(reply.Error)
			if msg == "" {
				switch strings.TrimSpace(reply.Code) {
				case localrelay.CodeNotFound:
					msg = "本机的本地 ACP 目标里没有 \"" + target + "\"（可能未注册、未启用或未允许云 Bot）"
				case localrelay.CodeDisabled:
					msg = "本机的 ACP 目标未启用或未允许云 Bot（或本机 MaClaw 需要升级以支持 ACP 目标）"
				case localrelay.CodeFailed:
					msg = "本机的 ACP 目标当前不可用"
				default:
					msg = "the person's computer refused the local ACP request"
				}
			}
			code := strings.TrimSpace(reply.Code)
			if code == "" {
				code = localrelay.CodeFailed
			}
			return reply, &localrelay.Err{Code: code, Message: msg}
		}
		if strings.TrimSpace(reply.Token) == "" {
			return reply, &localrelay.Err{Code: localrelay.CodeFailed, Message: "Hub did not return a local ACP relay grant"}
		}
		// An older Hub ignores the target field and answers without it; that
		// grant would silently open the default target. Refuse instead.
		if target != localrelay.ACPTargetDefault && strings.ToLower(strings.TrimSpace(reply.Target)) != target {
			return reply, &localrelay.Err{Code: localrelay.CodeDisabled, Message: "Hub 需要升级以支持 ACP 目标（当前 Hub 不支持指定本机 ACP 目标 " + target + "）"}
		}
		return reply, nil
	}
	reply, err := mint(ctx)
	if err != nil {
		return nil, err
	}
	token := strings.TrimSpace(reply.Token)
	dialer := &localrelay.ConnDialer{
		HubURL: client.baseURL,
		Token:  token,
		Grant: func(gctx context.Context) (localrelay.Grant, error) {
			fresh, err := mint(gctx)
			if err != nil {
				return localrelay.Grant{}, fmt.Errorf("the local ACP relay grant expired and a new one could not be minted: %w", err)
			}
			return localrelay.Grant{Token: strings.TrimSpace(fresh.Token)}, nil
		},
	}
	return dialer.Dial(ctx)
}
