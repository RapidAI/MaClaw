# MaClaw

[User Manual](UserManual_EN.md) | [FAQ](faq_en.md) | [English](README_EN.md) | [中文](README.md)

**MaClaw** is a **general-purpose, self-evolving agent platform** — your personal digital work companion. It understands your intent, remembers your preferences, autonomously plans and executes complex tasks. Whether you're writing a business plan, conducting competitive analysis, reviewing contracts, developing software, or managing remote servers, it walks you through the entire process from requirements to deliverables.

Built with Wails, Go, and React, one kernel drives the **desktop AI assistant, terminal TUI, cloud Agent instances, the all-in-one MaclawGo mobile app, and IM bots**. It integrates **structured workflows, knowledge base (external brain), long-term memory, skills and MCP extensions, and multi-agent collaboration**, and replaces traditional enterprise MIS fixed-form entries through **Agent Dynamic UI + Structured Data Management**. The Enterprise Edition provides **Digital Workers** — digital twins of physical users and cloud-native virtual employees — running 24/7 to replace repetitive positions.

> Not just chat — it does the work. You share the idea, it delivers the result. It has its own knowledge base — documents and web pages you import become its "external brain".
>
> Unlike agents that only run in someone else's cloud, MaClaw can **live on your machine**: it works with your files, terminal, browser, and any desktop app. Going far beyond other bots that only offer a Linux desktop, **MBot supports multi-OS remote desktops** via **Docker (Linux, Android phone/tablet, Windows, macOS, iOS, HarmonyOS)** and **physical machines (Windows, macOS, iOS Simulator)** — making enterprise development and testing environments far easier to connect and automate.

<img width="2405" height="1509" alt="MaClaw desktop AI assistant interface" src="assets/readme-interface.png" />

## What It Can Do

MaClaw ships with **38 structured workflow templates** (registered in `corelib/workflow/v2` via `RegisterBuiltinTemplates`), covering business decisions, academic applications, and controlled ops changes. Each workflow follows a quality loop of "confirm requirements → design approach → execute step by step"; after each phase produces a document, it waits for your confirmation — you can revise, supplement, or skip.

| Domain | Workflows |
|--------|-----------|
| **Business & Strategy** | Business Plan, Competitive Analysis, Project Proposal, Innovation Plan, Bid Response, Bid Review |
| **Research & Analysis** | Literature Review, Research Report, Experiment Design, Patent Analysis, Paper Reproduction |
| **Compliance & Due Diligence** | Contract Review, Due Diligence, Compliance Audit |
| **Academic Writing & Funding** | Grant Proposal, Paper Writing; Changjiang Scholar / NSFC Distinguished Youth / Excellent Youth / Youth / General / Key applications and matching review templates |
| **IP** | China Patent Application, US Patent (USPTO) Application |
| **Admissions Planning** | Gaokao (college entrance) application reference |
| **Content Creation** | Presentation Design, Event Planning |
| **Product & Engineering** | Product Design (PRD), Testing Plan, Coding Project, Maintenance/Refactor |
| **Ops & Change** | Ops Maintenance (intake → read-only collection → risk policy → controlled execution) |

Beyond workflows, everyday tasks are handled by **60+ built-in tools**: files (`read_file` / `edit_file` / `ripgrep` / `archive`), shell (`bash`), Git (`git_status` / `git_diff` / `git_commit` / `git_push`), mailbox (`mailbox_query` / `send` / `configure` / `delete` / `organize`), web search and fetch, document/PDF/PPT/Excel processing, SSH, browser and desktop automation, knowledge and memory, tasks/goals/schedules. Tools are not left to the model's memory: three-layer intent understanding and semantic routing pick the right surface for each turn.

## How It Compares

The table below reflects **public documentation for each product (as of 2026-12)** and describes verifiable differences in product shape, not quality. The MaClaw column corresponds to this repository's implementation.

| Dimension | MaClaw | Manus | ChatGPT Work | Devin | Dify / OpenHands |
|-----------|--------|-------|--------------|-------|------------------|
| Form | Open source, full stack self-hostable; desktop GUI + cloud + phone + IM | Closed SaaS, cloud sandbox first | Closed SaaS, web/desktop/phone | Closed, coding agent first | Open source: Dify app platform / OpenHands coding agent |
| Structured workflows | **38 built-in domain templates** with phase confirmations | Skills / automations, no built-in domain template system | Plan mode | Skills / dynamic workflows | Visual orchestration (Dify) |
| Structured business data (MIS replacement) | **AG-UI dynamic forms + MaClawDataSrv business actions, approvals, audit** | Not publicly offered | Not publicly offered | Not publicly offered | Not publicly offered |
| Multi-OS remote desktops (bot workstations) | **Full-platform dual-track**: Docker (Linux / Android phone & tablet / Windows / macOS / iOS / HarmonyOS) + physical machines (Windows / macOS / iOS Simulator) | Linux sandbox/desktop only | Local/cloud only, no multi-OS bot remote desktop | Linux sandbox only | Linux container only / None |
| Desktop Computer Use | Native GUI + browser + Accessibility/OCR/YOLO sensing | Manus Studio / Computer Use | macOS / Windows Computer Use | Devin Local | None |
| Multi-bot collaboration & durable messages | Main bot as coordinator + Hub mailbox broker, dispatch works with no GUI | Cue agent teams | Mostly single-task | Devin Bots lead multiple Devins | None / single agent |
| Knowledge base + long-term memory | External brain (docs/web/fact graph) + internal brain (preferences/history FTS) | Project files and context | Connectors and files | Knowledge management | Dify RAG / none in OpenHands |
| Self-hosted IM channels | Hub-native Feishu/WeCom/QQ/DingTalk + desktop gateways WeChat/Telegram/Lansenger | Connectors (Gmail/Notion/Slack…) | 1400+ plugins | Slack / Teams | None |
| Safety gates | Tool allowlists + one-shot grants + secrets out of chat + pre-payment confirmation + network policy | Sandbox isolation | Permission prompts and approvals | Sandbox + permissions | Container isolation |

