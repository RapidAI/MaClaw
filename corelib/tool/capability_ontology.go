package tool

import "fmt"

// BuiltinCapabilityOntologyVersion identifies the first reviewed version of
// the builtin capability ontology. A semantic contract change requires a new
// registry version, never a silent mutation of an in-use ID.
const BuiltinCapabilityOntologyVersion = "builtin-capability-ontology-v1"

// ExternalCapabilityPrefix marks a capability registered at runtime by a
// vendor-installed dynamic provider (MCP/Skill) instead of shipped in the
// reviewed builtin ontology. A vendor capability must carry this prefix; the
// host never lets it widen the governed vocabulary past its namespace effect
// ceiling (see CapabilityRegistry.RegisterExternalCapability). A builtin or
// reviewed capability must never use this prefix.
const ExternalCapabilityPrefix CapabilityID = "x:"

// DefaultExternalCapabilityEffectCeiling is the effect set any vendor external
// capability may declare unless its namespace opts into a wider ceiling via
// CapabilityRegistry.SetExternalCapabilityCeiling. It deliberately excludes
// sensitive and local_mutation: an arbitrary installed provider may read and
// may act on an external system, but it may not declare host-side sensitive
// authority (for example shell execution) or local state mutation without an
// explicit, host-reviewed namespace override.
var DefaultExternalCapabilityEffectCeiling = []EffectClass{EffectReadOnly, EffectExternalEffect}

