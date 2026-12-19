package guiapp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/pyenv"
	"github.com/RapidAI/CodeClaw/corelib/security"
	cskill "github.com/RapidAI/CodeClaw/corelib/skill"
	coretool "github.com/RapidAI/CodeClaw/corelib/tool"
)

const (
	craftRegisterPolicyAuto   = "auto"
	craftRegisterPolicyManual = "manual"
)

type craftRuntimeAvailability struct {
	Python     string
	Node       string
	Bash       string
	PowerShell string
}

type craftToolRequest struct {
	Task                     string
	OriginalTask             string
	UserPrompt               string
	Instructions             string
	Language                 string
	RuntimeLanguage          string
	WorkingDir               string
	ExpectedArtifacts        []string
	VerificationMode         string
	RegisterPolicy           string
	SkillName                string
	Timeout                  int
	MaxAttempts              int
	ExtraEnv                 map[string]string
	SaveAsSkill              bool
	ShouldAutoRegister       bool
	OmitWorkingDirFromPrompt bool
	MinimalEnv               bool
	// OutputRuneLimit raises the execution-output cap. Zero keeps the
	// historical 4096-byte cap used by ordinary craft_tool calls.
	OutputRuneLimit int
	// DiscardScript deletes the generated file after it runs. Companion
	// extraction is one-shot and must not leave a script in the data directory.
	DiscardScript bool
}

type craftAttemptResult struct {
	ScriptPath          string
	Script              string
	Language            string
	Output              string
	ExecErr             error
	VerificationStatus  craftVerificationStatus
	VerificationMessage string
	ArtifactPath        string
	Attempts            int
}

var (
	craftToolGenerateScriptFn = generateScript
	craftToolExecuteScriptFn  = executeScript
)

// craftedToolsDir returns the directory for storing crafted tool scripts.
func craftedToolsDir() string {
	return filepath.Join(corelib.MaclawDataDir(), "crafted_tools")
}

// toolCraftTool is the implementation of the "craft_tool" tool.
// It uses the LLM to generate a script that solves the described task,
// executes it, and optionally registers it as a reusable Skill.
func (h *IMMessageHandler) toolCraftTool(args map[string]interface{}, onProgress coretool.ProgressCallback) string {
	return h.toolCraftToolWithContext(context.Background(), args, onProgress)
}

func (h *IMMessageHandler) toolCraftToolWithContext(ctx context.Context, args map[string]interface{}, onProgress coretool.ProgressCallback) string {
	if ctx == nil {
		ctx = context.Background()
	}
	args = bindCraftWorkingDir(h, args)
	output, err := executeCraftToolCoreWithContext(ctx, h.app, h.client, args, onProgress)
	if err != nil && strings.TrimSpace(output) == "" {
		return err.Error()
	}
	return output
}

func normalizeCraftToolArgs(args map[string]interface{}) (map[string]interface{}, error) {
	normalized := make(map[string]interface{}, len(args)+2)
	for k, v := range args {
		normalized[k] = v
	}
	task := strings.TrimSpace(stringVal(normalized, "task"))
	instructions := craftInstructionText(normalized)
	if instructions != "" {
		normalized["instructions"] = instructions
	}
	userPrompt := strings.TrimSpace(stringVal(normalized, "user_prompt"))
	if task == "" {
		task = composeCraftTask(userPrompt, instructions)
	} else if userPrompt != "" && instructions != "" && task == instructions {
		task = composeCraftTask(userPrompt, instructions)
	} else if instructions != "" && !strings.Contains(task, instructions) {
		task = composeCraftTask(task, instructions)
	}
	if task == "" {
		return nil, fmt.Errorf("missing task parameter")
	}
	normalized["task"] = task
	artifacts := normalizeCraftArtifactList(normalized["expected_artifacts"])
	if output := strings.TrimSpace(stringVal(normalized, "output")); output != "" {
		task = strings.TrimSpace(task + "\n\n必须把最终生成文件写到这个精确路径：" + output + "\n不要写到其他默认目录。")
		normalized["expected_artifacts"] = appendUniqueArtifacts(artifacts, output)
	} else if len(artifacts) > 0 {
		normalized["expected_artifacts"] = artifacts
	}
	normalized["task"] = task
	return normalized, nil
}

func craftInstructionText(params map[string]interface{}) string {
	for _, key := range []string{"instructions", "instruction", "skill_instructions"} {
		if value := strings.TrimSpace(stringVal(params, key)); value != "" {
			return value
		}
	}
	return ""
}

func composeCraftTask(userPrompt, instructions string) string {
	userPrompt = strings.TrimSpace(userPrompt)
	instructions = strings.TrimSpace(instructions)
	switch {
	case userPrompt != "" && instructions != "":
		return "User request:\n" + userPrompt + "\n\nSkill instructions:\n" + instructions
	case userPrompt != "":
		return userPrompt
	default:
		return instructions
	}
}

func normalizeCraftArtifactList(raw interface{}) []string {
	switch typed := raw.(type) {
	case []string:
		return appendUniqueArtifacts(nil, typed...)
	case []interface{}:
		values := make([]string, 0, len(typed))
		for _, item := range typed {
			if str, ok := item.(string); ok {
				values = append(values, str)
			}
		}
		return appendUniqueArtifacts(nil, values...)
	case string:
		return appendUniqueArtifacts(nil, typed)
	default:
		return nil
	}
}

func appendUniqueArtifacts(base []string, artifacts ...string) []string {
	seen := make(map[string]struct{}, len(base)+len(artifacts))
	result := make([]string, 0, len(base)+len(artifacts))
	for _, item := range append(base, artifacts...) {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		result = append(result, trimmed)
	}
	if len(result) == 0 {
		return nil
	}
	return result
}

func boolArg(args map[string]interface{}, key string, fallback bool) bool {
	if v, ok := boolArgPresent(args, key); ok {
		return v
	}
	return fallback
}

func intArg(args map[string]interface{}, key string, fallback int) int {
	if args == nil {
		return fallback
	}
	switch v := args[key].(type) {
	case int:
		return v
	case int32:
		return int(v)
	case int64:
		return int(v)
	case float64:
		return int(v)
	case string:
		if parsed, err := parseCraftInt(v); err == nil {
			return parsed
		}
	}
	return fallback
}

func floatArg(args map[string]interface{}, key string, fallback float64) float64 {
	if args == nil {
		return fallback
	}
	switch v := args[key].(type) {
	case float32:
		return float64(v)
	case float64:
		return v
	case int:
		return float64(v)
	case int32:
		return float64(v)
	case int64:
		return float64(v)
	case string:
		var parsed float64
		if _, err := fmt.Sscanf(strings.TrimSpace(v), "%f", &parsed); err == nil {
			return parsed
		}
	}
	return fallback
}

func parseCraftInt(raw string) (int, error) {
	var value int
	_, err := fmt.Sscanf(strings.TrimSpace(raw), "%d", &value)
	if err != nil {
		return 0, err
	}
	return value, nil
}

func executeCraftToolCore(app *App, client *http.Client, args map[string]interface{}, onProgress coretool.ProgressCallback) (string, error) {
	return executeCraftToolCoreWithContext(context.Background(), app, client, args, onProgress)
}

