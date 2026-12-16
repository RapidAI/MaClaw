package localrelay

// Reply is Hub's answer to one relay op.
//
// It lives in the shared package because both callers on maclawsrv read
// it: the bot's cloud desktop and the cloud agent. The op-specific
// fields (a grant id and token, a tunnel address) only matter to the
// caller that asked.
type Reply struct {
	OK      bool   `json:"ok"`
	Code    string `json:"code,omitempty"`
	Error   string `json:"error,omitempty"`
	Online  bool   `json:"online"`
	Machine string `json:"machine,omitempty"`
	// Machines are the person's computers that are online right now,
	// newest first. A bot that must work on one of them names it.
	Machines []string `json:"machines"`
	// MachineError says why the computer the caller named did not answer.
	// The list of online computers is still there, so the caller can pick
	// another one.
	MachineError string   `json:"machine_error,omitempty"`
	BotName      string   `json:"bot_name,omitempty"`
	Summary      *Summary `json:"summary,omitempty"`
	Path         string   `json:"path,omitempty"`
	Entries      []Entry  `json:"entries,omitempty"`
	Truncated    bool     `json:"truncated,omitempty"`
	ID           string   `json:"id,omitempty"`
	Token        string   `json:"token,omitempty"`
	LocalPath    string   `json:"local_path,omitempty"`
	Folder       string   `json:"folder,omitempty"`
	Name         string   `json:"name,omitempty"`
	Size         int64    `json:"size,omitempty"`
	MaxBytes     int64    `json:"max_bytes,omitempty"`
	Addr         string   `json:"addr,omitempty"`
	Kind         string   `json:"kind,omitempty"`
	Target       string   `json:"target,omitempty"`
	Text         string   `json:"text,omitempty"`
	IdleMin      int      `json:"idle_minutes,omitempty"`
	Closed       bool     `json:"closed,omitempty"`
	Grants       []Grant  `json:"grants,omitempty"`
	State        string   `json:"state,omitempty"`
	// Socks says whether this caller may open a general proxy. It is the
	// instance's own capability bit, never the computer's policy.
	Socks bool `json:"socks,omitempty"`
}