// Builtin capability IDs use a stable "verb outcome + domain object" naming.
// Tool names, brand names, protocol names and UI copy must never enter an ID:
// one capability describes an outcome and may be provided by several builtin,
// Skill, or MCP implementations.
const (
	CapabilityShellExecuteLocal       CapabilityID = "shell.execute.local"
	CapabilityShellExecuteRemoteHost  CapabilityID = "shell.execute.remote_host"
	CapabilityBuildVerifyLocal        CapabilityID = "build.verify.local"
	CapabilityFSReadLocal             CapabilityID = "fs.read.local"
	CapabilityFSDeleteLocal           CapabilityID = "fs.delete.local"
	CapabilityFSReadRemote            CapabilityID = "fs.read.remote"
	CapabilityFSWriteLocal            CapabilityID = "fs.write.local"
	CapabilitySystemLaunchLocal       CapabilityID = "system.launch.local"
	CapabilityRepoInspectVCS          CapabilityID = "repo.inspect.vcs"
	CapabilityRepoInspectRemote       CapabilityID = "repo.inspect.remote"
	CapabilityRepoMutateVCS           CapabilityID = "repo.mutate.vcs"
	CapabilityDocumentWriteOffice     CapabilityID = "document.write.office"
	CapabilityDocumentRenderPDF       CapabilityID = "document.render.pdf"
	CapabilityInformationFetchWeb     CapabilityID = "information.fetch.web"
	CapabilityArtifactAcquireRemote   CapabilityID = "artifact.acquire.remote"
	CapabilityComputerControlDesktop  CapabilityID = "computer.control.desktop"
	CapabilityBrowserControlWeb       CapabilityID = "browser.control.web"
	CapabilityAudioCaptureMicrophone  CapabilityID = "audio.capture.microphone"
	CapabilityAudioSynthesizeSpeech   CapabilityID = "audio.synthesize.speech"
	CapabilityAudioSynthesizeLocal    CapabilityID = "audio.synthesize.local"
	CapabilityAudioRenderSpeech       CapabilityID = "audio.render.speech"
	CapabilityAudioTranscribeSpeech   CapabilityID = "audio.transcribe.speech"
	CapabilityMessageSendIM           CapabilityID = "message.send.im"
	CapabilityScheduleManageLocal     CapabilityID = "schedule.manage.local"
	CapabilityScheduleAdministerLocal CapabilityID = "schedule.administer.local"
	CapabilityScheduleDispatchChannel CapabilityID = "schedule.dispatch.channel"
	CapabilitySessionManageCoding     CapabilityID = "session.manage.coding"
	CapabilityAgentDelegateSubtask    CapabilityID = "agent.delegate.subtask"
	CapabilityTaskTrackLocal          CapabilityID = "task.track.local"
	CapabilityGoalManageLongRunning   CapabilityID = "goal.manage.longrunning"
	CapabilityMemoryManageAgent       CapabilityID = "memory.manage.agent"
	// CapabilityMemoryRecallAgent is the query half of agent memory.
	//
	// It is split from CapabilityMemoryManageAgent because ambient, light,
	// /btw, and VE only need recall; granting manage also grants save/delete,
	// and light close drops the Sensitive manage adapter.
	CapabilityMemoryRecallAgent         CapabilityID = "memory.recall.agent"
	CapabilityKnowledgeReadLocal        CapabilityID = "knowledge.read.local"
	CapabilityKnowledgeIngestLocal      CapabilityID = "knowledge.ingest.local"
	CapabilityKnowledgeAdminMaintenance CapabilityID = "knowledge.admin.maintenance"
	CapabilityConfigManageSelf          CapabilityID = "config.manage.self"
	// CapabilityProfileManageUser manages the dialectic user profile
	// (view, correct, reset, remove) for the current principal. Split from
	// CapabilityConfigManageSelf so managed turns can inspect or correct
	// user profile dimensions through a closed host adapter without
	// exposing agent-config/provider fields.
	CapabilityProfileManageUser     CapabilityID = "profile.manage.user"
	CapabilitySecurityAuditRead     CapabilityID = "security.audit.read"
	CapabilityTemplateManageSession CapabilityID = "template.manage.session"
	// SQL data-source access and MIS form transactions are separate outcomes.
	// Read is shared by both query projections; Database owns SQL profiles,
	// connections and writes; MIS owns business-form operations.
	CapabilityBusinessDataRead     CapabilityID = "business.data.read"
	CapabilityBusinessDataMIS      CapabilityID = "business.data.mis"
	CapabilityBusinessDataDatabase CapabilityID = "business.data.database"
	// CapabilityRecordReadWorklog and CapabilityRecordUpdateWorklog are one
	// external time-block work record, split so a lookup cannot receive the
	// mutation and an append cannot be satisfied by the query tool.
	// task.track.local is the local todo list. business.data.mis is the MIS
	// form integration. Neither outcome is this record, and the product or
	// server brand must not appear in the ID.
	CapabilityRecordReadWorklog   CapabilityID = "record.read.worklog"
	CapabilityRecordUpdateWorklog CapabilityID = "record.update.worklog"
	// CapabilityMessageReadMailbox and CapabilityMessageSendMailbox are the
	// configured IMAP/SMTP mailbox. A lookup must not be granted the send,
	// and a send cannot be satisfied by reading mail.
	CapabilityMessageReadMailbox      CapabilityID = "message.read.mailbox"
	CapabilityMessageSendMailbox      CapabilityID = "message.send.mailbox"
	CapabilityMessageConfigureMailbox CapabilityID = "message.configure.mailbox"
	CapabilityMessageDeleteMailbox    CapabilityID = "message.delete.mailbox"
	CapabilityInteractionAskUser      CapabilityID = "interaction.ask.user"
	CapabilityGovernanceInspectExp    CapabilityID = "governance.inspect.experience"
)

// builtinCapabilityOntologyOwner is the reviewed owner of every builtin
// ontology entry. Product-domain registries (for example the IM registry)
// keep their own owner and take precedence on duplicate IDs.
const builtinCapabilityOntologyOwner = "core"