func executeCraftToolCoreWithContext(ctx context.Context, app *App, client *http.Client, args map[string]interface{}, onProgress coretool.ProgressCallback) (string, error) {
	normalizedArgs, err := normalizeCraftToolArgs(args)
	if err != nil {
		return "", err
	}
	if app == nil {
		return "", fmt.Errorf("app not initialized")
	}
	cfg := app.GetMaclawLLMConfig()
	providerName := cfg.ProviderName
	providerURL := cfg.URL
	requestTimeout := time.Duration(cfg.EffectiveTimeoutSec()) * time.Second
	if requestTimeout <= 0 {
		requestTimeout = 60 * time.Second
	}
	// Client.Timeout covers connect, headers, and the whole body. A live SSE
	// script generation has no wall-clock cap after headers; the same duration
	// is time-to-first-byte on the transport. The nil-caller client is reused
	// for one header budget so the keep-alive pool survives this call.
	// Callers that pass their own client, including the chat client and
	// httptest, keep it.
	if client == nil {
		client = newCraftScriptHTTPClient(requestTimeout)
	}

	runtimes := detectAvailableScriptRuntimes()
	request := buildCraftToolRequest(normalizedArgs, runtimes)
	sendProgress := func(text string) {
		if onProgress != nil {
			onProgress(text)
		}
	}

	if request.RuntimeLanguage == "" {
		result := buildCraftFailureResult(request, craftAttemptResult{
			Language:            request.Language,
			VerificationStatus:  craftVerificationRuntimeMissing,
			VerificationMessage: "未找到可用脚本运行时，请显式指定 language 或安装 python/node/bash/powershell。",
		}, providerName, providerURL)
		return result, fmt.Errorf("no runtime available for craft_tool")
	}

	attempts := request.MaxAttempts
	if attempts <= 0 {
		attempts = 2
	}
	if attempts > 3 {
		attempts = 3
	}
	// Bind returns a new context and does not mutate this one. Generation,
	// the attempt gate, scan, and execute share the returned context. A bind
	// that stays inside generateScript leaves this ctx unowned, so the script
	// is not lifted after the route deadline.
	ctx = bindCraftScriptRouteDeadline(ctx)

	var lastAttempt craftAttemptResult
	for attempt := 1; attempt <= attempts; attempt++ {
		// The caller context is the route budget for model calls. Once it has
		// ended, another generation fails immediately and would replace the
		// script, scan, or execution result already recorded.
		if !craftAnotherGenerationAllowed(ctx, attempt) {
			log.Printf("[craft_tool] caller context ended (%v); keeping attempt %d and not starting another script generation", ctx.Err(), attempt-1)
			break
		}
		request.Language = request.RuntimeLanguage
		if attempt == 1 {
			sendProgress(fmt.Sprintf("正在分析任务并生成脚本（第 %d/%d 次）...", attempt, attempts))
		} else {
			sendProgress(fmt.Sprintf("首次执行未通过，正在基于错误信息修复脚本（第 %d/%d 次）...", attempt, attempts))
		}
		script, genErr := generateScriptWithContext(ctx, cfg, request, runtimes, lastAttempt, client)
		if truncated, ok := genErr.(*craftTruncatedScriptError); ok && truncated != nil {
			// Same pre-run rejection as a language mismatch: keep the partial
			// text for the repair prompt, and do not save or execute it.
			lastAttempt = craftAttemptResult{
				Script:              truncated.script,
				Language:            request.Language,
				Attempts:            attempt,
				VerificationStatus:  craftVerificationExecutionFailed,
				VerificationMessage: truncated.Error(),
			}
			if !shouldRetryCraftAttempt(request, lastAttempt, attempt, attempts) {
				break
			}
			continue
		}
		if genErr != nil {
			lastAttempt = craftAttemptResult{Language: request.Language, Attempts: attempt, VerificationStatus: craftVerificationExecutionFailed, VerificationMessage: genErr.Error()}
			break
		}
		if strings.TrimSpace(script) == "" {
			lastAttempt = craftAttemptResult{Language: request.Language, Attempts: attempt, VerificationStatus: craftVerificationExecutionFailed, VerificationMessage: "LLM 未能生成有效脚本"}
			break
		}
		if request.MinimalEnv && fileCompanionCraftScriptEscapes(script) {
			lastAttempt = craftAttemptResult{
				Script:              script,
				Language:            request.Language,
				Attempts:            attempt,
				VerificationStatus:  craftVerificationExecutionFailed,
				VerificationMessage: "脚本只能读取 FILE_COMPANION_DOCUMENT 指向的文档副本，不能走到上级目录，不能启动别的程序，也不能访问网络。请改成只读这个副本，并把结果打印到 stdout。",
			}
			if !shouldRetryCraftAttempt(request, lastAttempt, attempt, attempts) {
				break
			}
			continue
		}
		if languageErr := validateCraftScriptLanguage(script, request.Language); languageErr != nil {
			lastAttempt = craftAttemptResult{
				Script:              script,
				Language:            request.Language,
				Attempts:            attempt,
				VerificationStatus:  craftVerificationExecutionFailed,
				VerificationMessage: languageErr.Error(),
			}
			if !shouldRetryCraftAttempt(request, lastAttempt, attempt, attempts) {
				break
			}
			continue
		}

		sendProgress("Security scanning generated script before execution...")
		var (
			report     *cskill.ScanReport
			scanErr    error
			scriptPath string
			saveErr    error
			output     string
			execErr    error
		)
		func() {
			// The route deadline may already have fired while the model was
			// still writing. Scan and the script keep the caller's stop, and
			// the script keeps its own timeout. A live parent stays in place
			// so the remaining skill time still caps the script.
			scriptCtx, releaseScriptCtx := llm.ContinueAfterOwnedRouteDeadline(ctx)
			defer releaseScriptCtx()
			report, scanErr = scanCraftedScriptBeforeExecution(scriptCtx, app, request.OriginalTask, script, request.Language, sendProgress)
			if scanErr != nil {
				return
			}
			sendProgress("Saving generated script...")
			scriptPath, saveErr = saveScript(script, request.Language, request.OriginalTask)
			if saveErr != nil {
				return
			}
			if backgroundTaskRenews(scriptCtx) {
				sendProgress(formatCraftRenewingExecutionProgress(request.Language, attempt, attempts, request.Timeout))
			} else {
				sendProgress(formatCraftExecutionProgress(request.Language, attempt, attempts, request.Timeout))
			}
			output, execErr = executeScriptWithContext(withScriptProgressCallback(scriptCtx, sendProgress), scriptPath, request.Language, request.WorkingDir, request.Timeout, runtimes, request.ExtraEnv, request.MinimalEnv)
		}()
		if scanErr != nil {
			lastAttempt = craftAttemptResult{Language: request.Language, Script: script, Attempts: attempt, VerificationStatus: craftVerificationExecutionFailed, VerificationMessage: scanErr.Error()}
			if app != nil {
				app.emitSkillInstallProgress(generateSkillName(request.OriginalTask), "blocked", "Crafted script blocked before execution by security scan.", report)
			}
			break
		}
		if saveErr != nil {
			lastAttempt = craftAttemptResult{Language: request.Language, Attempts: attempt, VerificationStatus: craftVerificationExecutionFailed, VerificationMessage: saveErr.Error()}
			break
		}
		lastAttempt = craftAttemptResult{
			ScriptPath: scriptPath,
			Script:     script,
			Language:   request.Language,
			Output:     output,
			ExecErr:    execErr,
			Attempts:   attempt,
		}
		craftDiscardScript(request, &lastAttempt)
		verification := verifyCraftExecution(request, lastAttempt)
		lastAttempt.VerificationStatus = verification.VerificationStatus
		lastAttempt.VerificationMessage = verification.VerificationMessage
		lastAttempt.ArtifactPath = verification.ArtifactPath
		if verification.VerificationStatus == craftVerificationPassed {
			result := buildCraftSuccessResult(app, request, lastAttempt, sendProgress)
			return result, nil
		}
		if !shouldRetryCraftAttempt(request, lastAttempt, attempt, attempts) {
			break
		}
	}

	result := buildCraftFailureResult(request, lastAttempt, providerName, providerURL)
	return result, fmt.Errorf("%s", firstNonEmptyCraftText(lastAttempt.VerificationMessage, "craft_tool execution failed"))
}

func formatCraftExecutionProgress(language string, attempt, attempts, timeout int) string {
	if timeout > 0 {
		return fmt.Sprintf("正在执行脚本（%s，第 %d/%d 次，最长等待 %ds）...", language, attempt, attempts, timeout)
	}
	return fmt.Sprintf("正在执行脚本（%s，第 %d/%d 次）...", language, attempt, attempts)
}

func formatCraftRenewingExecutionProgress(language string, attempt, attempts, timeout int) string {
	return fmt.Sprintf("正在执行脚本（%s，第 %d/%d 次，有状态则续期，连续 %ds 无进展则停止）...", language, attempt, attempts, craftRenewQuietSeconds(timeout))
}

func craftRenewQuietSeconds(timeout int) int {
	if timeout <= 0 {
		return craftToolMaxTimeout
	}
	return timeout
}

// bindCraftWorkingDir runs the script in the same directory bash and office
// use. An empty working_dir used to fall through to the desktop default
// (~/.maclaw/workspace), so a picture landed outside the task folder and the
// 产出物 scan never saw it. An explicit directory, including the companion
// scratch dir, stays as given.
func bindCraftWorkingDir(h *IMMessageHandler, args map[string]interface{}) map[string]interface{} {
	if args == nil {
		args = map[string]interface{}{}
	}
	ownerID := ""
	if h != nil {
		ownerID = h.consumeRuntimePolicyOwnerIDFromToolArgsOrCurrent(args)
	}
	// "." is the process directory, not the task workspace. Treating it as
	// explicit put the script back outside the folder the 产出物 scan reads.
	if h == nil || !craftWorkingDirUnset(stringVal(args, "working_dir")) {
		return args
	}
	dir := strings.TrimSpace(h.resolveToolWorkDirForOwner("", ownerID))
	if dir == "" {
		return args
	}
	args["working_dir"] = dir
	return args
}

func craftWorkingDirUnset(dir string) bool {
	return filepath.Clean(strings.TrimSpace(dir)) == "."
}

func buildCraftToolRequest(args map[string]interface{}, runtimes craftRuntimeAvailability) craftToolRequest {
	userPrompt := strings.TrimSpace(stringVal(args, "user_prompt"))
	originalTask := strings.TrimSpace(firstNonEmptyCraftText(userPrompt, stringVal(args, "task"), stringVal(args, "instructions")))
	request := craftToolRequest{
		Task:                     strings.TrimSpace(stringVal(args, "task")),
		OriginalTask:             originalTask,
		UserPrompt:               userPrompt,
		Instructions:             strings.TrimSpace(stringVal(args, "instructions")),
		Language:                 strings.TrimSpace(stringVal(args, "language")),
		WorkingDir:               strings.TrimSpace(stringVal(args, "working_dir")),
		ExpectedArtifacts:        normalizeCraftArtifactList(args["expected_artifacts"]),
		VerificationMode:         strings.TrimSpace(stringVal(args, "verification_mode")),
		RegisterPolicy:           strings.TrimSpace(stringVal(args, "register_policy")),
		SkillName:                strings.TrimSpace(stringVal(args, "skill_name")),
		Timeout:                  resolveCraftToolTimeout(args, originalTask),
		MaxAttempts:              intArg(args, "max_attempts", 2),
		ExtraEnv:                 cskill.ExtractRunExtraEnvFromArgs(args),
		SaveAsSkill:              boolArg(args, "save_as_skill", true),
		OmitWorkingDirFromPrompt: boolArg(args, "omit_working_dir_from_prompt", false),
		MinimalEnv:               boolArg(args, "minimal_env", false),
		OutputRuneLimit:          craftOutputRuneLimit(args),
		DiscardScript:            boolArg(args, "discard_script", false),
	}
	if request.RegisterPolicy == "" {
		request.RegisterPolicy = craftRegisterPolicyAuto
	}
	request.RuntimeLanguage = chooseCraftLanguage(request, runtimes)
	request.ShouldAutoRegister = shouldAutoRegisterCraftRequest(request)
	return request
}

func chooseCraftLanguage(request craftToolRequest, runtimes craftRuntimeAvailability) string {
	explicit := strings.ToLower(strings.TrimSpace(request.Language))
	if explicit != "" {
		if runtimeSupportedForLanguage(explicit, runtimes) {
			return explicit
		}
		return ""
	}
	return detectScriptLanguageWithRuntime(request.Task, runtimes)
}

func runtimeSupportedForLanguage(language string, runtimes craftRuntimeAvailability) bool {
	switch normalizeCraftLanguageKind(language) {
	case craftLanguagePython:
		return runtimes.Python != ""
	case craftLanguageNode:
		return runtimes.Node != ""
	case craftLanguagePowerShell:
		return runtimes.PowerShell != ""
	default:
		return runtimes.Bash != "" || runtimes.PowerShell != ""
	}
}

func shouldAutoRegisterCraftRequest(request craftToolRequest) bool {
	if !request.SaveAsSkill {
		return false
	}
	if strings.EqualFold(request.RegisterPolicy, craftRegisterPolicyManual) {
		return false
	}
	if len(request.ExpectedArtifacts) > 0 {
		return false
	}
	if strings.TrimSpace(request.Instructions) != "" && strings.TrimSpace(request.Language) == "" {
		return false
	}
	return true
}

// automaticCraftSkillMutationAllowed is the authorization boundary for the
// craft_tool success path.  A tool call is initiated by the model, rather than
// by a dedicated lifecycle confirmation UI, so save_as_skill=true must not
// turn into a durable definition write merely because the argument was
// omitted or inferred.  Keep this aligned with automatic experience
// extraction: the persisted operator choice (skill evolution is on by
// default since 2026-12-19; an explicit false is the opt-out) and the process
// kill switch are checked immediately before registration.
func automaticCraftSkillMutationAllowed(app *App) error {
	if app == nil || app.skillExecutor == nil {
		return fmt.Errorf("automatic crafted skill mutation is not configured")
	}
	if cskill.EvolutionEnvDisabled() {
		return fmt.Errorf("automatic crafted skill mutation is disabled by environment")
	}
	cfg, err := app.LoadConfig()
	if err != nil {
		return fmt.Errorf("automatic crafted skill mutation blocked: load skill evolution config: %w", err)
	}
	if !cfg.IsSkillEvolutionEnabled() {
		return fmt.Errorf("automatic crafted skill mutation is disabled")
	}
	return nil
}

