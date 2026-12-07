package localrelay

// Identity is the caller behind one bridge call.
//
// It is the only thing the shared layers need to know about a caller:
// the kind (which permission bucket applies), the agent id (so each
// agent's approvals stay apart) and the name the person sees.
type Identity interface {
	// Caller is the kind of caller: "mbot" or "cloud-agent".
	Caller() Caller
	// BotID names the calling agent.
	BotID() string
	// BotName is the human-readable name shown to the person.
	BotName() string
}

// StaticIdentity is an Identity built from plain values. It is what the
// maclawsrv side hands to the shared service.
type StaticIdentity struct {
	Kind Caller
	ID   string
	Name string
}

// Caller returns the kind of caller.
func (i StaticIdentity) Caller() Caller {
	if i.Kind == "" {
		return CallerMBot
	}
	return i.Kind
}

// BotID returns the calling agent's id.
func (i StaticIdentity) BotID() string { return i.ID }

// BotName returns the calling agent's name.
func (i StaticIdentity) BotName() string { return i.Name }