// BuiltinCapabilityOntology returns the reviewed, versioned capability
// vocabulary for the builtin tool inventory. The control-plane capabilities
// behind the skill and MCP compatibility gateways (skill.lifecycle.manage,
// mcp.lifecycle.manage) are deliberately absent: CapabilityDescriptor has no
// control-plane marker, and that state is governed per provider through
// ProviderSpec.Classification instead of a plannable capability.
//
// Qualifiers are restrained on purpose: only families with a genuine
// sub-capability distinction declare one. An empty Values set permits any
// non-empty normalised value.
func BuiltinCapabilityOntology() []CapabilityDescriptor {
	return []CapabilityDescriptor{
		{
			ID: CapabilityShellExecuteLocal, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Execute a local shell command or passthrough task on the host.",
			Effects: []EffectClass{EffectSensitive},
		},
		{
			ID: CapabilityShellExecuteRemoteHost, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			// Connection fields depend on the published schema. Connect mode
			// requires host. Exec mode lists host as optional: a different
			// endpoint opens another session, and the same endpoint stays on
			// the bound session. Several open sessions on that same schema
			// are chosen by host. The renderer adds that sentence. This
			// summary stays true for both.
			Summary: "Execute a command on a remote host over an authenticated session, or copy one file or directory from that host onto this computer. A command uses command. A copy uses remote_path and local_path together, including a session opened through ProxyJump. remote_path may be absolute or start with ~/. Do not cat the file through command and do not call scp.",
			Effects: []EffectClass{EffectExternalEffect},
		},
		{
			// Distinct from shell.execute.local on purpose. This capability
			// names a reviewed task and lets the host decide the command line,
			// so a plan can grant build/test/lint verification without also
			// granting the arbitrary local execution that would carry file and
			// repository mutation along with it.
			ID: CapabilityBuildVerifyLocal, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Run a reviewed build, test, or lint task in the bound workspace. build in a LaTeX directory compiles its documents with the host TeX engine.",
			Qualifiers: map[string]QualifierConstraint{
				"task": {Values: []string{"build", "test", "lint", "format_check"}},
			},
			Effects: []EffectClass{EffectSensitive},
		},
		{
			ID: CapabilityFSReadLocal, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Read or search local filesystem content without changing it.",
			Effects: []EffectClass{EffectReadOnly},
		},
		{
			// fs.read.remote mirrors fs.read.local across an authenticated remote
			// session: the locality is part of the capability because the binding
			// proof (a verified session handle) differs from a local workspace
			// handle, and the two are never interchangeable.
			ID: CapabilityFSReadRemote, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Read or search filesystem content on a remote host over an authenticated session.",
			Effects: []EffectClass{EffectReadOnly},
		},
		{
			ID: CapabilityFSWriteLocal, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Create or modify local filesystem content.",
			Effects: []EffectClass{EffectSensitive},
		},
		{
			// Removing a path is not a write (nothing is authored) and not a
			// shell (no command is chosen). The host deletes one workspace file.
			ID: CapabilityFSDeleteLocal, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Remove one file inside the bound local workspace.",
			Effects: []EffectClass{EffectSensitive},
		},
		{
			ID: CapabilitySystemLaunchLocal, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Open a local file, application, or URL with the system handler.",
			Effects: []EffectClass{EffectSensitive},
		},
		{
			ID: CapabilityRepoInspectVCS, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Inspect version-control status and diffs without mutating the repository.",
			Effects: []EffectClass{EffectReadOnly},
		},
		{
			// repo.inspect.remote is the remote-session counterpart of
			// repo.inspect.vcs: same inspected outcome, different binding proof.
			ID: CapabilityRepoInspectRemote, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Inspect version-control status and diffs on a remote host over an authenticated session.",
			Effects: []EffectClass{EffectReadOnly},
		},
		{
			ID: CapabilityRepoMutateVCS, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Mutate version-control history or remotes, such as commit or push.",
			Effects: []EffectClass{EffectExternalEffect},
		},
		{
			ID: CapabilityDocumentWriteOffice, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Create or modify an office document.",
			Qualifiers: map[string]QualifierConstraint{
				"format": {Values: []string{"spreadsheet", "word", "presentation"}},
			},
			Effects: []EffectClass{EffectSensitive},
		},
		{
			ID: CapabilityDocumentRenderPDF, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Render content into a PDF document artifact.",
			Effects: []EffectClass{EffectSensitive},
		},
		{
			ID: CapabilityInformationFetchWeb, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Fetch the content of one approved web resource.",
			Qualifiers: map[string]QualifierConstraint{
				"domain": {},
			},
			Effects: []EffectClass{EffectReadOnly},
		},
		{
			ID: CapabilityArtifactAcquireRemote, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Download a remote resource into a local artifact.",
			Effects: []EffectClass{EffectSensitive},
		},
		{
			ID: CapabilityComputerControlDesktop, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Observe or drive the local desktop through the merged computer-use entry.",
			Qualifiers: map[string]QualifierConstraint{
				"input": {Values: []string{"screenshot", "mouse", "keyboard", "window"}},
			},
			Effects: []EffectClass{EffectExternalEffect},
		},
		{
			ID: CapabilityBrowserControlWeb, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Drive a web browser session through the merged browser entry.",
			Effects: []EffectClass{EffectExternalEffect},
		},
		{
			ID: CapabilityAudioCaptureMicrophone, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Record audio from the local microphone.",
			Effects: []EffectClass{EffectSensitive},
		},
		{
			ID: CapabilityAudioSynthesizeSpeech, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Synthesize speech audio from text and hand it to a channel playback path.",
			Effects: []EffectClass{EffectExternalEffect},
		},
		{
			ID: CapabilityAudioSynthesizeLocal, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Synthesize speech from text and play it on the local desktop or TUI host without channel delivery.",
			Effects: []EffectClass{EffectLocalMutation},
		},
		{
			ID: CapabilityAudioRenderSpeech, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary:  "Render text into a speech audio artifact without playing it or sending it.",
			Effects:  []EffectClass{EffectLocalMutation},
			Produces: []ArtifactContract{{Kind: "audio", MIMEType: "audio/wav", Required: true}},
		},
		{
			ID: CapabilityAudioTranscribeSpeech, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Transcribe speech audio into text without side effects.",
			Effects: []EffectClass{EffectReadOnly},
		},
		{
			ID: CapabilityMessageSendIM, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Send a message, file, or profile update to an IM conversation.",
			Qualifiers: map[string]QualifierConstraint{
				"format": {Values: []string{"text", "file", "image"}},
			},
			Effects: []EffectClass{EffectExternalEffect},
		},
		{
			ID: CapabilityScheduleManageLocal, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Create, update, or cancel scheduled local jobs that may later deliver to a channel.",
			Effects: []EffectClass{EffectExternalEffect},
		},
		{
			ID: CapabilityScheduleAdministerLocal, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "List, create, update, or delete local scheduled jobs without binding channel delivery.",
			Effects: []EffectClass{EffectLocalMutation},
		},
		{
			ID: CapabilityScheduleDispatchChannel, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Register a due-time channel delivery intent for a trusted destination; fire remains receipt-bound.",
			Effects: []EffectClass{EffectExternalEffect},
		},
		{
			ID: CapabilitySessionManageCoding, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "List, drive, interrupt, or stop external coding sessions and providers.",
			Effects: []EffectClass{EffectSensitive},
		},
		{
			ID: CapabilityAgentDelegateSubtask, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Delegate a subtask to another agent, group, or coding worker.",
			Effects: []EffectClass{EffectSensitive},
		},
		{
			ID: CapabilityTaskTrackLocal, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Track local task list state for the current work.",
			Effects: []EffectClass{EffectSensitive},
		},
		{
			ID: CapabilityGoalManageLongRunning, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Manage long-running goal state for the current session.",
			Effects: []EffectClass{EffectSensitive},
		},
		{
			ID: CapabilityMemoryManageAgent, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Read or update the agent memory store.",
			Effects: []EffectClass{EffectSensitive},
		},
		{
			ID: CapabilityMemoryRecallAgent, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Recall agent memory without changing the store.",
			Effects: []EffectClass{EffectReadOnly},
		},
		{
			ID: CapabilityKnowledgeReadLocal, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Search local knowledge without changing the store.",
			Effects: []EffectClass{EffectReadOnly},
		},
		{
			ID: CapabilityKnowledgeIngestLocal, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Ingest or import content into the local knowledge store.",
			Effects: []EffectClass{EffectSensitive},
		},
		{
			ID: CapabilityKnowledgeAdminMaintenance, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Administer or maintain the local knowledge store.",
			Effects: []EffectClass{EffectSensitive},
		},
		{
			ID: CapabilityConfigManageSelf, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Change the agent's own configuration, provider, or runtime limits.",
			Effects: []EffectClass{EffectSensitive},
		},
		{
			ID: CapabilityProfileManageUser, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "View, correct, reset, or remove dimensions in the current user's profile.",
			Effects: []EffectClass{EffectSensitive},
		},
		{
			ID: CapabilitySecurityAuditRead, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Read audit logs, session history, or health state without side effects.",
			Effects: []EffectClass{EffectReadOnly},
		},
		{
			ID: CapabilityTemplateManageSession, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Manage session templates.",
			Effects: []EffectClass{EffectSensitive},
		},
		{
			ID: CapabilityBusinessDataRead, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Query business or SQL data sources without changing them.",
			Effects: []EffectClass{EffectReadOnly},
		},
		{
			ID: CapabilityBusinessDataMIS, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Operate business data through the MIS integration.",
			Effects: []EffectClass{EffectSensitive},
		},
		{
			ID: CapabilityBusinessDataDatabase, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Manage SQL data-source profiles and connections, and execute SQL changes.",
			Effects: []EffectClass{EffectSensitive},
		},
		{
			ID: CapabilityRecordReadWorklog, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Read one external time-block work record without changing it.",
			Effects: []EffectClass{EffectReadOnly},
		},
		{
			ID: CapabilityRecordUpdateWorklog, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Append or update one external time-block work record. This is not the local todo list.",
			Effects: []EffectClass{EffectExternalEffect},
		},
		{
			ID: CapabilityMessageReadMailbox, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Read messages from a configured mailbox.",
			Effects: []EffectClass{EffectReadOnly},
		},
		{
			ID: CapabilityMessageSendMailbox, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Send, reply, or forward through a configured mailbox.",
			Effects: []EffectClass{EffectExternalEffect},
		},
		{
			ID: CapabilityMessageConfigureMailbox, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Save a mailbox from the server, protocol, port, username, and password the user told the agent.",
			Effects: []EffectClass{EffectSensitive},
		},
		{
			ID: CapabilityMessageDeleteMailbox, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Move mailbox messages to trash, or permanently delete them, after the user confirms.",
			Effects: []EffectClass{EffectExternalEffect},
		},
		{
			ID: CapabilityInteractionAskUser, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Ask the user a clarifying question and read the answer.",
			Effects: []EffectClass{EffectReadOnly},
		},
		{
			ID: CapabilityGovernanceInspectExp, Version: "v1", Owner: builtinCapabilityOntologyOwner,
			Summary: "Inspect reviewed experience-learning records.",
			Effects: []EffectClass{EffectReadOnly},
		},
	}
}

// RegisterBuiltinCapabilityOntology registers the builtin ontology into an
// unsealed registry. Registration is additive and idempotent: an ID that is
// already present (for example a product-domain descriptor registered before
// this call) is skipped unchanged, so host-reviewed vocabularies always take
// precedence over the builtin defaults. The caller remains responsible for
// sealing the registry before it is used to validate provider contracts.
func RegisterBuiltinCapabilityOntology(registry *CapabilityRegistry) error {
	if registry == nil {
		return fmt.Errorf("nil capability registry")
	}
	if registry.Sealed() {
		return fmt.Errorf("capability registry %q is sealed", registry.Version())
	}
	for _, descriptor := range BuiltinCapabilityOntology() {
		if _, exists := registry.Lookup(descriptor.ID); exists {
			continue
		}
		if err := registry.Register(descriptor); err != nil {
			return fmt.Errorf("register builtin capability %q: %w", descriptor.ID, err)
		}
	}
	return nil
}