func detectAvailableScriptRuntimes() craftRuntimeAvailability {
	runtimes := craftRuntimeAvailability{
		Python:     detectCraftPythonRuntime(),
		Node:       firstAvailableLookPath("node"),
		Bash:       craftBashPath(),
		PowerShell: firstAvailableLookPath("powershell", "pwsh"),
	}
	return runtimes
}

// detectCraftPythonRuntime resolves the same private Python managed by MaClaw
// before considering the shell PATH. Windows commonly exposes only the
// Microsoft Store python.exe alias on PATH; treating that alias as a runtime
// made craft_tool report "python runtime not found" even though the bundled
// interpreter under ~/.maclaw/python was ready.
func detectCraftPythonRuntime() string {
	if managed := pyenv.Detect(); managed.Available && managed.IsPrivate && strings.TrimSpace(managed.PythonPath) != "" {
		return managed.PythonPath
	}
	python := firstAvailableLookPath("python3", "python")
	if runtime.GOOS == "windows" && python != "" {
		return resolveWindowsPythonPath(python)
	}
	return python
}

// resolveWindowsPythonPath ensures the Python path is an absolute path that
// works in any shell (cmd.exe, sh.exe, PowerShell). On Windows, exec.LookPath
// may return a relative name like "python" that only resolves in cmd.exe's PATH
// but not in Git Bash. This function uses `cmd /c where python` to find the
// real absolute path, filtering out Microsoft Store stubs.
func resolveWindowsPythonPath(lookPathResult string) string {
	// If already absolute, just filter out Store stubs.
	if filepath.IsAbs(lookPathResult) {
		if strings.Contains(strings.ToLower(lookPathResult), "windowsapps") {
			// Store stub — try to find real python via cmd /c where
			return findRealPythonViaCMD()
		}
		return lookPathResult
	}
	// Relative name (e.g. "python") — resolve to absolute via cmd /c where.
	absPath := findRealPythonViaCMD()
	if absPath != "" {
		return absPath
	}
	return lookPathResult // fallback to whatever LookPath found
}

// findRealPythonViaCMD uses `cmd /c where python` to discover the absolute
// path of the Python executable. This works even when the current shell is
// Git Bash (sh.exe) whose PATH doesn't include the Python install directory.
// Filters out Microsoft Store stubs (WindowsApps).
// Result is cached via sync.OnceValue to avoid spawning subprocesses on every call.
var findRealPythonViaCMD = sync.OnceValue(func() string {
	if runtime.GOOS != "windows" {
		return ""
	}
	// Try python3 first, then python
	for _, name := range []string{"python3", "python"} {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		cmd := exec.CommandContext(ctx, "cmd", "/c", "where", name)
		hideCommandWindow(cmd)
		out, err := cmd.Output()
		cancel()
		if err != nil {
			continue
		}
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			p := strings.TrimSpace(line)
			if p == "" {
				continue
			}
			// Skip Microsoft Store stub
			if strings.Contains(strings.ToLower(p), "windowsapps") {
				continue
			}
			// Verify it's a real executable
			if _, err := os.Stat(p); err == nil {
				log.Printf("[craft_tool] resolved Python path via cmd /c where: %s", p)
				return p
			}
		}
	}
	return ""
})

func craftBashPath() string {
	if runtime.GOOS == "windows" {
		path, err := resolveUnixShell()
		if err != nil {
			return ""
		}
		return path
	}
	return firstAvailableLookPath("bash")
}

func firstAvailableLookPath(names ...string) string {
	for _, name := range names {
		if path, err := exec.LookPath(name); err == nil {
			return path
		}
	}
	return ""
}

func generateScript(cfg corelib.MaclawLLMConfig, request craftToolRequest, runtimes craftRuntimeAvailability, previous craftAttemptResult, client *http.Client) (string, error) {
	return generateScriptWithContext(context.Background(), cfg, request, runtimes, previous, client)
}

var craftToolRetryInitialBackoff = 2 * time.Second

func generateScriptWithContext(ctx context.Context, cfg corelib.MaclawLLMConfig, request craftToolRequest, runtimes craftRuntimeAvailability, previous craftAttemptResult, client *http.Client) (string, error) {
	ctx = bindCraftScriptRouteDeadline(ctx)
	sysPrompt := buildCraftSystemPrompt(request, runtimes, previous)
	userPrompt := buildCraftUserPrompt(request, previous)
	messages := []interface{}{
		map[string]string{"role": "system", "content": sysPrompt},
		map[string]string{"role": "user", "content": userPrompt},
	}
	requestTimeout := time.Duration(cfg.EffectiveTimeoutSec()) * time.Second

	// Bug #2 fix: Retry with exponential backoff on HTTP 429 (rate limit).
	// This prevents craft_tool from failing immediately when the LLM API
	// returns a rate limit error, which is common when multiple skills
	// are executed in quick succession.
	const maxRetries = 3
	backoff := craftToolRetryInitialBackoff
	if backoff <= 0 {
		backoff = 2 * time.Second
	}
	var lastErr error
	isCode1234 := false
	for retry := 0; retry <= maxRetries; retry++ {
		if retry > 0 {
			if isCode1234 {
				log.Printf("[craft_tool] 智谱 code:1234 网络错误, retrying in %v (attempt %d/%d)", backoff, retry+1, maxRetries+1)
			} else {
				log.Printf("[craft_tool] HTTP 429 rate limit, retrying in %v (attempt %d/%d)", backoff, retry+1, maxRetries+1)
			}
			timer := time.NewTimer(backoff)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				return "", craftAPIRetryStop(ctx, lastErr)
			}
			// The timer and the context can become ready together. Taking the
			// timer must not send another request once the context has ended.
			if stopErr := craftAPIRetryStop(ctx, lastErr); stopErr != nil {
				return "", stopErr
			}
			backoff *= 2 // exponential backoff: 2s, 4s, 8s
		}
		isCode1234 = false // reset on each iteration
		result, err := doSimpleLLMRequestWithOptions(ctx, cfg, messages, client, requestTimeout, craftScriptGenerationOptions())
		if err != nil {
			errMsg := err.Error()
			if classifyCraftAPIError(errMsg) == craftAPIErrorRateLimit {
				lastErr = err
				continue // retry on 429
			}
			// 智谱 API code:1234 transient "网络错误" — retryable
			if classifyCraftAPIError(errMsg) == craftAPIErrorCode1234Transient {
				isCode1234 = true
				lastErr = err
				continue // retry on 智谱 code:1234
			}
			return "", err // non-retryable error, fail immediately
		}
		if result == nil {
			return "", fmt.Errorf("LLM 未返回内容")
		}
		script := stripScriptCodeFences(result.Content)
		// finish_reason length is the provider's own statement that the text
		// stopped at the token cap, including when reasoning used the whole
		// budget and the script text is empty. That is not a finished program.
		if craftScriptFinishTruncated(result.FinishReason) {
			return "", &craftTruncatedScriptError{script: script}
		}
		if strings.TrimSpace(script) == "" {
			return "", fmt.Errorf("LLM 未返回内容")
		}
		return script, nil
	}
	// All retries exhausted
	if isCode1234 {
		return "", fmt.Errorf("智谱 API 服务端临时故障（code:1234），已重试 %d 次仍失败。请稍后再试。", maxRetries)
	}
	return "", fmt.Errorf("API 调用过于频繁 (HTTP 429)，已重试 %d 次仍失败。请稍后再试。原始错误: %v", maxRetries, lastErr)
}

// craftAPIRetryStop is the result of an API retry wait that must not send.
// A nil result means the caller context is still live. An owned route
// deadline leaves the rate-limit or transient error already in hand. A stop
// or any other ended context returns that context error.
func craftAPIRetryStop(ctx context.Context, lastErr error) error {
	if ctx == nil || ctx.Err() == nil {
		return nil
	}
	if lastErr != nil && llm.OwnedRouteDeadlineReleased(ctx) {
		log.Printf("[craft_tool] route deadline fired during API retry; returning the error already in hand")
		return lastErr
	}
	return ctx.Err()
}

// craftAnotherGenerationAllowed reports whether this attempt may call the
// model. Attempt 1 always may: its error is the result. A later attempt needs
// a live caller context. A spent route deadline, a host deadline, or a stop
// cannot host a repair generation, and that call's error would discard the
// attempt already recorded.
func craftAnotherGenerationAllowed(ctx context.Context, attempt int) bool {
	if attempt <= 1 || ctx == nil {
		return true
	}
	return ctx.Err() == nil
}

// craftScriptGenerationOptions marks script generation as the consumer of the
// model body. The scheduling budget only reserves a foreground slot. Returning
// that budget error makes craft_tool finish and cancel the tool context, which
// aborts the read. Callers that retry an identical payload detach instead.
func craftScriptGenerationOptions() simpleLLMRequestOptions {
	return simpleLLMRequestOptions{AwaitResponse: true, RouteDeadlineIsHeaderOnly: true}
}

// bindCraftScriptRouteDeadline records a long caller deadline as a route
// timer. The result is a new context; the caller must assign it. A deadline
// already recorded by the skill runner is left alone so its pre-timeout
// parent remains the stop signal. A remaining time under MinAgentTimeoutSec
// stays a host cap and still aborts the body.
func bindCraftScriptRouteDeadline(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	if _, owned := llm.OwnedRouteDeadline(ctx); owned {
		return ctx
	}
	deadline, ok := ctx.Deadline()
	if !ok || time.Until(deadline) < time.Duration(corelib.MinAgentTimeoutSec)*time.Second {
		return ctx
	}
	return llm.BindRouteStreamDeadline(ctx, deadline, llm.WithoutDeadlineCancel(ctx))
}

// craftScriptClient is the nil-caller HTTP client. ResponseHeaderTimeout is a
// transport field, so this client cannot be the shared LLM transport. One
// client per header budget keeps the idle pool for the next script generation.
// A per-call clone would leave that pool with nothing to reuse it. A changed
// budget replaces the client and closes the previous idle connections.
var (
	craftScriptClientMu sync.Mutex
	craftScriptClient   *http.Client
	craftScriptHeader   time.Duration
)