**Three things set MaClaw apart**:

1. **Self-hostable and multi-form** — the same kernel runs on your computer, on a server, behind a Hub, and in your pocket; you are not limited to a vendor's cloud.
2. **A business substrate** — where other agents hand back documents and code, MaClaw can also change structured business data through dynamic UI and a data service with validation, approval, and audit built in.
3. **Full-platform remote desktops built for enterprise dev environments** — other bot platforms typically only support a Linux desktop, whereas **MBot supports both Docker containers (Linux, Android phone/tablet, Windows, macOS, iOS, HarmonyOS) and physical machines (Windows, macOS, iOS Simulator)**. Whether running real mobile apps or plugging directly into proprietary Windows/macOS/iOS/HarmonyOS enterprise toolchains, it works out of the box with far less friction.

Sources: Manus official [feature overview](https://manus.im/docs/en/features/overview), [2.0 announcement](https://manus.im/blog/introducing-manus-2-0), [Manus vs Claude Code](https://manus.im/compare/manus-vs-claude-code); OpenAI [ChatGPT Work](https://chatgpt.com/work/) and [Computer Use](https://learn.chatgpt.com/docs/computer-use); Cognition [Devin docs](https://cognition.ai/docs), [Advanced Capabilities](https://docs.devin.ai/work-with-devin/advanced-capabilities), [Devin Bots](https://devin.ai/blog/introducing-devin-bots); public self-hosted agent reviews for Dify / OpenHands ([SSD Nodes 2026](https://www.ssdnodes.com/learn/lang/zh-hans/best-self-hosted-ai-agents)). Vendor pages reflect vendor claims and change over time.

## Core Capabilities

### Cloud Agents — Always-On Agents in the Cloud

Cloud Agents run on the [MaClawSrv](MaClawSrv/) cloud runtime (`MaClawSrv/cloudagent`), provisioned and dispatched centrally by Hub. Your machine does not need to be on: work keeps running in the cloud, and the desktop or phone can join in at any time to watch, continue, or take over.

* **Two instance kinds**: `session` (conversation and tasks) and `coding` (with its own code workspace); each instance can use the official model or a custom LLM provider/model (OpenAI / Anthropic / Google wire formats) and inherits your desktop reasoning level
* **Cloud coding**: Connect GitHub / GitLab HTTPS repositories with a full clone / commit / push flow; the workspace is jail-isolated, rejecting out-of-jail paths, secret files, and bypass git subcommands; pushes require human approval with "just this once / allow for this task / deny"
* **Same kernel as desktop**: Both conversation and coding turns call `RunAgentTurn`, workflows use the same V2 engine and phase confirmations, and reasoning tokens stream back; web search/fetch/PDF generation tasks switch to the matching tool surface on demand
* **Workflows & plans**: A planner decides whether a task needs a step list, then reports progress step by step after confirmation; each task carries an independent flow, and confirmation cards survive a restart
* **Session persistence**: Transcripts, approval decisions, a pre-input queue (cap 200), and `client_message_id` dedup are written to SQLite; watch snapshots restore the workbench, plan, and workflow state. Note this is **paged windows plus an event tail cap**, not unlimited context
* **Visual preview loop**: Generated HTML / SVG / slides are screenshotted headlessly; multimodal models can revise layout from the image, while non-multimodal models are explicitly told not to claim they "saw" it
* **File browsing & repo wiki**: A directory tree matching the desktop coding workbench, with chunked reads, downloads, and archives; besides generating repo wiki snapshots you can write/delete wiki entries; missing CJK fonts are provisioned automatically for document output
* **Control & access**: Instance lifecycle (create / stop / resume / delete), quota management; admin routes accept loopback callers only with the admin secret; multiple MaClawSrv nodes can be registered and selected by scope

> Bots without an online desktop can also be provisioned a cloud instance by Hub, with the model delivered by the cloud service — the Bot keeps working even when your desktop is off.

### MBot — Grok-Bot-Style Multi-Bot Collaboration & Multi-OS Remote Desktops

MBot is MaClaw's bot collaboration system (modeled on Grok Bot): the main bot is both a working teammate and a coordinator. It knows which bots exist, which machine each runs on, and what each is doing; it can direct them, assign work, pause/stop them, and exchange messages at any time.

**Key differentiator vs. other bot platforms**: Almost all competing bot platforms **only support a Linux desktop**, leaving major gaps for cross-platform engineering, native mobile app testing, and proprietary enterprise software. **MBot provides a dual-track "Docker + Physical Machine" remote desktop matrix**, making enterprise development and office environments dramatically better supported and easier to adopt:

| Mode | Supported Platforms | Capabilities & Typical Scenarios |
|------|---------------------|----------------------------------|
| **Docker Containers** | **Linux** | Isolated desktop containers with noVNC / H.264 watch, wake, takeover, and hand-back for backend dev, scripting, and browser workflows |
| **Docker Containers** | **Android Phone / Tablet** | Dedicated redroid Android 12 container per bot (`android_tablet` / `android_phone`) — one container, one ADB port, one private volume, preserving app installs, logins, and QR state across restarts; tablet landscape (1920×1200 / 240 dpi) and phone portrait (1080×2400 / 420 dpi) with runtime orientation switching, built-in QR scan dialog/virtual camera, and `screen_info` interaction |
| **Docker Containers** | **Windows / macOS / iOS / HarmonyOS** | Provision containerized remote desktops on demand for Windows/macOS enterprise apps and cross-platform mobile builds & automated verification (including iOS and Huawei HarmonyOS) |
| **Physical Machines** | **Windows / macOS / iOS Simulator** | Directly manage real Windows and macOS workstations plus macOS-hosted iOS Simulators for hardware-dependent workloads, Xcode / iOS Simulator debugging, proprietary enterprise clients, and heavy IDEs — no migration required |

* **Built for enterprise dev environments**: Real engineering teams span Linux backends, Windows desktop/ERP/industrial clients, macOS/iOS (Xcode & iOS Simulator), and Android / HarmonyOS mobile apps. Instead of forcing everything into a single Linux desktop like other bots, MBot unifies containerized and physical workstations under one Hub for auth, live viewing, takeover, and auditing
* **Team registry**: `corelib/botregistry` tracks the local main bot and all remote bots — location, capabilities, state, task, step, queue, and unread events — with changes reflected into the conversation
* **Main-bot toolset**: `list_bots` / `get_bot_status` for a global view, `send_to_bot` to message, `assign_task` to delegate (local files uploaded automatically), `stop_bot` / `pause_bot` / `resume_bot` to control, `bot_events` for incoming events, `share_file_with_bot` / `list_bot_artifacts` to exchange files
* **Hub message broker**: Messages between bots (done / blocked / progress / question / artifact) are persisted in the target bot's Hub mailbox until acked; Hub can wake a bot and drive its task even with no GUI running, and replays pending messages on reconnect
* **Wake & resume**: When a teammate message arrives, an idle main bot is woken immediately and a busy one gets a merged queued wake; pause takes effect at the next step boundary and resume continues the same run with its conversation intact, with a timeout that cancels stale runs
* **Safety boundary**: Only the main bot may control other bots; irreversible operations such as install/delete/pay/transfer require a second confirmation; private-key directories and sensitive files are refused for outbound sharing
* **All-in-One Mobile App — MaclawGo** (`mobilebot/`): A full-featured Flutter mobile client (Android / iOS / HarmonyOS NEXT) uniting **MBot collaboration, remote Agent control, a Doubao-style personal mobile AI assistant, and remote desktop** in one app. It shares the desktop Hub transcript for multi-bot tasks and bot rooms, remotely controls desktop and cloud Agents, serves as an everyday voice/chat mobile assistant (Markdown chat, image/file bubbles, ask cards and option chips, voice input, material upload, task status, activity feed, demo recording, goal tracking across health / relationships / finance / career, long-term preferences, model settings, quotas, and multi-account switching), and natively supports live remote desktop viewing (noVNC / H.264), wake, takeover, hand-back, and remote-control tasks

### Skydive — Talk While It Works the Foreground Window

Skydive is desktop voice-driven computer control: a toggle in the sidebar (below MBot) arms it and pressing again stops it. While armed it watches the foreground window and listens to the microphone, **starting to click, type, and scroll before you finish the sentence**. It runs under its own `skydive` owner, so it never cancels your current chat or coding task.

* **Voice-driven**: Local SenseVoice recognition, with its ASR prerequisites provisioned automatically on arm (the switch, plus a model download if missing); keep adding instructions as it works, or type follow-ups mid-task
* **Three-layer feedback**: Entry and controls stay in the main window; a small always-on-top work card shows status, waveform, transcript, and action captions; an on-screen ring marks where each action lands, so feedback stays visible even when the target app covers the main window
* **Safety boundary**: Only whitelisted computer-use actions, with payment, password, UAC, and credential screens blocked; moving the mouse or typing elsewhere hands control straight back, pause/stop and step caps still apply, and model speed, mouse speed, and custom instructions are tunable

### Enterprise Edition: Digital Workers

> **Replace repetitive positions with AI digital workers, running 24/7 to cut payroll cost and raise throughput.**

A digital worker is an AI-driven virtual position that accepts tasks, executes business processes, produces deliverables, and participates in enterprise IM/OA/CRM systems as an "employee". Two forms:

| Type | Role | Typical scenarios |
|------|------|-------------------|
| **Digital twin of a physical user** | AI twin for a real employee, inheriting permissions, knowledge, and habits | Routine automation, information desk, document/report generation, cross-system errands |
| **Cloud-native virtual employee** | Pure AI position with no human counterpart | Virtual reception & support, approval assistant, data entry & validation, knowledge base operator |

* **Routine automation**: Email triage and reply drafts, meeting minutes, daily/weekly reports, to-do tracking and reminders
* **Information desk**: Answers questions from knowledge base and history when the person is away
* **Document & report generation**: Analysis reports, project updates, and business documents from data sources and templates, sent to designated approvers
* **Cross-system errands**: Submits approvals, enters data, and queries status in OA/CRM/ERP via MCP/API
* **Virtual reception & support**: 24/7 customer intake, product Q&A, ticket creation over multiple channels
* **Approval assistant**: Expense validation, invoice verification, contract first-pass review, purchase comparison, escalated to a human for final approval
* **Knowledge operator**: Scans document libraries/Wiki/shared drives, updates indexes and quality scores

Deployment: `MaClawSrv` multi-tenancy (each digital worker is an Instance sharing tenant knowledge and configuration); IM binding to a dedicated WeCom/Feishu account; an admin workbench showing online status, execution records, and alerts; automatic escalation to a human when a request exceeds capability.

### Enterprise MIS Replacement — Agent Dynamic UI + Structured Data Management

One of MaClaw's ultimate goals is to **replace traditional enterprise MIS systems' fixed menus, pages, and forms with Agent + natural language interaction**. Users express intent through natural language, images, voice, or files; the system handles everything from understanding to structured persistence.

#### Agent Dynamic UI (AG-UI)

* **Multi-region workspace**: `maclaw.appview.v1` supports `main` / `side` / `nav` / `actions` regions with `workspace` / `record` / `report` / `tool` layouts
* **17 field types**: Text, number, boolean, select, multiselect, date, file, directory, plus `array_table`, `object_form`, `business_ref`, `user_ref`, `department_ref`, and `field_mapper`
* **Adapter auto-inference**: Generates UI adapters from Skill/Tool/MCP schemas, OpenAPI specs, and function signatures — standard Skills need no modification
* **Smart field extraction**: Extracts candidate values from natural language, attachments, images, and existing data; users only complete and confirm
* **Security-controlled**: All interfaces rendered from registered components and Schema whitelists — LLM cannot generate arbitrary frontend code or bypass validation, permissions, or approvals

#### Structured Data Management (MaClawDataSrv)

* **Business datasets**: Sales (customers/opportunities/orders), Finance (expenses/invoices/payments/vouchers), HR (employees/attendance/payroll), Legal (contracts), Procurement, Inventory, Fixed Assets
* **One-click templates**: 30+ enterprise MIS templates to create datasets and field definitions
* **Business action catalog**: Agent executes `expense_submit`, `order_upsert`, `contract_status_update`, etc. — never raw CRUD — with built-in validation, approval, and audit
* **Governance & approval**: Rules engine (amount thresholds, duplicate detection, required fields) + approval workflows (pending → approve/reject) + high-risk operation plans
* **Full audit trail**: Original input, Agent extraction, user modifications, final data, validation and approval results are all recorded
* **Multi-engine support**: Local SQLite (personal/small team) → PostgreSQL (team/enterprise), same API
* **Agent-friendly API**: `mis_data` / `mis_query` tools with dry-run pre-checks, capability discovery, and operation plans

| Dimension | Traditional MIS | MaClaw AG-UI + DataSrv |
|-----------|----------------|----------------------|
| **Entry point** | Fixed menu → page → form | Natural language → Agent understanding → dynamic UI |
| **Development cost** | Custom page per scenario | Schema declaration + Adapter auto-inference |
| **User barrier** | Training and memorized paths | Just speak naturally |
| **Data entry** | Manual field-by-field input | Agent auto-extracts, user confirms |
| **Extension** | Change code, database, pages | Add templates, Schemas, business action definitions |

### Knowledge Base (External Brain) — Structured Knowledge Engine

A full knowledge system built on SQLite that parses documents, web pages, and workflow outputs into structured knowledge. The GUI registers **24 `knowledge_*` tools** spanning retrieval, import, graphs, and quality maintenance.

* **Multi-format import**: PDF, Word, Excel, PPT, Markdown, plain text, EPUB/MOBI/AsciiDoc, `.eml`; native Office parsing (no local Word required); `read_document` also handles CAD (.dwg/.dxf) and 3D model (.glb/.gltf) structure
* **In-document image assets**: Embedded images extracted on import, searchable with `knowledge_image_search`
* **Web knowledge collection**: URL fetch, batch URLs, domain allow/block policies, `knowledge_discover_urls`
* **Three-layer structure**: Raw documents → DocumentNode hierarchy → Cards → Fact triples
* **Full-text + semantic search**: SQLite FTS5 (multi-language segmentation) + vector embeddings, with source/domain/label/quality filters
* **Knowledge & fact graphs**: `knowledge_fact_graph`, `knowledge_entity_profile`, `knowledge_topic_relevance`
* **Quality governance**: `knowledge_doctor`, `knowledge_health`, `knowledge_source_quality`, plus read-only maintenance plans and approved execution
* **Context Pack**: Automatic knowledge packing into the LLM context while working
* **Multi-tenant isolation**: Per-owner/tenant isolation in server deployments

**Relationship with Long-Term Memory**: The knowledge base is the "external brain" — documents and web knowledge you import. Long-term memory is the "internal brain" — preferences, habits, and project progress learned from conversations. Both work together.

### Long-Term Memory — It Remembers Everything

* **Semantic retrieval**: BM25 + vector dual indexing, with adaptive recall budgets, alias indexes, conflict handling, and diversity control
* **Full-text session search**: SQLite FTS5 index over all historical conversations with BM25 ranking and keyword highlighting
* **Automatic capture**: Workflow outputs (requirements docs, designs, task lists) are saved as long-term memory, surviving conversation truncation
* **Knowledge graph**: Related memories are linked into a structured network; bot-scope isolation is supported
* **Memory lifecycle**: Pin, archive, compress, and garbage collect — automatic quality management

### File Companion — Turn a Document into a Workspace

A separate Wails v3 window for working directly on an open PDF / Word / Excel / PPT / WPS / Markdown / HTML / LaTeX / EPUB / image / audio file:

* **Document library**: Folder grouping, default directory, resume reading; arXiv paper search and open
* **Deep PDF handling**: `pdf_read_pages`, `pdf_render_page`, `pdf_extract_images`, `pdf_restore`, `pdf_generate`; "Figure N" references in the text point back to the original images
* **Conversation & output**: Ask questions about the current file, append/save text, replace Office content, convert scans; export the chat to PDF/TeX or share it to the cloud
* **Collaboration**: Document sharing, notes, group sharing, and host transfer
* **Web & video companion**: Web page body extraction and notes with export; video notes anchored to frames

### Expert System — Role-Constrained Sessions

Switchable **Experts** (`guiapp/expert_*.go`) constrain behavior with role prompts plus capability tiers:

* **5 built-in experts**: Paper Polish, Paper Translation, PPT Maker, LaTeX Paper, Plugin Author (resettable to factory definitions)
* **Capability tiers**: `full` / `advisor` / `docs` / `office` / `custom`, limiting tools and skill risk levels (safe / elevated / dangerous)
* **Custom experts**: Create, edit, import/export packages; generate an expert definition from natural language; session-level overrides
* **Optimization & market**: Expert definition optimization and Hub-side expert store (built-ins are not pushed to Hub by default)

### Skill System — Unlimited Extension

* **Multiple formats**: YAML definitions, Markdown scripts, Claude SKILL.md format
* **Multi-step workflows**: Sequential execution, conditional branches, variable passing, output capture
* **Three-source market**: SkillHub (official), ClawHub (community), GitHub search and install
* **Security & governance**: Skill security scanning, quarantine, second confirmation for critical operations, lifecycle and backup, suites, evaluators
* **Self-evolution**: `craft_tool` generates one-off scripts that can become reusable skills after validation; maintenance plans are read-only until approved

### MCP & Tool Routing — Right Tool for the Task

* **MCP integration**: `list_mcp_tools`, `import_mcp_servers`, `call_mcp_tool`; Stdio and HTTP remote; SSRF guards, schema validation, tool filtering, and ready-state gating for MCP families
* **Three-layer intent understanding**: Layer 1 keyword rules (<1ms) → Layer 2 BM25 semantic retrieval (<5ms) → Layer 3 LLM multi-turn confirmation (10–30s); a pure-Go, CGO-free local small model (LocalHead over Qwen3 embeddings) can replace remote L3, with a shadow-mode comparison
* **Semantic trusted tool catalog**: 30+ `semantic_*` adapters published by capability/effect, with one-shot grant windows, scope validation, and invocation storage; the tool surface is assembled dynamically per task and authorization instead of being dumped on the model
* **Progressive disclosure**: Core tools stay available, low-frequency tools load via `discover_tool`
* **Feedback loop**: Success/failure/retry records feed back into routing decisions

### Self-Evolution — Automatic Capability Gap Filling

* **Gap detection**: Searches SkillHub for a matching skill when a task cannot be completed
* **Skill self-repair**: On failure, the LLM analyzes the error and patches the skill definition, persistently
* **Nudge system**: Suggests packaging a successful operation sequence into a reusable skill
* **Experience learning governance**: `experience_learning` inspects memory maintenance, routing evolution, tool recovery, and A2A discussion traces in read-only/draft mode — no destructive changes

### Documents, Mailbox, and Information Retrieval

* **Document read/write**: `read_document` auto-detects PDF / Word / Excel / PPT / EPUB / email; `read_excel` / `write_excel` (formulas and styles), `read_pptx`, `office write_pptx` (native editable PPTX with 21 themes × 10 layouts and charts), `preview_pptx`
* **PDF generation**: `generate_pdf` renders Markdown to PDF with `![caption](url)` images (public / local / data URL)
* **File delivery**: `send_file` / `send_to_im` / `open`; `archive` handles ZIP/TAR/GZ/BZ2/RAR in pure Go
* **Mailbox tools**: `mailbox_query` / `mailbox_send` / `mailbox_configure` / `mailbox_delete` / `mailbox_organize` over IMAP/POP3/SMTP — send/receive, reply/forward, attachment download, move and label; passwords go only to the system keyring, and send/delete both require confirmation
* **Web search / fetch**: `web_search` falls back to page scraping; `web_fetch` detects encoding, optionally renders JS, and supports `offset` continuation; `download_file` has an anti-bot escalation chain
* **Screenshots**: `screenshot` captures the desktop (optionally a specific display) and sends it to the user, including IM remote supervision

### Voice — ASR Transcription + TTS Playback

* **Local ASR (SenseVoice)**: Default `sensevoice-small-q8.gguf` (auto-downloaded to `~/.maclaw/models`) for IM voice and local audio; speaker diarization supported
* **Meeting minutes**: `asr` with `for_minutes=true` uses a map-reduce draft; `record_audio` provides a long-recording interface
* **Local TTS (Kokoro)**: `tts` synthesizes speech and sends an IM bubble / plays on desktop, `tts_local` plays locally only, `tts_render` only produces an audio artifact; multiple voices, automatic model unloading

### Schedules, Goals, Audit, and Behavior Tuning

* **Schedules**: Daily/weekly/monthly and one-off tasks in natural language, with IM delivery targets (including Lansenger group-name resolution); pause/resume/run-now/delete
* **Long-term goals (Goal)**: `goal` manages persistent goals with `token_budget`, `max_turns`, and acceptance criteria; created only when explicitly requested
* **Audit log**: Tool calls, file operations, and SSH commands are recorded; `query_audit_log` filters by time, tool, and risk level
* **Steering rules**: Markdown behavior rules with four injection modes (always / fileMatch / contextMatch / manual), two scopes (user / project), token budgeting, and 30-second hot reload

## Multi-Modal Interaction

| Mode | Description |
|------|-------------|
| **Desktop AI Assistant Panel** | Native GUI with streaming output, workflow previews, expert switching, file companion window, knowledge and settings |
| **Terminal TUI** | Command-line interface with chat, memory viewer, skill management, scrollbar, and streaming |
| **WeChat / Feishu / QQ / Telegram / Lansenger** | Local or Hub-bound IM; Lansenger supports group policy, @-gating, group knowledge sources, and file send |
| **Hub Remote Access** | Self-hosted Hub admin console and remote-session APIs for cross-device collaboration |
| **Cloud Agents** | Hub-provisioned cloud instances (session / coding) that run without your machine, with streaming view and resume from desktop or phone |
| **All-in-One Mobile App (MaclawGo)** | Full-featured Flutter mobile client (Android / iOS / HarmonyOS NEXT) uniting **MBot, remote Agent control, a Doubao-style mobile AI assistant, and remote desktop**: multi-bot rooms, desktop/cloud Agent orchestration, voice/chat assistant, and live remote desktop takeover |
| **Skydive** | Desktop voice control: talk while it clicks, types, and scrolls the foreground window, with an always-on-top work card and landing ring; its own owner, never interrupts the current task |
| **VS Code ACP** | Built-in ACP host and VS Code extension assets for the coding workbench |
| **Third-party device gateway** | Local HTTP gateway (default `127.0.0.1:18777`) for ESP32 and custom hardware (voice pairing, message poll) |
| **REST API (MaClawSrv)** | Multi-tenant REST service for external programs, automation platforms, and control planes |

The [Ins-maclaw](Ins-maclaw/) installer bootstraps three brands (maclaw / tigerclaw / metastaff) across Windows / macOS / Linux with package discovery, SHA-256 verification, and silent install.

## Execution Capabilities

### SSH Remote Management

Built-in SSH client for managing remote servers directly from conversation: up to 10 concurrent sessions with password/key/agent authentication; sync execution, background tasks, file upload/download; automatic sudo token management, shell responsiveness detection, and auto-cleanup on consecutive failures; operations are recorded.

### Browser Automation

Users see a single `browser` tool (about 30 actions) backed by Chrome DevTools Protocol:

* Sessions: start/stop/connect, multiple tabs, persistent or isolated profiles (keeping logins and cookies), domain allow/block lists
* Page actions: navigate, probe, observe, click, type, hover, press, dialog, select, scroll, extract, wait, expect
* **Three safety interactions**: `submit_secret` (passwords/OTPs typed by the user in a preview card, never into chat), `request_takeover` (CAPTCHA/QR/passkeys handed to a human), `confirm_order` (pre-payment confirmation with item, amount, and address)
* Batch work: sandboxed `script` (no cookies/storage/password reads), `skill_run`, `task_run`, `task_status`, `task_verify`; flow recording and scheduled replay; OCR via built-in native PP-OCRv6 (`tiny` / `small` / `medium` tiers)

### Desktop GUI Automation & Computer Use

Directly operate native desktop apps without a browser:

**GUI automation (`gui_*`)**: `gui_record_start` / `gui_record_stop` / `gui_replay`; `gui_click` / `gui_type` / `gui_screenshot` / `gui_list_displays` / `gui_observe` (element tree + OCR) / `gui_verify`

**Computer Use (`computer_*`, toggleable in settings)**: `computer_observe` / `computer_find` combine Accessibility, OmniParser (YOLO), and local PP-OCR for non-multimodal models; `computer_click` / `computer_type` / `computer_key` / `computer_scroll` / `computer_select` / `computer_drag` / `computer_focus` / `computer_wait` / `computer_done` / `computer_verify` / `computer_wait_until` / `computer_playbook`; includes an on-screen annotation layer, cross-window pointer refusal, stale-label refusal, and human handoff

### Software Development

* **Structured flow**: Requirements → design → task breakdown → per-task execution → acceptance (`coding` workflow); lightweight maintenance uses the three-phase `maintenance` workflow
* **Local / remote coding**: Choose a local directory or an SSH remote work directory in the requirements phase (password fields are sensitive and cleared after use)
* **Multiple tools**: Claude Code, Codex, OpenCode, CodeBuddy, iFlow, Kilo (`active_tool` config)
* **Coding SubAgent / workbench**: Independent-context coding executor; `.coding_workbench.json` sticky task state; ACP integration with VS Code
* **Parallel & swarm**: `parallel_execute` batches tasks (up to 5 tasks, concurrency 4); large tasks can be split across AI developers and merged
* **Remote coding session tools**: `list_sessions` / `send_input` / `get_session_output` / `interrupt_session` / `kill_session`

### Local Background Processes

`bash(background=true)` captures PID and log paths automatically; `async_wait` provides non-blocking status checks, blocking wait, and termination — symmetric with SSH background task management.

### Passthrough Tasks — One-Key Execution for Emergencies

Passthrough Tasks skip intent understanding and workflow orchestration to run pre-registered commands:

* **Pre-registered commands**: Script/executable + parameter templates (`${param}`), with auto/powershell/cmd/bash/python/node/direct runtimes
* **Parameters & confirmation**: Required/optional/default values; high-risk tasks default to `confirm_required=true`
* **Timeout & audit**: 120-second default; writes to the audit log; can be disabled without deleting the definition
* **Entry split**: Desktop / IM slash command `/run <name> ...` executes; `/runctl` and the `passthrough_task` tool manage the registry (**they do not run scripts**)

| Scenario | Example command |
|----------|-----------------|
| Emergency server restart | `/run restart-nginx --confirm` |
| Database backup | `/run backup-db --target=production --confirm` |
| Deployment rollback | `/run rollback --version=v2.3.1 --confirm` |
| Export a registered command to IM | `/runctl export backup-db` |

## Hub & HubCenter — Remote Collaboration Substrate

[Hub](hub/) and [HubCenter](hubcenter/) are a two-tier self-hosted service: **HubCenter answers "which Hub should this user go to?"** (discovery, registration, routing, platform governance), while **Hub answers "who is this user?"** (identity, devices, sessions, tasks, messages). In short: Center routes, Hub owns identity and business.

**HubCenter**

* Hub registration and heartbeat status, email confirmation; a Hub can configure multiple Center URLs and pick by quality
* Entry resolution: invitation-code routes first, then bound users, administrators, domain/enterprise-email domains, and finally public registration policy
* Platform governance: email/IP blocklists, user dashboards, cross-Hub user and domain migration, registration policies
* Three-node HA: signed peer requests, dispatch leases, op log + entity-head snapshots, automatic pruning and vacuum

**Hub**

* **Identity & devices**: Email/phone verification codes (email / phone / mixed), admin-approved pending logins, WeChat mini-program login, third-party QR authorization; global and tenant admins, with tokens invalidated when a tenant is disabled; machine tokens stored only as hashes, viewer tokens valid 30 days
* **IM routing**: Hub-native Feishu (webhook + cards + auto-enrollment), WeCom (WebSocket), QQ Bot (WebSocket), DingTalk (Stream); desktop gateways carry WeChat, Telegram, Lansenger, and third-party devices; unified capability declarations, per-target response shaping, voice-primary detection, content auditing, rate limiting, and circuit breakers
* **Bots & digital workers**: A bot is one MaClawSrv instance owned by a user; desktop modes (isolated / shared / none), node pinning, four-role LLM configuration (foreground / background / computer use / grounder), quotas and free credits, pause/resume, cross-bot delegation and rooms
* **Cloud instance dispatch**: Provision and manage cloud Agents, deliver models and node selection, heartbeat and turn ledger, quotas inherited by global/department/user (default max 3 instances and 1 concurrent turn each); forwards remote-control ops to MaClawSrv
* **Remote control**: Grants model (view / operate, 7-day invites, accept/reject/revoke), task operation codes (list dirs, send message, stop, pin, fetch file), SSE streaming, attachments written directly into the target task directory, and cross-Hub federation
* **Cloud workspace**: A multi-machine sync workspace separate from cloud Agents — leases, manifest/blob delta sync, snapshots, shares, audit, and task binding
* **Organization governance**: Org tree with inherited group policies — file/image egress, sandbox, network levels and allowlists, skill source allowlists — delivered to desktops via heartbeat
* **Admin console**: Overview, tenants, governance, machines, IM, bots, virtual employees, cloud Agents, knowledge, LLM providers, model services, security, approval roles, marketplace, invitation codes, usage, notifications, and failure logs

Desktop agents can also use `switch_llm_provider`, `set_nickname` (Hub group nickname), and `im_message` to push text/files to IM targets; A2A group discussion (`corelib/a2a` + desktop `group_discussion`) supports multi-agent consultation, invitations, and majority/unanimous decision policies.

## Hardware Companion & Third-Party Device Gateway

* **Third-party gateway**: When enabled on the desktop, it listens on a local port (default `127.0.0.1:18777`) for device pairing (including voice pairing with SenseVoice digit extraction), message polling, and media exchange; [maclaw-cli](maclaw-cli/) is its HTTP client
* **ClawMate / ESP32**: [ClawMateMaker](ClawMateMaker/) flashes and diagnoses ESP32-S3 firmware; [iot-agentos](iot-agentos/) is device firmware (Wi-Fi provisioning, six-code pairing, voice commands, streaming meeting recording); [buddy](buddy/) is another ESP32-S3 companion firmware plus a host service (task-state frames, double-tap to confirm an approval gate)
* **Protocol constraints**: The flashing tool only accepts signed release packages and nonce-bound `protocol:2` runtime identity auto-matching (see ClawMateMaker docs)

## Quick Start

### Getting Started After Installation

| Step | Content | Description |
|------|---------|-------------|
| **Register** | Email or phone verification code | The default free-trial onboarding is just this step; complete registration to enable remote collaboration |
| **Configure AI (optional)** | Pick an LLM provider | Appears in onboarding when the free trial is off or in offline mode; enter an API key and test connectivity; OAuth and free trial are also supported |
| **Choose a mode** | Pro / Simple | Switchable at any time in Settings |
| **Bind IM (optional)** | Settings → IM channels, scan to bind WeChat and others | Not part of first-run onboarding; then talk to MaClaw from IM at any time |

### Run

* Windows: `MaClaw.exe`
* macOS: `MaClaw.app`
* Linux: `MaClaw-x86_64-u2404.AppImage` / `MaClaw-x86_64-u2604.AppImage` (Ubuntu 24.04 / 26.04, WebKit 4.1). CI artifacts bundle WebKit, so remote hosts need not install `libwebkit2gtk`. See [build/linux/README.md](build/linux/README.md).
* Terminal: `maclaw-tui`

The first launch detects the environment and installs missing components automatically.

## MaClawSrv — REST Agent Service

[MaClawSrv](MaClawSrv/) is the multi-tenant REST entry point that exposes the same Agent kernel over HTTP; it can be seen as a "headless MaClaw GUI".

**Key features**:

* **Multi-tenant isolation**: `tenant → user` hierarchy; a user can run multiple instances sharing configuration, memory, skills, and MCP state
* **Security first**: Admin and user auth layers; startup requires `MACLAW_ADMIN_SECRET` ≥24 chars and `MACLAW_TOKEN_SECRET` ≥32 chars; loopback-only by default, with TLS required for non-loopback addresses; local bash/SSH are off by default and need explicit opt-in with a tenant/user
* **Complete API coverage**: Admin console, Instance/Session/Message/Run, Skill/MCP lifecycle, async Jobs, Usage/Audit/Dashboard, knowledge base, cloud Agents, commitments (pause/resume), hardware devices, IM audit, and more
* **Observability & ops**: `/metrics`, `/admin`, `/app`, support bundles, snapshots, runtime GC/profiles, sandbox profile detection and rollback

```bash
export MACLAW_ADMIN_SECRET="your-admin-secret-at-least-24-chars"
export MACLAW_TOKEN_SECRET="your-token-secret-at-least-32-chars"
go run ./MaClawSrv
```

**API docs**:

| Document | Description |
|----------|-------------|
| [README](MaClawSrv/README.md) | Positioning, API groups, security model, data layout |
| [API Manual (Chinese)](MaClawSrv/API_MANUAL.zh-CN.md) | Full field-level reference with auth, pagination, and error model |
| [API Manual (English)](MaClawSrv/API_MANUAL.md) | English API manual |
| [5-minute quickstart (Chinese)](MaClawSrv/QUICKSTART.zh-CN.md) | Shortest usable path |
| [Quickstart (English)](MaClawSrv/QUICKSTART.md) | English quickstart |
| [Gap Analysis](MaClawSrv/GAP_ANALYSIS.zh-CN.md) | Implemented capabilities and remaining gaps |
| OpenAPI | `GET /openapi.json` once the service is running |

## MaClawDataSrv — Structured Data Service

[datasrv](datasrv/) is an independently buildable module (`maclaw-data-srv`) implementing the enterprise MIS data substrate: SQLite storage, business actions and governance, HTTP API, OpenAPI, and an embedded Web Console. It listens on `127.0.0.1:18180` by default; the Windows installer can register it as a system service. See [datasrv/README.md](datasrv/README.md).

## License (Dual License)

* **Open source use**: Free for open-source projects (GPL license)
* **Commercial use**: Contact for a free commercial license at **znsoft@163.com** (MaClaw Commercial License V1.0)

## About

* **Author**: Dr. Daniel, PhD in Artificial Intelligence and Large Language Models
* **GitHub**: [RapidAI/MaClaw](https://github.com/rapidai/maclaw)
* **Product site**: [maclaw.top](https://maclaw.top)

---
*This tool is only a configuration management aid; please ensure compliance with each model provider's terms of service.*
