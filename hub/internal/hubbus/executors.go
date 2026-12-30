package hubbus

import (
	"context"
	"strings"

	cb "github.com/RapidAI/CodeClaw/corelib/hubbus"
)

// FuncExecutor is a reusable adapter for mounting any Hub feature as a
// location-transparent Executor on the communication bus.
type FuncExecutor struct {
	topic     cb.Topic
	execFn    func(ctx context.Context, authz cb.AuthzContext, env cb.BusEnvelope) (cb.BusResponse, error)
	validate  func(ctx context.Context, authz cb.AuthzContext, env cb.BusEnvelope) error
	specOverrides map[string]cb.AuthzSpec
}

// NewFuncExecutor constructs an Executor backed by execFn.
func NewFuncExecutor(topic cb.Topic, execFn func(ctx context.Context, authz cb.AuthzContext, env cb.BusEnvelope) (cb.BusResponse, error)) *FuncExecutor {
	return &FuncExecutor{topic: topic, execFn: execFn}
}

// WithValidator attaches an optional outbound content validator (e.g. asset ownership check).
func (e *FuncExecutor) WithValidator(fn func(ctx context.Context, authz cb.AuthzContext, env cb.BusEnvelope) error) *FuncExecutor {
	e.validate = fn
	return e
}

// WithSpec overrides the default AuthzSpec for a specific event kind.
func (e *FuncExecutor) WithSpec(kind string, spec cb.AuthzSpec) *FuncExecutor {
	if e.specOverrides == nil {
		e.specOverrides = map[string]cb.AuthzSpec{}
	}
	e.specOverrides[kind] = spec
	return e
}

func (e *FuncExecutor) Topic() cb.Topic { return e.topic }

func (e *FuncExecutor) AuthzSpec(kind string) cb.AuthzSpec {
	if spec, ok := e.specOverrides[kind]; ok {
		return spec
	}
	return cb.AuthzSpec{}
}

func (e *FuncExecutor) ValidateOutbound(ctx context.Context, authz cb.AuthzContext, env cb.BusEnvelope) error {
	if e.validate != nil {
		return e.validate(ctx, authz, env)
	}
	return nil
}

func (e *FuncExecutor) Execute(ctx context.Context, authz cb.AuthzContext, env cb.BusEnvelope) (cb.BusResponse, error) {
	if e.execFn == nil {
		return cb.BusResponse{OK: true}, nil
	}
	return e.execFn(ctx, authz, env)
}

// CollabHandler defines the local domain callback invoked by CollabExecutor.
// Notice there is zero Hub-local vs remote-Hub branching: the bus guarantees authorization.
type CollabHandler interface {
	HandleCollabEvent(ctx context.Context, authz cb.AuthzContext, env cb.BusEnvelope, payload cb.CollabMsgPayload) (cb.BusResponse, error)
}

// NewCollabExecutor mounts Bot collaboration onto TopicCollab and automatically
// syncs remote shared-bot shadow metadata into collab_remote_bots.
func NewCollabExecutor(store *Store, h CollabHandler) cb.Executor {
	return NewFuncExecutor(cb.TopicCollab, func(ctx context.Context, authz cb.AuthzContext, env cb.BusEnvelope) (cb.BusResponse, error) {
		payload, _ := env.Payload.(cb.CollabMsgPayload)
		if store != nil && (env.Kind == cb.KindCollabInviteRespond || env.Kind == cb.KindCollabBotUpdated) {
			metas := payload.EffectiveSharedBots()
			if len(metas) > 0 {
				bots := make([]RemoteCollabBot, 0, len(metas))
				for _, m := range metas {
					if strings.TrimSpace(m.BotID) == "" {
						continue
					}
					bots = append(bots, RemoteCollabBot{
						CollabID:     env.ScopeID,
						HubID:        authz.VerifiedActor.HubID,
						BotID:        m.BotID,
						Name:         m.Name,
						Alias:        payload.FromLabel,
						Color:        m.Color,
						Shape:        m.Shape,
						OwnerUserID:  authz.VerifiedActor.UserID,
						OwnerContact: payload.FromLabel,
						Status:       m.Status,
					})
				}
				prune := env.Kind == cb.KindCollabInviteRespond || env.Kind == cb.KindCollabBotUpdated
				_ = store.SyncRemoteBots(ctx, env.ScopeID, authz.VerifiedActor.HubID, bots, prune, env.CreatedAt)
			} else if env.Kind == cb.KindCollabInviteRespond {
				d := strings.ToLower(strings.TrimSpace(payload.Decision))
				if d == "reject" || d == "rejected" || d == "ignore" || d == "ignored" {
					_ = store.SyncRemoteBots(ctx, env.ScopeID, authz.VerifiedActor.HubID, nil, true, env.CreatedAt)
				}
			}
		}
		if store != nil && env.Kind == cb.KindCollabRevoke {
			_ = store.SyncRemoteBots(ctx, env.ScopeID, authz.VerifiedActor.HubID, nil, true, env.CreatedAt)
		}
		if h == nil {
			return cb.BusResponse{OK: true}, nil
		}
		return h.HandleCollabEvent(ctx, authz, env, payload)
	})
}