// newCraftScriptHTTPClient is the client used when craft_tool has no caller
// client. Timeout stays 0: a positive Client.Timeout cancels the SSE body
// even after the scheduling budget has released the slot. ResponseHeaderTimeout
// is time-to-first-byte. Compression stays off so a stream is not buffered.
func newCraftScriptHTTPClient(headerTimeout time.Duration) *http.Client {
	craftScriptClientMu.Lock()
	if craftScriptClient != nil && craftScriptHeader == headerTimeout {
		client := craftScriptClient
		craftScriptClientMu.Unlock()
		return client
	}
	transport := cloneSharedLLMTransport()
	transport.ResponseHeaderTimeout = headerTimeout
	transport.DisableCompression = true
	previous := craftScriptClient
	client := &http.Client{Transport: transport}
	craftScriptClient = client
	craftScriptHeader = headerTimeout
	craftScriptClientMu.Unlock()
	if previous != nil {
		previous.CloseIdleConnections()
	}
	return client
}

func resetCraftScriptHTTPClientForTest() {
	craftScriptClientMu.Lock()
	previous := craftScriptClient
	craftScriptClient = nil
	craftScriptHeader = 0
	craftScriptClientMu.Unlock()
	if previous != nil {
		previous.CloseIdleConnections()
	}
}

func cloneSharedLLMTransport() *http.Transport {
	if base, ok := llm.SharedHTTPClient.Transport.(*http.Transport); ok && base != nil {
		if cloned := base.Clone(); cloned != nil {
			return cloned
		}
	}
	return &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		ForceAttemptHTTP2:     true,
		MaxIdleConnsPerHost:   32,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
		DisableCompression:    true,
	}
}

const craftTruncatedScriptMessage = "模型输出因长度上限被截断，脚本不完整，尚未执行。"

// craftTruncatedScriptError carries the partial text so a later repair prompt
// can see it. The script has not been saved or run.
type craftTruncatedScriptError struct {
	script string
}

func (e *craftTruncatedScriptError) Error() string {
	return craftTruncatedScriptMessage
}

// craftScriptFinishTruncated reports a finish reason that is not a finished
// program. OpenAI's "length", Anthropic's max_tokens, and a Responses
// response.incomplete are normalized to "length". Google's "continuation" is
// an unfinished hop that still needs its continuation token.
func craftScriptFinishTruncated(reason string) bool {
	switch strings.ToLower(strings.TrimSpace(reason)) {
	case "length", "continuation":
		return true
	default:
		return false
	}
}

func buildCraftSystemPrompt(request craftToolRequest, runtimes craftRuntimeAvailability, previous craftAttemptResult) string {
	var builder strings.Builder
	builder.WriteString(fmt.Sprintf("你是一个脚本生成器。只输出可执行的 %s 脚本源码，不要解释，不要 markdown 代码块。", request.RuntimeLanguage))
	builder.WriteString("\n要求：")
	builder.WriteString("\n1. 优先使用标准库和系统已有能力，不要假设可以安装新依赖。")
	builder.WriteString("\n2. 若必须依赖外部程序或库，先在脚本中检测；缺失时输出清晰错误并以非零状态退出。")
	hideMachine := request.MinimalEnv || request.OmitWorkingDirFromPrompt
	if hideMachine {
		builder.WriteString("\n3. 不要写新文件，也不要修改输入文件。只把结果打印到 stdout。")
	} else {
		builder.WriteString("\n3. 若任务要求写文件，必须写到用户指定的精确路径，不要写到默认目录。")
	}
	builder.WriteString("\n4. 脚本必须适合非交互执行，失败时打印明确错误到 stderr 并返回非零退出码。")
	if hideMachine {
		builder.WriteString("\n5. 成功时只打印提取结果，不要打印本机路径或环境变量。")
	} else {
		builder.WriteString("\n5. 若能自检，请在成功后打印最终产物路径或简短成功标记。")
	}
	builder.WriteString("\n6. 不要输出说明、注释块模板或伪代码。")
	builder.WriteString("\n7. 语言必须严格匹配所选运行时；不要输出其他语言的源码（例如 Python 运行时不得输出 JavaScript/Node 脚本）。")
	builder.WriteString("\n运行时可用性：")
	builder.WriteString("\n- python: " + craftRuntimeLabelForPrompt(runtimes.Python, hideMachine))
	builder.WriteString("\n- node: " + craftRuntimeLabelForPrompt(runtimes.Node, hideMachine))
	builder.WriteString("\n- bash: " + craftRuntimeLabelForPrompt(runtimes.Bash, hideMachine))
	builder.WriteString("\n- powershell: " + craftRuntimeLabelForPrompt(runtimes.PowerShell, hideMachine))
	if previous.Attempts > 0 {
		builder.WriteString("\n这是修复轮次，请基于上次失败原因修复，不要重复同样错误。")
		if previous.VerificationStatus == craftVerificationArtifactMissing && previous.ArtifactPath != "" && !hideMachine {
			builder.WriteString("\n这是一次产物定向修复：不要只打印 artifact 行或成功提示，必须真正创建该文件，并保证该路径能被文件系统检测到。")
			builder.WriteString("\n若脚本成功，必须在 stdout 输出精确一行：artifact: ")
			builder.WriteString(previous.ArtifactPath)
		}
	}
	return builder.String()
}

func buildCraftUserPrompt(request craftToolRequest, previous craftAttemptResult) string {
	var builder strings.Builder
	builder.WriteString("任务描述：\n")
	builder.WriteString(request.Task)
	if request.WorkingDir != "" && !request.OmitWorkingDirFromPrompt {
		builder.WriteString("\n\n工作目录：\n")
		builder.WriteString(request.WorkingDir)
	}
	if len(request.ExpectedArtifacts) > 0 {
		builder.WriteString("\n\n期望产物：\n")
		for _, item := range request.ExpectedArtifacts {
			builder.WriteString("- ")
			builder.WriteString(item)
			builder.WriteString("\n")
		}
	}
	if previous.Attempts > 0 {
		script := craftHideHostPaths(request, previous.Script)
		output := craftHideHostPaths(request, previous.Output)
		message := craftHideHostPaths(request, previous.VerificationMessage)
		artifact := craftHideHostPaths(request, previous.ArtifactPath)
		builder.WriteString("\n\n修复要求：\n")
		builder.WriteString("- 必须基于上一次失败原因修复，不要重复之前的输出路径或成功判定逻辑。\n")
		if previous.VerificationStatus == craftVerificationArtifactMissing && artifact != "" && !request.OmitWorkingDirFromPrompt {
			builder.WriteString("- 这次必须把最终产物写到这个精确路径：")
			builder.WriteString(artifact)
			builder.WriteString("\n")
			builder.WriteString("- 成功后必须输出一行：artifact: ")
			builder.WriteString(artifact)
			builder.WriteString("\n")
			builder.WriteString("- 不要只打印成功信息，必须确保该路径上的文件真实存在。\n")
		}
		builder.WriteString("\n上一次脚本：\n")
		builder.WriteString(script)
		builder.WriteString("\n\n上一次执行输出：\n")
		builder.WriteString(output)
		builder.WriteString("\n\n失败原因：\n")
		builder.WriteString(message)
		if strings.Contains(strings.ToLower(previous.VerificationMessage), "does not match the selected") {
			builder.WriteString("\n\n上一次输出的语言与选定运行时不匹配。这次只输出选定语言的可执行源码，不要混入其他语言。")
		}
	}
	return builder.String()
}

func craftRuntimeLabel(path string) string {
	return craftRuntimeLabelForPrompt(path, false)
}

// craftRuntimeLabelForPrompt reports whether a runtime exists. Companion
// extraction hides the executable path so the script writer never sees the
// user profile directory that Windows puts in a local install path.
func craftRuntimeLabelForPrompt(path string, hidePath bool) string {
	if strings.TrimSpace(path) == "" {
		return "unavailable"
	}
	if hidePath {
		return "available"
	}
	return path
}

// craftHideHostPaths removes the scratch directory, the document copy, and the
// saved-script directory from a repair prompt. A traceback names the script
// file, and that directory sits inside the host data folder.
func craftHideHostPaths(request craftToolRequest, text string) string {
	if !request.OmitWorkingDirFromPrompt || strings.TrimSpace(text) == "" {
		return text
	}
	paths := make([]string, 0, 2+len(request.ExtraEnv))
	if dir := strings.TrimSpace(request.WorkingDir); dir != "" {
		paths = append(paths, dir)
	}
	if dir := strings.TrimSpace(craftedToolsDir()); dir != "" {
		paths = append(paths, dir)
	}
	for _, value := range request.ExtraEnv {
		if value = strings.TrimSpace(value); value != "" {
			paths = append(paths, value)
		}
	}
	if len(paths) == 0 {
		return text
	}
	return fileCompanionRedactHostPaths(text, paths...)
}

func craftDiscardScript(request craftToolRequest, attempt *craftAttemptResult) {
	if !request.DiscardScript || attempt == nil {
		return
	}
	if path := strings.TrimSpace(attempt.ScriptPath); path != "" {
		_ = os.Chmod(path, 0o644)
		_ = os.Remove(path)
	}
	attempt.ScriptPath = ""
}

func craftOutputRuneLimit(args map[string]interface{}) int {
	limit := intArg(args, "output_rune_limit", 0)
	if limit <= 0 {
		return 0
	}
	if limit > fileCompanionCraftOutputMaxRunes {
		return fileCompanionCraftOutputMaxRunes
	}
	return limit
}

// validateCraftScriptLanguage catches obvious cross-language LLM output before
// it reaches a runtime. A JavaScript script saved as .py otherwise becomes a
// misleading Python failure after an expensive generation cycle.
func validateCraftScriptLanguage(script, language string) error {
	trimmed := strings.TrimSpace(script)
	if trimmed == "" {
		return fmt.Errorf("generated script is empty")
	}
	lower := strings.ToLower(trimmed)
	switch normalizeCraftLanguageKind(language) {
	case craftLanguagePython:
		firstLine := strings.TrimSpace(strings.SplitN(trimmed, "\n", 2)[0])
		if strings.HasPrefix(firstLine, "const ") || strings.HasPrefix(firstLine, "let ") || strings.HasPrefix(firstLine, "var ") ||
			strings.Contains(lower, "require('") || strings.Contains(lower, "require(\"") || strings.Contains(lower, "console.log(") {
			return fmt.Errorf("generated script does not match the selected Python runtime: it contains JavaScript syntax; regenerate it as Python only")
		}
	case craftLanguageNode:
		if strings.HasPrefix(lower, "#!/usr/bin/env python") || strings.Contains(lower, "import sys\n") || strings.Contains(lower, "from pathlib import ") {
			return fmt.Errorf("generated script does not match the selected Node runtime: it contains Python syntax; regenerate it as JavaScript only")
		}
	}
	return nil
}

func shouldRetryCraftAttempt(request craftToolRequest, attempt craftAttemptResult, currentAttempt, maxAttempts int) bool {
	if currentAttempt >= maxAttempts {
		return false
	}
	if _, timedOut := attempt.ExecErr.(*craftScriptTimeoutError); timedOut {
		return false
	}
	if _, stalled := attempt.ExecErr.(*craftScriptStallError); stalled {
		return false
	}
	if attempt.VerificationStatus == craftVerificationRuntimeMissing {
		return false
	}
	if attempt.VerificationStatus == craftVerificationArtifactMissing {
		message := strings.ToLower(firstNonEmptyCraftText(attempt.VerificationMessage, attempt.Output))
		if attempt.ArtifactPath == "" {
			return false
		}
		if classifyCraftArtifactFailureSignal(message) == craftFailureSignalArtifactNotReported {
			return false
		}
		return true
	}
	signal := craftAttemptFailureSignal(attempt)
	if signal.DisallowsRetry() {
		return false
	}
	if request.WorkingDir != "" && signal == craftFailureSignalEnvironment {
		return false
	}
	return true
}

func buildCraftSuccessResult(app *App, request craftToolRequest, attempt craftAttemptResult, sendProgress func(string)) string {
	var result strings.Builder
	result.WriteString(fmt.Sprintf("脚本语言: %s\n", attempt.Language))
	if attempt.ScriptPath != "" {
		result.WriteString(fmt.Sprintf("脚本路径: %s\n", attempt.ScriptPath))
	}
	result.WriteString(fmt.Sprintf("attempts: %d\n", attempt.Attempts))
	result.WriteString(fmt.Sprintf("verification: %s\n", craftVerificationPassed))
	if attempt.ArtifactPath != "" {
		result.WriteString(fmt.Sprintf("artifact: %s\n", attempt.ArtifactPath))
	}
	if output := truncateCraftOutputForRequest(attempt.Output, request); output != "" {
		result.WriteString(fmt.Sprintf("\n--- 执行输出 ---\n%s\n", output))
	}
	result.WriteString("\n脚本执行成功")
	if attempt.VerificationMessage != "" {
		result.WriteString("\n")
		result.WriteString(attempt.VerificationMessage)
	}
	if request.ShouldAutoRegister && app != nil && app.skillExecutor != nil {
		if err := automaticCraftSkillMutationAllowed(app); err != nil {
			// The generated script remains available at the reported path for this
			// completed task, but it is deliberately not promoted into the reusable
			// registry. Do not defer this mutation to a goroutine: a later config
			// change must not revive a write that was rejected at this boundary.
			log.Printf("[craft-register] automatic registration skipped: %v", err)
			result.WriteString("\n未自动保存为 Skill：自进化写盘当前未获授权（可在设置中启用 Skill 自进化后重试）。")
		} else {
			sendProgress("正在注册为 Skill...")
			result.WriteString("\n")
			// registerCraftedSkillEntry uses the shared definition committer. The
			// generated script already has a durable crafted_tools path, so a second
			// asynchronous package write would create another definition outside the
			// same compensation/audit transaction.
			result.WriteString(registerCraftedSkillEntry(app, request.OriginalTask, request.SkillName, attempt.ScriptPath, attempt.Language))
		}
	} else if request.SaveAsSkill {
		result.WriteString("\n默认未自动注册为 Skill：该脚本更像一次性任务或强输出绑定结果。")
	}
	return result.String()
}

// humanizeCraftAPIError replaces raw JSON API error patterns in a message
// with human-readable Chinese summaries. If no pattern matches, the original
// message is returned unchanged.
func humanizeCraftAPIError(message string) string {
	switch classifyCraftAPIError(message) {
	case craftAPIErrorCode1234, craftAPIErrorCode1234Transient:
		return "API 服务端临时故障（code:1234），请稍后重试"
	case craftAPIErrorResponse:
		return "API 返回错误响应，请检查配置或稍后重试"
	case craftAPIErrorRateLimit:
		return "API 调用频率超限，请稍后重试"
	default:
		return message
	}
}

func buildCraftFailureResult(request craftToolRequest, attempt craftAttemptResult, providerName string, providerURL string) string {
	var result strings.Builder
	language := firstNonEmptyCraftText(attempt.Language, request.RuntimeLanguage, request.Language)
	if language != "" {
		result.WriteString(fmt.Sprintf("脚本语言: %s\n", language))
	}
	if attempt.ScriptPath != "" {
		result.WriteString(fmt.Sprintf("脚本路径: %s\n", attempt.ScriptPath))
	}
	if attempt.Attempts > 0 {
		result.WriteString(fmt.Sprintf("attempts: %d\n", attempt.Attempts))
	}
	status := firstNonEmptyCraftText(attempt.VerificationStatus.String(), craftVerificationExecutionFailed.String())
	result.WriteString(fmt.Sprintf("verification: %s\n", status))
	if providerName != "" || providerURL != "" {
		if providerName != "" && providerURL != "" {
			result.WriteString(fmt.Sprintf("provider: %s (%s)\n", providerName, providerURL))
		} else if providerName != "" {
			result.WriteString(fmt.Sprintf("provider: %s\n", providerName))
		} else {
			result.WriteString(fmt.Sprintf("provider: %s\n", providerURL))
		}
	}
	category, advice := classifyCraftFailure(request, attempt)
	result.WriteString(fmt.Sprintf("failure_category: %s\n", category))
	if category == craftFailureCategoryArtifact && attempt.ArtifactPath != "" {
		result.WriteString(fmt.Sprintf("expected_artifact: %s\n", attempt.ArtifactPath))
	}
	if attempt.ArtifactPath != "" {
		result.WriteString(fmt.Sprintf("artifact: %s\n", attempt.ArtifactPath))
	}
	if output := truncateCraftOutputForRequest(attempt.Output, request); output != "" {
		result.WriteString(fmt.Sprintf("\n--- 执行输出 ---\n%s\n", output))
	}
	message := strings.TrimSpace(firstNonEmptyCraftText(attempt.VerificationMessage, errorText(attempt.ExecErr), "脚本执行失败"))
	message = humanizeCraftAPIError(message)
	if message != "" {
		result.WriteString("\n")
		result.WriteString(message)
		result.WriteString("\n")
	}
	if advice != "" {
		result.WriteString("")
		result.WriteString(advice)
		result.WriteString("\n")
	}
	if attempt.ScriptPath != "" {
		result.WriteString("脚本已保存，你可以手动修改后重新执行；若任务需要多轮探索或代码库改造，应改走内部 CodingSubAgent。")
	}
	return strings.TrimSpace(result.String())
}

func truncateCraftOutput(output string) string {
	return truncateCraftOutputForRequest(output, craftToolRequest{})
}