// MountStandardExecutors mounts the core Hub feature executors onto bus.
// Any nil handler is safely skipped.
func MountStandardExecutors(bus *LocalBus, handlers StandardHandlers) error {
	if bus == nil {
		return cb.NewBusError(cb.ErrCodeInvalidInput, "bus is nil")
	}
	if handlers.Collab != nil {
		if err := bus.Mount(NewCollabExecutor(bus.Store(), handlers.Collab)); err != nil {
			return err
		}
	}
	if handlers.AgentShare != nil {
		if err := bus.Mount(NewFuncExecutor(cb.TopicAgentShare, handlers.AgentShare)); err != nil {
			return err
		}
	}
	if handlers.DocGroup != nil {
		if err := bus.Mount(NewFuncExecutor(cb.TopicDocGroup, handlers.DocGroup)); err != nil {
			return err
		}
	}
	if handlers.RemoteControl != nil {
		exec := NewFuncExecutor(cb.TopicRemoteControl, handlers.RemoteControl)
		if handlers.ValidateRemoteControl != nil {
			exec.WithValidator(handlers.ValidateRemoteControl)
		}
		if err := bus.Mount(exec); err != nil {
			return err
		}
	}
	if handlers.AssetShare != nil {
		exec := NewFuncExecutor(cb.TopicAssetShare, handlers.AssetShare)
		if handlers.ValidateAssetShare != nil {
			exec.WithValidator(handlers.ValidateAssetShare)
		}
		if err := bus.Mount(exec); err != nil {
			return err
		}
	}
	if handlers.CenterControl != nil {
		if err := bus.Mount(NewFuncExecutor(cb.TopicCenterControl, handlers.CenterControl)); err != nil {
			return err
		}
	}
	if handlers.FileGrant != nil {
		if err := bus.Mount(NewFuncExecutor(cb.TopicFile, handlers.FileGrant)); err != nil {
			return err
		}
	}
	if handlers.Notify != nil {
		if err := bus.Mount(NewFuncExecutor(cb.TopicNotify, handlers.Notify)); err != nil {
			return err
		}
	}
	return nil
}

// StandardHandlers collects domain handlers mounted onto LocalBus.
type StandardHandlers struct {
	Collab                CollabHandler
	AgentShare            func(ctx context.Context, authz cb.AuthzContext, env cb.BusEnvelope) (cb.BusResponse, error)
	DocGroup              func(ctx context.Context, authz cb.AuthzContext, env cb.BusEnvelope) (cb.BusResponse, error)
	RemoteControl         func(ctx context.Context, authz cb.AuthzContext, env cb.BusEnvelope) (cb.BusResponse, error)
	ValidateRemoteControl func(ctx context.Context, authz cb.AuthzContext, env cb.BusEnvelope) error
	AssetShare            func(ctx context.Context, authz cb.AuthzContext, env cb.BusEnvelope) (cb.BusResponse, error)
	ValidateAssetShare    func(ctx context.Context, authz cb.AuthzContext, env cb.BusEnvelope) error
	CenterControl         func(ctx context.Context, authz cb.AuthzContext, env cb.BusEnvelope) (cb.BusResponse, error)
	FileGrant             func(ctx context.Context, authz cb.AuthzContext, env cb.BusEnvelope) (cb.BusResponse, error)
	Notify                func(ctx context.Context, authz cb.AuthzContext, env cb.BusEnvelope) (cb.BusResponse, error)
}