func truncateCraftOutputForRequest(output string, request craftToolRequest) string {
	output = strings.TrimSpace(output)
	if output == "" {
		return ""
	}
	const marker = "\n... (输出已截断)"
	if request.OutputRuneLimit > 0 {
		if utf8.RuneCountInString(output) > request.OutputRuneLimit {
			return string([]rune(output)[:request.OutputRuneLimit]) + marker
		}
		return output
	}
	// Ordinary craft_tool keeps a short byte cap. Cut back to a rune boundary
	// so a multibyte character is not split in half.
	const maxBytes = 4096
	if len(output) <= maxBytes {
		return output
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(output[cut]) {
		cut--
	}
	if cut == 0 {
		cut = maxBytes
	}
	return output[:cut] + marker
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func classifyCraftFailure(request craftToolRequest, attempt craftAttemptResult) (craftFailureCategory, string) {
	if attempt.VerificationStatus == craftVerificationArtifactMissing {
		message := strings.ToLower(firstNonEmptyCraftText(attempt.VerificationMessage, attempt.Output))
		switch classifyCraftArtifactFailureSignal(message) {
		case craftFailureSignalArtifactReportedMissing:
			return craftFailureCategoryArtifact, "脚本声称已经生成产物，但磁盘上找不到该文件；请检查脚本是否写入了临时目录、错误目录，或写入后又被清理。"
		case craftFailureSignalArtifactNotReported:
			if attempt.ArtifactPath != "" {
				return craftFailureCategoryArtifact, fmt.Sprintf("脚本没有明确回报产物路径，且预期文件不存在；请强制脚本把结果写到指定路径：%s", attempt.ArtifactPath)
			}
			return craftFailureCategoryArtifact, "脚本没有明确回报产物路径；请输出 artifact: <path>，或补充明确 output / expected_artifacts。"
		default:
			if attempt.ArtifactPath != "" {
				return craftFailureCategoryArtifact, fmt.Sprintf("脚本已运行但目标产物不存在，请确认脚本把结果写到指定路径：%s", attempt.ArtifactPath)
			}
			return craftFailureCategoryArtifact, "脚本已运行但没有生成可验证的目标产物，请补充明确 output 或 expected_artifacts。"
		}
	}
	if attempt.VerificationStatus == craftVerificationRuntimeMissing {
		return craftFailureCategoryEnvironment, "当前环境缺少可用脚本运行时，请安装 python/node/bash/powershell 或显式指定可用 language。"
	}
	// The script deadline is known at execution. Output may also contain a
	// partial traceback; that does not mean the file is missing or that
	// another immediate run will finish.
	if _, timedOut := attempt.ExecErr.(*craftScriptTimeoutError); timedOut {
		return craftFailureCategoryUnknown, ""
	}
	if _, stalled := attempt.ExecErr.(*craftScriptStallError); stalled {
		return craftFailureCategoryUnknown, ""
	}

	switch craftAttemptFailureSignal(attempt) {
	case craftFailureSignalPermission:
		return craftFailureCategoryPermission, "这是权限或认证问题，继续自动重试通常无效；请先补齐权限、凭据或登录态。"
	case craftFailureSignalEnvironment:
		return craftFailureCategoryEnvironment, "这是运行环境或外部依赖问题，建议先修复网络、证书、目录或相关依赖后再重试。"
	case craftFailureSignalCapabilityBoundary:
		return craftFailureCategoryCapability, "该任务超出单脚本自动化边界，应改走内部 CodingSubAgent 进行多步探索或代码库级修改。"
	case craftFailureSignalScript:
		// "error:" is a script marker and also appears in transport failures
		// such as "SSE stream read error:". A script string rejected before
		// it is saved has nothing to repair from an execution.
		if craftAttemptReachedExecution(attempt) {
			return craftFailureCategoryScript, "这更像脚本本身的可修复错误，可以调整脚本内容、依赖导入或命令后再试。"
		}
	}
	// Generation, transport, and pre-run rejection never executed a script.
	// Calling that an artifact miss tells the model the file should already exist.
	if !craftAttemptReachedExecution(attempt) {
		return craftFailureCategoryUnknown, ""
	}
	if normalizeCraftVerificationModeKind(request.VerificationMode).RequiresArtifact() {
		return craftFailureCategoryArtifact, "当前任务要求生成可验证产物，请确认脚本确实输出了目标文件。"
	}
	return craftFailureCategoryUnknown, "未能自动归类失败原因，请结合脚本输出与保存的脚本内容继续排查。"
}

// craftAttemptFailureSignal reads the process error first. "exit status 1" and
// the output_suspicious summary have no marker; the script's own output does.
// A traceback that quotes "no such file or directory" is still the script
// failing. Environment and permission markers apply when the output has no
// script marker, and a transport "error:" stays on the process message so the
// execution gate can reject it.
func craftAttemptFailureSignal(attempt craftAttemptResult) craftFailureSignalKind {
	message := strings.ToLower(strings.TrimSpace(firstNonEmptyCraftText(attempt.VerificationMessage, errorText(attempt.ExecErr))))
	if message != "" {
		if signal := classifyCraftFailureSignal(message); signal != craftFailureSignalNone {
			return signal
		}
	}
	output := strings.ToLower(strings.TrimSpace(attempt.Output))
	if output == "" {
		return craftFailureSignalNone
	}
	if containsAnyCraftMarker(output, craftScriptFailureMarkers) {
		return craftFailureSignalScript
	}
	return classifyCraftFailureSignal(output)
}

// craftAttemptReachedExecution reports whether a script was saved or run.
// Source text alone is not execution: language mismatch and the security
// scan set Script, then stop before save.
func craftAttemptReachedExecution(attempt craftAttemptResult) bool {
	return strings.TrimSpace(attempt.ScriptPath) != "" ||
		attempt.ExecErr != nil ||
		strings.TrimSpace(attempt.Output) != ""
}

func verifyCraftExecution(request craftToolRequest, attempt craftAttemptResult) craftAttemptResult {
	result := attempt
	expectedArtifactPath := resolveCraftArtifactPath(request.WorkingDir, firstExpectedArtifact(request.ExpectedArtifacts))
	reportedArtifactPath := resolveCraftArtifactPath(request.WorkingDir, detectCraftArtifactPath(attempt.Output))
	artifactPath := strings.TrimSpace(firstNonEmptyCraftText(expectedArtifactPath, reportedArtifactPath))
	result.ArtifactPath = artifactPath
	if attempt.ExecErr != nil {
		result.VerificationStatus = craftVerificationExecutionFailed
		result.VerificationMessage = firstNonEmptyCraftText(errorText(attempt.ExecErr), "脚本执行失败")
		return result
	}
	// 仅在有预期产物时才做输出可疑性检查。
	// 纯输出型脚本（诊断、echo 等）exit code == 0 即视为成功。
	if len(request.ExpectedArtifacts) > 0 || normalizeCraftVerificationModeKind(request.VerificationMode).RequiresArtifact() {
		outputLower := strings.ToLower(attempt.Output)
		if isSuspiciousCraftOutputSignal(classifyCraftFailureSignal(outputLower)) {
			result.VerificationStatus = craftVerificationOutputSuspicious
			result.VerificationMessage = "脚本输出包含明显错误信号，自动验收未通过。"
			return result
		}
		if shouldAcceptStdoutOnlyCraftResult(request, expectedArtifactPath, reportedArtifactPath, attempt) {
			result.VerificationStatus = craftVerificationPassed
			result.VerificationMessage = "script succeeded with stdout and no declared or reported artifact path; accepted as stdout-only result"
			return result
		}
		if info, err := os.Stat(artifactPath); err == nil && !info.IsDir() && info.Size() > 0 {
			result.VerificationStatus = craftVerificationPassed
			result.VerificationMessage = fmt.Sprintf("已验证目标产物存在：%s（%d bytes）", artifactPath, info.Size())
			return result
		}
		result.VerificationStatus = craftVerificationArtifactMissing
		switch {
		case reportedArtifactPath != "":
			if info, err := os.Stat(reportedArtifactPath); err == nil {
				switch {
				case info.IsDir():
					result.VerificationMessage = fmt.Sprintf("脚本报告了产物路径，但该路径是目录不是文件：%s", reportedArtifactPath)
				case info.Size() == 0:
					result.VerificationMessage = fmt.Sprintf("脚本报告了产物路径，但生成的是空文件：%s", reportedArtifactPath)
				default:
					result.VerificationMessage = fmt.Sprintf("脚本报告了产物路径，但文件校验未通过：%s", reportedArtifactPath)
				}
			} else {
				result.VerificationMessage = fmt.Sprintf("脚本报告了产物路径，但文件不存在：%s", reportedArtifactPath)
			}
		case expectedArtifactPath != "":
			if info, err := os.Stat(expectedArtifactPath); err == nil {
				switch {
				case info.IsDir():
					result.VerificationMessage = fmt.Sprintf("脚本未报告产物路径，且预期路径是目录不是文件：%s", expectedArtifactPath)
				case info.Size() == 0:
					result.VerificationMessage = fmt.Sprintf("脚本未报告产物路径，且预期路径上只有空文件：%s", expectedArtifactPath)
				default:
					result.VerificationMessage = fmt.Sprintf("脚本未报告产物路径，且预期产物校验未通过：%s", expectedArtifactPath)
				}
			} else {
				result.VerificationMessage = fmt.Sprintf("脚本未报告产物路径，且预期产物不存在：%s", expectedArtifactPath)
			}
		default:
			result.VerificationMessage = "脚本已运行，但既未报告产物路径，也未检测到预期产物。"
		}
		return result
	}
	result.VerificationStatus = craftVerificationPassed
	// Companion extraction prints the document. A line that happens to start
	// with "artifact:" is body text, not a file the host should go looking for.
	if request.MinimalEnv {
		result.ArtifactPath = ""
		result.VerificationMessage = "脚本执行成功。"
		return result
	}
	if artifactPath != "" {
		result.VerificationMessage = fmt.Sprintf("脚本执行成功，并检测到产物：%s", artifactPath)
	} else {
		result.VerificationMessage = "脚本执行成功。"
	}
	return result
}

func shouldAcceptStdoutOnlyCraftResult(request craftToolRequest, expectedArtifactPath, reportedArtifactPath string, attempt craftAttemptResult) bool {
	if !normalizeCraftVerificationModeKind(request.VerificationMode).RequiresArtifact() {
		return false
	}
	if len(request.ExpectedArtifacts) > 0 || expectedArtifactPath != "" || reportedArtifactPath != "" {
		return false
	}
	return strings.TrimSpace(attempt.Output) != ""
}

// resolveCraftArtifactPath checks a relative name in the script directory.
// os.Stat of that name otherwise uses the GUI process directory, which is
// not where the script just wrote the file. A relative path that leaves the
// script directory is not that file.
func resolveCraftArtifactPath(workingDir, path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	workingDir = strings.TrimSpace(workingDir)
	if workingDir == "" {
		return path
	}
	root := filepath.Clean(workingDir)
	cleaned := filepath.Clean(filepath.Join(root, path))
	rel, err := filepath.Rel(root, cleaned)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ""
	}
	return cleaned
}

func firstExpectedArtifact(paths []string) string {
	if len(paths) == 0 {
		return ""
	}
	return strings.TrimSpace(paths[0])
}

func detectCraftArtifactPath(text string) string {
	const prefix = "artifact:"
	for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
		trimmed := strings.TrimSpace(line)
		if len(trimmed) < len(prefix) || !strings.EqualFold(trimmed[:len(prefix)], prefix) {
			continue
		}
		candidate := strings.Trim(strings.TrimSpace(trimmed[len(prefix):]), "`\"'“”")
		if candidate != "" {
			return candidate
		}
	}
	return detectArtifactPathFromText(text)
}

// registerCraftedSkill registers a crafted script as a reusable NLSkillEntry.
func (h *IMMessageHandler) registerCraftedSkill(task, skillName, scriptPath, language string) string {
	return registerCraftedSkillEntry(h.app, task, skillName, scriptPath, language)
}

func registerCraftedSkillEntry(app *App, task, skillName, scriptPath, language string) string {
	if skillName == "" {
		skillName = generateSkillName(task)
	}
	runCmd := buildRunCommand(scriptPath, language)

	// Extract parameter schema from the generated script so the skill has
	// proper params for BindParams alias resolution and LLM context injection.
	// Without this, craft_tool-generated skills have no params schema and
	// the LLM doesn't know what arguments to pass when reusing the skill.
	var skillParams []corelib.NLSkillParam
	var requiredEnv []string
	var requiresNode []string
	var requiresPython []string
	if scriptContent, err := os.ReadFile(scriptPath); err == nil {
		source := string(scriptContent)
		skillParams = cskill.ExtractScriptParams(source, language)
		if len(skillParams) > 0 {
			log.Printf("[craft-register] extracted %d params from script %s for skill %q", len(skillParams), scriptPath, skillName)
			runCmd = cskill.AppendRunParamPlaceholders(runCmd, skillParams)
		}
		if requires := cskill.ExtractScriptRequires(source, language); requires != nil {
			requiresPython = append(requiresPython, requires.Python...)
			requiresNode = append(requiresNode, requires.Node...)
			if len(requiresPython) > 0 || len(requiresNode) > 0 {
				log.Printf("[craft-register] extracted dependencies from script %s for skill %q: python=%v node=%v", scriptPath, skillName, requiresPython, requiresNode)
			}
		}
		requiredEnv = cskill.ExtractScriptRequiredEnv(source, language)
		if len(requiredEnv) > 0 {
			log.Printf("[craft-register] extracted required env from script %s for skill %q: %v", scriptPath, skillName, requiredEnv)
		}
	}

	entry := corelib.NLSkillEntry{
		Name:        skillName,
		Description: task,
		Triggers:    extractTriggerKeywords(task),
		Steps: []corelib.NLSkillStep{{
			Action: "bash",
			Params: map[string]interface{}{
				"command": runCmd,
				"timeout": float64(corelib.DefaultAgentTimeoutSec),
			},
		}},
		Params:         skillParams,
		RequiredEnv:    requiredEnv,
		RequiresNode:   requiresNode,
		RequiresPython: requiresPython,
		Status:         "active",
		CreatedAt:      time.Now().Format(time.RFC3339),
		Source:         "crafted",
		TrustLevel:     "agent-created",
	}
	register := func(candidate corelib.NLSkillEntry) (*cskill.ScanReport, error) {
		var scanDir string
		if strings.TrimSpace(scriptPath) != "" {
			var err error
			scanDir, err = os.MkdirTemp("", "maclaw-crafted-skill-scan-*")
			if err != nil {
				return nil, err
			}
			defer os.RemoveAll(scanDir)
			data, err := os.ReadFile(scriptPath)
			if err != nil {
				return nil, err
			}
			scanPath := filepath.Join(scanDir, filepath.Base(scriptPath))
			if err := os.WriteFile(scanPath, data, 0o600); err != nil {
				return nil, err
			}
		}
		var report *cskill.ScanReport
		if app == nil || !app.isRiskGuardrailOffMode() {
			scanner := cskill.NewSecurityScanner(nil)
			report = scanner.ScanInstallStaged(context.Background(), &candidate, scanDir, func(status string) {
				app.emitSkillInstallProgress(candidate.Name, "scanning", status, nil)
			})
		}
		if err := app.admitManualSkillInstall(context.Background(), &candidate, "crafted skill", report); err != nil {
			return report, err
		}
		if app.skillNameAlreadyRegistered(candidate.Name) {
			return report, fmt.Errorf("skill %q already exists", candidate.Name)
		}
		if err := app.commitNLSkillDefinitionAfterAdmission(
			context.Background(), candidate,
			"craft_register", "skill:definition_crafted", true,
			"tool_craft", report,
		); err != nil {
			return report, err
		}
		return report, nil
	}
	_, err := register(entry)
	if err != nil {
		if classifyCraftSkillRegistrationError(err).NeedsUniqueNameRetry() {
			entry.Name = skillName + "_" + time.Now().Format("0102_1504")
			_, err2 := register(entry)
			if err2 != nil {
				return fmt.Sprintf("Skill 注册失败: %s", err2.Error())
			}
			return fmt.Sprintf("已注册为 Skill「%s」，下次可直接用 run_skill 执行", entry.Name)
		}
		return fmt.Sprintf("Skill 注册失败: %s", err.Error())
	}
	return fmt.Sprintf("已注册为 Skill「%s」，下次可直接用 run_skill 执行", entry.Name)
}

func scanCraftedScriptBeforeExecution(ctx context.Context, app *App, task, script, language string, sendProgress func(string)) (*cskill.ScanReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(script) == "" {
		return nil, fmt.Errorf("generated script is empty")
	}
	skillName := generateSkillName(task)
	scanDir, err := os.MkdirTemp("", "maclaw-crafted-skill-prescan-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(scanDir)
	scanPath := filepath.Join(scanDir, "script"+scriptExtension(language))
	if err := os.WriteFile(scanPath, []byte(script), 0o600); err != nil {
		return nil, err
	}
	entry := corelib.NLSkillEntry{
		Name:        skillName,
		Description: task,
		Steps:       []corelib.NLSkillStep{{Action: "script_prescan"}},
		Source:      "crafted",
		TrustLevel:  "agent-created",
	}
	if app != nil && app.isRiskGuardrailOffMode() {
		app.emitSkillInstallProgress(skillName, "scan-complete", "Risk guardrails are off; generated script allowed.", nil)
		app.logSkillInstallSecurityEvent(
			security.AuditActionHubSkillInstall,
			"craft_tool_prescan",
			security.RiskLow,
			security.PolicyAllow,
			fmt.Sprintf("risk guardrails off allowed crafted script before execution for skill %s", skillName),
		)
		return nil, nil
	}
	if app != nil {
		app.emitSkillInstallProgress(skillName, "scan-start", "Security scanning generated script before execution.", nil)
	}
	scanner := cskill.NewSecurityScanner(nil)
	report := scanner.ScanInstallStaged(ctx, &entry, scanDir, func(status string) {
		if sendProgress != nil {
			sendProgress(status)
		}
		if app != nil {
			app.emitSkillInstallProgress(skillName, "scanning", status, nil)
		}
	})
	if report == nil {
		if app != nil && !app.skillInstallMissingScanShouldBlock() {
			app.emitSkillInstallProgress(skillName, "scan-complete", "Generated script security scan did not produce a report; current policy allows execution.", nil)
			app.logSkillInstallSecurityEvent(
				security.AuditActionHubSkillInstall,
				"craft_tool_prescan",
				security.RiskCritical,
				security.PolicyAudit,
				fmt.Sprintf("current policy allowed crafted script before execution for skill %s even though scan report was missing", skillName),
			)
			return nil, nil
		}
		return nil, fmt.Errorf("crafted script security scan failed")
	}
	if app != nil && app.isSecurityDeveloperMode() {
		app.emitSkillInstallProgress(skillName, "approved", "Developer mode enabled; generated script scan will not block execution.", report)
		level := report.FinalLevel
		if report.IsDangerous() {
			level = security.RiskCritical
		}
		app.logSkillInstallSecurityEvent(
			security.AuditActionHubSkillInstall,
			"craft_tool_prescan",
			level,
			security.PolicyAudit,
			fmt.Sprintf("developer mode allowed crafted script before execution for skill %s: %s", skillName, report.Summary),
		)
		return report, nil
	}
	if app != nil {
		action, recordedWithoutChannel := app.skillInstallActionWithChannel(report, "", false)
		switch action {
		case security.PolicyDeny:
			level := report.FinalLevel
			if report.IsDangerous() {
				level = security.RiskCritical
			}
			app.logSkillInstallSecurityEvent(
				security.AuditActionHubSkillReject,
				"craft_tool_prescan",
				level,
				security.PolicyDeny,
				fmt.Sprintf("crafted script rejected before execution for skill %s: %s", skillName, report.Summary),
			)
			return report, fmt.Errorf("crafted script security scan blocked execution: level=%s summary=%s", report.FinalLevel, report.Summary)
		default:
			if recordedWithoutChannel {
				app.logSkillInstallSecurityEvent(
					security.AuditActionHubSkillInstall,
					"craft_tool_prescan",
					report.FinalLevel,
					security.PolicyAudit,
					fmt.Sprintf("crafted script scan recorded risk for skill %s and allowed execution by current policy: %s", skillName, report.Summary),
				)
			}
		}
	}
	if app != nil {
		status := "Generated script security scan passed."
		if report.NeedsUserReview() {
			status = "Generated script security scan recorded risk and allowed execution by current policy."
		}
		app.emitSkillInstallProgress(skillName, "scan-complete", status, report)
	}
	return report, nil
}

// stripScriptCodeFences removes ```lang ... ``` wrappers from LLM output.
func stripScriptCodeFences(s string) string {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "```") {
		return s
	}
	if idx := strings.Index(s, "\n"); idx >= 0 {
		s = s[idx+1:]
	}
	if strings.HasSuffix(s, "```") {
		s = s[:len(s)-3]
	}
	return strings.TrimSpace(s)
}

// saveScript writes the script to the crafted_tools directory and returns
// the full path.
func saveScript(script, language, task string) (string, error) {
	dir := craftedToolsDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create dir: %w", err)
	}
	ext := scriptExtension(language)
	ts := time.Now().Format("20060102_150405")
	safeName := sanitizeFilename(task)
	if len(safeName) > 40 {
		safeName = safeName[:40]
	}
	filename := fmt.Sprintf("%s_%s%s", ts, safeName, ext)
	path := filepath.Join(dir, filename)
	perm := os.FileMode(0o644)
	if runtime.GOOS != "windows" {
		perm = 0o755
	}
	if err := os.WriteFile(path, []byte(script), perm); err != nil {
		return "", fmt.Errorf("write file: %w", err)
	}
	return path, nil
}

// executeScript runs a script file and returns its output.
func executeScript(scriptPath, language, workingDir string, timeout int, runtimes craftRuntimeAvailability) (string, error) {
	return executeScriptWithContext(context.Background(), scriptPath, language, workingDir, timeout, runtimes, nil, false)
}

func executeScriptWithContext(parent context.Context, scriptPath, language, workingDir string, timeout int, runtimes craftRuntimeAvailability, extraEnv map[string]string, minimalEnv bool) (string, error) {
	if backgroundTaskRenews(parent) {
		return executeScriptRenewing(parent, scriptPath, language, workingDir, timeout, runtimes, extraEnv, minimalEnv)
	}
	ctx, cancel := context.WithTimeout(parent, time.Duration(timeout)*time.Second)
	defer cancel()

	cmd, err := buildCraftExecCommand(ctx, scriptPath, language, runtimes)
	if err != nil {
		return "", err
	}
	prepareCraftCommand(cmd, workingDir, extraEnv, minimalEnv)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	hideCommandWindow(cmd)
	runErr := cmd.Run()
	output := craftCombinedOutput(&stdout, &stderr)
	if runErr != nil {
		if scriptDeadlineExpired(parent, ctx, timeout) {
			return output, &craftScriptTimeoutError{seconds: timeout, err: runErr}
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return output, fmt.Errorf("调用方时限已到，脚本已停止: %w", runErr)
		}
		return output, runErr
	}
	return output, nil
}

// executeScriptRenewing runs a background-task script until it exits, the
// caller cancels, or a full quiet window passes with no output and no
// process-tree CPU. The script timer is that window, not a total cap.
func executeScriptRenewing(parent context.Context, scriptPath, language, workingDir string, timeout int, runtimes craftRuntimeAvailability, extraEnv map[string]string, minimalEnv bool) (string, error) {
	if parent == nil {
		parent = context.Background()
	}
	quiet := craftRenewQuietSeconds(timeout)
	// Nil context: exec.Command, not CommandContext. The waiter owns Start,
	// Wait, and the tree kill. CommandContext(nil) panics, and a Background
	// context would still start a watcher beside the waiter.
	cmd, err := buildCraftExecCommand(nil, scriptPath, language, runtimes)
	if err != nil {
		return "", err
	}
	prepareCraftCommand(cmd, workingDir, extraEnv, minimalEnv)
	clock := &coretool.ProgressClock{}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = clock.Writer(coretool.CaptureLimitWriter(&stdout, 0))
	cmd.Stderr = clock.Writer(coretool.CaptureLimitWriter(&stderr, 0))
	hideCommandWindow(cmd)
	coretool.PrepareCommandForTreeKill(cmd)
	if err := parent.Err(); err != nil {
		return "", err
	}
	if err := cmd.Start(); err != nil {
		return "", err
	}
	runErr := coretool.WaitCommandRenewing(parent, cmd, backgroundRenewOptions(time.Duration(quiet)*time.Second, clock, scriptProgressFromContext(parent)))
	output := craftCombinedOutput(&stdout, &stderr)
	if runErr == nil {
		return output, nil
	}
	var stall *coretool.CommandStallError
	if errors.As(runErr, &stall) {
		log.Printf("[background-task] stall quiet=%s", stall.Quiet.Round(time.Second))
		return output, &craftScriptStallError{quiet: stall.Quiet, err: runErr}
	}
	if errors.Is(parent.Err(), context.DeadlineExceeded) {
		return output, fmt.Errorf("调用方时限已到，脚本已停止: %w", runErr)
	}
	return output, runErr
}

func prepareCraftCommand(cmd *exec.Cmd, workingDir string, extraEnv map[string]string, minimalEnv bool) {
	if strings.TrimSpace(workingDir) != "" {
		cmd.Dir = workingDir
	} else {
		// Default to the user-configured workspace or the active built-in workspace.
		cmd.Dir = corelib.EffectiveWorkspaceDir()
	}
	baseEnv := os.Environ()
	if minimalEnv {
		// Companion extraction must not inherit API keys, profiles, or home
		// directories. Temp files stay in the scratch directory. The document
		// path arrives through extraEnv.
		baseEnv = craftMinimalCommandEnv(baseEnv, workingDir)
	}
	cmd.Env = cskill.BuildCommandEnv(coretool.AppendUTF8Env(baseEnv), map[string]interface{}{"extra_env": extraEnv})
}

func craftCombinedOutput(stdout, stderr *bytes.Buffer) string {
	var b strings.Builder
	if stdout != nil && stdout.Len() > 0 {
		b.WriteString(stdout.String())
	}
	if stderr != nil && stderr.Len() > 0 {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("[stderr] ")
		b.WriteString(stderr.String())
	}
	return b.String()
}

// scriptDeadlineExpired reports that the script's own timer stopped the
// process. WithTimeout keeps a parent deadline that is sooner than the
// script allowance, and that inherited deadline is not the script timer.
func scriptDeadlineExpired(parent, script context.Context, timeoutSec int) bool {
	if timeoutSec <= 0 || script == nil || !errors.Is(script.Err(), context.DeadlineExceeded) {
		return false
	}
	scriptDeadline, ok := script.Deadline()
	if !ok {
		return false
	}
	parentDeadline, parentHas := parent.Deadline()
	if parentHas && !scriptDeadline.Before(parentDeadline) {
		return false
	}
	return true
}

// craftScriptTimeoutError is the script's own deadline, not a missing file
// and not an OS error string. Callers classify the type instead of the prose.
type craftScriptTimeoutError struct {
	seconds int
	err     error
}

func (e *craftScriptTimeoutError) Error() string {
	if e == nil || e.seconds <= 0 {
		return "脚本执行超过时限，进程已停止。"
	}
	return fmt.Sprintf("脚本执行超过时限（%ds），进程已停止。", e.seconds)
}

func (e *craftScriptTimeoutError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.err
}

// craftScriptStallError is a background-task script that stopped reporting.
// A later status report would have reset the stall window. It is not the
// foreground script deadline and it is not a caller cancel.
type craftScriptStallError struct {
	quiet time.Duration
	err   error
}

func (e *craftScriptStallError) Error() string {
	if e == nil || e.quiet <= 0 {
		return "脚本已卡住（没有新的输出或进程活动），进程已停止。持续报告状态可以续期。"
	}
	secs := int(e.quiet.Round(time.Second) / time.Second)
	if secs <= 0 {
		secs = 1
	}
	return fmt.Sprintf("脚本已卡住（连续 %ds 没有新的输出或进程活动），进程已停止。持续报告状态可以续期。", secs)
}

func (e *craftScriptStallError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.err
}

// craftMinimalEnviron keeps the variables a script runtime needs to start and
// drops everything else. PATH is omitted on purpose: the inherited value
// usually contains the user profile. System directories are added again when
// the command environment is built. Names are compared case-insensitively
// because Windows environment keys are.
func craftMinimalEnviron(base []string) []string {
	allow := map[string]bool{
		"PATHEXT":    true,
		"SYSTEMROOT": true, "SYSTEMDRIVE": true, "WINDIR": true, "COMSPEC": true,
		"TEMP": true, "TMP": true, "TMPDIR": true,
		"LANG": true, "LC_ALL": true,
	}
	kept := make([]string, 0, len(allow))
	for _, entry := range base {
		key, _, ok := strings.Cut(entry, "=")
		if !ok || !allow[strings.ToUpper(key)] {
			continue
		}
		kept = append(kept, entry)
	}
	return kept
}

// craftMinimalCommandEnv is the companion script environment. TEMP points at
// the scratch directory so a traceback or a temp file cannot reveal the user
// profile path that Windows puts in the default TEMP.
func craftMinimalCommandEnv(base []string, workingDir string) []string {
	env := craftMinimalEnviron(base)
	dir := strings.TrimSpace(workingDir)
	if dir == "" {
		return env
	}
	for _, key := range []string{"TEMP", "TMP", "TMPDIR"} {
		env = craftSetEnv(env, key, dir)
	}
	return env
}

func craftSetEnv(env []string, key, value string) []string {
	assignment := key + "=" + value
	for i, item := range env {
		name, _, ok := strings.Cut(item, "=")
		if ok && strings.EqualFold(name, key) {
			env[i] = assignment
			return env
		}
	}
	return append(env, assignment)
}

func buildCraftExecCommand(ctx context.Context, scriptPath, language string, runtimes craftRuntimeAvailability) (*exec.Cmd, error) {
	switch normalizeCraftLanguageKind(language) {
	case craftLanguagePython:
		if runtimes.Python == "" {
			return nil, fmt.Errorf("python runtime not found")
		}
		// Use the absolute path from runtimes (resolved via cmd /c where on
		// Windows) to ensure Python is found regardless of which shell is active.
		return craftExecCommand(ctx, runtimes.Python, scriptPath), nil
	case craftLanguageNode:
		if runtimes.Node == "" {
			return nil, fmt.Errorf("node runtime not found")
		}
		return craftExecCommand(ctx, runtimes.Node, scriptPath), nil
	case craftLanguagePowerShell:
		if runtimes.PowerShell == "" {
			return nil, fmt.Errorf("powershell runtime not found")
		}
		return craftExecCommand(ctx, runtimes.PowerShell, "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", scriptPath), nil
	default:
		if runtimes.Bash != "" {
			return craftExecCommand(ctx, runtimes.Bash, scriptPath), nil
		}
		if runtimes.PowerShell != "" {
			return craftExecCommand(ctx, runtimes.PowerShell, "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", scriptPath), nil
		}
		return nil, fmt.Errorf("no shell runtime found")
	}
}

// craftExecCommand installs a context watcher only for a real deadline.
// The renewal path passes a nil context and gets exec.Command. CommandContext
// rejects nil, and a Background context would still watch the process.
func craftExecCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	if ctx == nil {
		return exec.Command(name, args...)
	}
	return exec.CommandContext(ctx, name, args...)
}

// detectScriptLanguage guesses the best script language based on the task
// description and the current OS.
func detectScriptLanguage(task string) string {
	return detectScriptLanguageWithRuntime(task, detectAvailableScriptRuntimes())
}

func detectScriptLanguageWithRuntime(task string, runtimes craftRuntimeAvailability) string {
	lower := strings.ToLower(task)
	prefersPython := strings.Contains(lower, "python") || strings.Contains(lower, "pip") || strings.Contains(lower, "pandas") || strings.Contains(lower, "requests") || strings.Contains(lower, "csv") || strings.Contains(lower, "excel") || strings.Contains(lower, "xlsx") || strings.Contains(lower, "json") || strings.Contains(lower, "api")
	prefersNode := strings.Contains(lower, "node") || strings.Contains(lower, "npm") || strings.Contains(lower, "javascript") || strings.Contains(lower, "typescript")
	strongNode := prefersNode
	for _, word := range strings.Fields(lower) {
		if word == "js" {
			prefersNode = true
			strongNode = true
		}
	}
	prefersShell := strings.Contains(lower, "shell") || strings.Contains(lower, "bash") || strings.Contains(lower, "powershell") || strings.Contains(lower, "command") || strings.Contains(lower, "目录") || strings.Contains(lower, "文件")
	if strongNode && runtimes.Node != "" {
		return "node"
	}
	if prefersPython && runtimes.Python != "" {
		return "python"
	}
	if strongNode {
		return "node"
	}
	if prefersPython {
		return "python"
	}
	if prefersShell {
		if runtime.GOOS == "windows" && runtimes.PowerShell != "" {
			return "powershell"
		}
		if runtimes.Bash != "" {
			return "bash"
		}
	}
	// Default language selection: on Windows, prefer Node.js over Python
	// because Node.js is discoverable in all shell environments (cmd.exe,
	// sh.exe, PowerShell), while Python may only be in cmd.exe's PATH.
	// This avoids "exit status 9009" errors when craft_tool scripts run
	// in Git Bash where Python is not on PATH.
	if runtime.GOOS == "windows" {
		if runtimes.Node != "" && !prefersShell {
			return "node"
		}
		if runtimes.Python != "" && !prefersShell {
			return "python"
		}
		if runtimes.PowerShell != "" {
			return "powershell"
		}
		if runtimes.Bash != "" {
			return "bash"
		}
	} else {
		if runtimes.Python != "" && !prefersShell {
			return "python"
		}
		if runtimes.Bash != "" {
			return "bash"
		}
	}
	if runtimes.Node != "" {
		return "node"
	}
	return ""
}

func normalizeCraftLanguage(language string) string {
	return normalizeCraftLanguageKind(language).String()
}

// scriptExtension returns the file extension for a script language.
func scriptExtension(language string) string {
	return normalizeCraftLanguageKind(language).ScriptExtension()
}

// sanitizeFilename removes characters that are invalid in filenames.
// For CJK-only input (e.g. Chinese task descriptions), falls back to a
// short hash to avoid producing a generic "script" name.
func sanitizeFilename(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		} else if r == ' ' || r == '/' || r == '\\' {
			b.WriteRune('_')
		}
	}
	result := b.String()
	if result == "" {
		var h uint32
		for _, r := range s {
			h = h*31 + uint32(r)
		}
		return fmt.Sprintf("task_%08x", h)
	}
	return result
}

// generateSkillName creates a short skill name from the task description.
func generateSkillName(task string) string {
	name := task
	if len(name) > 30 {
		name = name[:30]
	}
	name = sanitizeFilename(name)
	if name == "" {
		name = "crafted_tool"
	}
	return "craft_" + strings.ToLower(name)
}

// extractTriggerKeywords keeps distinctive phrases from a task description.
// Generic fragments are dropped by the shared extractor so a learned skill
// cannot later bind on 工作区 or "from" alone.
func extractTriggerKeywords(task string) []string {
	return coretool.ExtractTriggerKeywords(task)
}

// buildRunCommand returns the shell command to execute a saved script.
func buildRunCommand(scriptPath, language string) string {
	switch normalizeCraftLanguageKind(language) {
	case craftLanguagePython:
		if runtime.GOOS == "windows" {
			return fmt.Sprintf("python \"%s\"", scriptPath)
		}
		return fmt.Sprintf("python3 \"%s\"", scriptPath)
	case craftLanguageNode:
		return fmt.Sprintf("node \"%s\"", scriptPath)
	case craftLanguagePowerShell:
		return fmt.Sprintf("powershell -NoProfile -ExecutionPolicy Bypass -File \"%s\"", scriptPath)
	default:
		if runtime.GOOS == "windows" {
			return fmt.Sprintf("powershell -NoProfile -ExecutionPolicy Bypass -File \"%s\"", scriptPath)
		}
		return fmt.Sprintf("bash \"%s\"", scriptPath)
	}
}

func firstNonEmptyCraftText(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
