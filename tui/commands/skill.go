package commands

import (
	"archive/zip"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/archiveutil"
	"github.com/RapidAI/CodeClaw/corelib/fileutil"
	"github.com/RapidAI/CodeClaw/corelib/skill"
)

// RunSkill 执行 skill 子命令。
//
// Search/install mirror Codex-style discoverability:
//
//	maclaw-tui skill search <query>
//	maclaw-tui skill install <skill-id|github-url|owner/repo>
//	maclaw-tui skill remove <name>
func RunSkill(args []string) error {
	// Action list must stay in sync with InstallCLICatalog["skill"] (install_cli_catalog.go).
	if len(args) == 0 {
		return NewUsageError("usage: maclaw-tui skill <list|search|install|add|delete|remove|backup|restore|import|export>")
	}
	switch args[0] {
	case "list":
		return skillList(args[1:])
	case "search":
		// Delegate to SkillHub search (SkillHub → ClawHub → GitHub fallbacks).
		return skillhubSearch(args[1:])
	case "install":
		return skillInstall(args[1:])
	case "add":
		return skillAdd(args[1:])
	case "delete", "remove", "uninstall", "rm":
		return skillDelete(args[1:])
	case "backup":
		return skillBackup(args[1:])
	case "restore":
		return skillRestore(args[1:])
	case "import":
		return skillImport(args[1:])
	case "export":
		return skillExport(args[1:])
	default:
		return NewUsageError("unknown skill action: %s\nusage: maclaw-tui skill <list|search|install|add|delete|backup|restore|import|export>", args[0])
	}
}

// skillInstall installs from SkillHub id, GitHub URL, or owner/repo.
func skillInstall(args []string) error {
	if len(args) == 0 {
		return NewUsageError("usage: maclaw-tui skill install <skill-id|github-url|owner/repo>")
	}
	// Keep flags for skillhub install/install-github; peel the target ref.
	target := ""
	passthrough := make([]string, 0, len(args))
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			passthrough = append(passthrough, a)
			continue
		}
		if target == "" {
			target = a
			continue
		}
		passthrough = append(passthrough, a)
	}
	if target == "" {
		return NewUsageError("usage: maclaw-tui skill install <skill-id|github-url|owner/repo>")
	}

	// GitHub URL or owner/repo → install-github.
	if strings.Contains(target, "github.com/") || strings.HasPrefix(target, "git@github.com:") {
		return skillhubInstallGitHub(append(passthrough, target))
	}
	if owner, repo, ok := parseOwnerRepo(target); ok {
		return skillhubInstallGitHub(append(passthrough, "https://github.com/"+owner+"/"+repo))
	}
	// Otherwise treat as SkillHub skill id.
	return skillhubInstall(append(passthrough, target))
}

// localSkillInfo 本地技能信息（从 YAML 读取）。
type localSkillInfo struct {
	Name        string   `yaml:"name" json:"name"`
	Description string   `yaml:"description" json:"description"`
	Triggers    []string `yaml:"triggers" json:"triggers"`
	Status      string   `yaml:"status" json:"status"`
}

func skillList(args []string) error {
	fs := flag.NewFlagSet("skill list", flag.ContinueOnError)
	fs.SetOutput(Stderr())
	jsonOut := fs.Bool("json", false, "JSON 格式输出")
	if err := fs.Parse(args); err != nil {
		return err
	}

	// Merge config-based skills with file-based skills (same as GUI loadSkills).
	store := NewFileConfigStore(ResolveDataDir())
	cfg, _ := store.LoadConfig()

	known := make(map[string]bool)
	var skills []localSkillInfo

	// Config skills first (highest priority).
	for _, s := range cfg.NLSkills {
		key := strings.ToLower(strings.TrimSpace(s.Name))
		if key != "" && known[key] {
			continue
		}
		skills = append(skills, localSkillInfo{
			Name:        s.Name,
			Description: s.Description,
			Triggers:    s.Triggers,
			Status:      s.Status,
		})
		if key != "" {
			known[key] = true
		}
	}

	// File-based skills from all scan roots.
	allFileSkills := skill.ScanAllSkillDirs()
	for _, s := range allFileSkills {
		key := strings.ToLower(strings.TrimSpace(s.Name))
		if key == "" || known[key] {
			continue
		}
		skills = append(skills, localSkillInfo{
			Name:        s.Name,
			Description: s.Description,
			Triggers:    s.Triggers,
			Status:      s.Status,
		})
		known[key] = true
	}

	if *jsonOut {
		return PrintJSON(skills)
	}
	if len(skills) == 0 {
		Println("No skills found.")
		roots := skill.SkillScanRoots()
		for _, r := range roots {
			Printf("  Scanned: %s\n", r)
		}
		return nil
	}
	Printf("%-20s %-8s %-30s %s\n", "NAME", "STATUS", "TRIGGERS", "DESCRIPTION")
	Println(strings.Repeat("-", 85))
	for _, s := range skills {
		triggers := strings.Join(s.Triggers, ", ")
		Printf("%-20s %-8s %-30s %s\n",
			TruncateDisplay(s.Name, 20),
			s.Status,
			TruncateDisplay(triggers, 30),
			TruncateDisplay(s.Description, 40))
	}
	return nil
}

func validateLocalSkillDirName(name string) (string, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || trimmed == "." || trimmed == ".." {
		return "", fmt.Errorf("invalid skill name %q", name)
	}
	if strings.ContainsAny(trimmed, "/\\\x00") || filepath.VolumeName(trimmed) != "" {
		return "", fmt.Errorf("invalid skill name %q: path separators are not allowed", name)
	}
	return trimmed, nil
}

func isProperSubdir(root, target string) bool {
	absRoot, err1 := filepath.Abs(root)
	absTarget, err2 := filepath.Abs(target)
	if err1 != nil || err2 != nil {
		return false
	}
	rel, err := filepath.Rel(absRoot, absTarget)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	return true
}

func skillAdd(args []string) error {
	fs := flag.NewFlagSet("skill add", flag.ContinueOnError)
	fs.SetOutput(Stderr())
	name := fs.String("name", "", "技能名称（必填）")
	desc := fs.String("desc", "", "技能描述")
	triggers := fs.String("triggers", "", "触发词（逗号分隔）")
	if err := fs.Parse(args); err != nil {
		return err
	}

	if strings.TrimSpace(*name) == "" {
		return NewUsageError("usage: skill add --name <name> [--desc <description>] [--triggers <t1,t2>]")
	}
	skillName, err := validateLocalSkillDirName(*name)
	if err != nil {
		return err
	}

	skillsRoot, err := skill.PrimarySkillsDir()
	if err != nil {
		return fmt.Errorf("cannot determine skills directory: %w", err)
	}
	skillDir := filepath.Join(skillsRoot, skillName)
	if !isProperSubdir(skillsRoot, skillDir) {
		return fmt.Errorf("invalid skill directory for %q", skillName)
	}
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		return fmt.Errorf("create skill directory: %w", err)
	}

	info := localSkillInfo{
		Name:        skillName,
		Description: strings.TrimSpace(*desc),
		Status:      "active",
	}
	if *triggers != "" {
		for _, raw := range strings.Split(*triggers, ",") {
			if t := strings.TrimSpace(raw); t != "" {
				info.Triggers = append(info.Triggers, t)
			}
		}
	}

	data, err := skill.FormatSkillYAMLFile(&skill.SkillYAMLFile{
		Name:        info.Name,
		Description: info.Description,
		Triggers:    info.Triggers,
		Status:      info.Status,
	})
	if err != nil {
		return fmt.Errorf("format skill.yaml: %w", err)
	}
	yamlPath := filepath.Join(skillDir, "skill.yaml")
	if err := fileutil.AtomicWriteFile(yamlPath, data, 0o644); err != nil {
		return fmt.Errorf("write skill.yaml: %w", err)
	}
	Printf("Skill '%s' created at %s\n", skillName, skillDir)
	return nil
}

func skillDelete(args []string) error {
	fs := flag.NewFlagSet("skill delete", flag.ContinueOnError)
	fs.SetOutput(Stderr())
	if err := fs.Parse(args); err != nil {
		return err
	}

	if fs.NArg() == 0 {
		return NewUsageError("usage: skill delete <name>")
	}
	name := fs.Arg(0)

	// Scan all roots once, then do two-pass lookup in memory:
	// pass 1 = exact Name match, pass 2 = flexible MatchesName fallback.
	roots := skill.SkillScanRoots()
	var allSkills []corelib.NLSkillEntry
	for _, root := range roots {
		allSkills = append(allSkills, skill.ScanSkillDirAll(root)...)
	}

	deleteDir := func(dir string) error {
		withinRoot := false
		for _, root := range roots {
			if isProperSubdir(root, dir) {
				withinRoot = true
				break
			}
		}
		if !withinRoot {
			return fmt.Errorf("refusing to delete skill directory outside configured skill roots: %s", dir)
		}
		if err := os.RemoveAll(dir); err != nil {
			return fmt.Errorf("delete skill: %w", err)
		}
		Printf("Skill '%s' deleted from %s.\n", name, dir)
		return nil
	}

	// Pass 1: exact Name match.
	for _, s := range allSkills {
		if s.Name == name && s.SkillDir != "" {
			return deleteDir(s.SkillDir)
		}
	}
	// Pass 2: flexible MatchesName fallback.
	for _, s := range allSkills {
		if s.MatchesName(name) && s.SkillDir != "" {
			return deleteDir(s.SkillDir)
		}
	}

	return fmt.Errorf("skill '%s' not found in any skill directory", name)
}

func skillsRoot() (string, error) {
	return skill.PrimarySkillsDir()
}

func skillBackup(args []string) error {
	fs := flag.NewFlagSet("skill backup", flag.ContinueOnError)
	fs.SetOutput(Stderr())
	outFile := fs.String("o", "", "输出 zip 路径（默认 skills_backup.zip）")
	if err := fs.Parse(args); err != nil {
		return err
	}

	root, err := skillsRoot()
	if err != nil {
		return err
	}
	rootInfo, err := os.Stat(root)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("skills directory does not exist: %s", root)
		}
		return fmt.Errorf("stat skills directory: %w", err)
	}
	if !rootInfo.IsDir() {
		return fmt.Errorf("skills path is not a directory: %s", root)
	}

	output := strings.TrimSpace(*outFile)
	if output == "" {
		output = "skills_backup.zip"
	}
	absOutput, _ := filepath.Abs(output)

	f, err := os.Create(output)
	if err != nil {
		return fmt.Errorf("create zip: %w", err)
	}
	succeeded := false
	defer func() {
		if !succeeded {
			_ = f.Close()
			_ = os.Remove(output)
		}
	}()

	w := zip.NewWriter(f)

	count := 0
	err = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() || !info.Mode().IsRegular() {
			return nil
		}
		if absOutput != "" {
			if absPath, absErr := filepath.Abs(path); absErr == nil && absPath == absOutput {
				return nil
			}
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		header, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		header.Name = filepath.ToSlash(rel)
		header.Method = zip.Deflate
		writer, err := w.CreateHeader(header)
		if err != nil {
			return err
		}
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(writer, file)
		closeErr := file.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		count++
		return nil
	})
	if err != nil {
		_ = w.Close()
		return fmt.Errorf("zip skills: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("finalize zip: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close zip: %w", err)
	}
	succeeded = true
	Printf("Skills backed up: %d files → %s\n", count, output)
	return nil
}

func skillRestore(args []string) error {
	fs := flag.NewFlagSet("skill restore", flag.ContinueOnError)
	fs.SetOutput(Stderr())
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		return NewUsageError("usage: skill restore <backup.zip>")
	}
	zipPath := fs.Arg(0)

	root, err := skillsRoot()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(root), 0o755); err != nil {
		return fmt.Errorf("create skills parent: %w", err)
	}
	stage, err := os.MkdirTemp(filepath.Dir(root), ".skill-restore-*")
	if err != nil {
		return fmt.Errorf("create skill restore staging directory: %w", err)
	}
	defer os.RemoveAll(stage)
	result := archiveutil.ExtractToDirectory(zipPath, stage, archiveutil.Limits{
		MaxInputBytes: 64 << 20,
		MaxFiles:      4_096,
		MaxFileBytes:  32 << 20,
		MaxTotalBytes: 256 << 20,
	})
	if !result.OK {
		return fmt.Errorf("extract skill backup: %s: %s", result.Code, result.Message)
	}
	if result.Format != archiveutil.FormatZIP {
		return fmt.Errorf("skill backup must be a ZIP archive, got %s", result.Format)
	}
	if err := restoreStagedSkillTree(stage, root); err != nil {
		return err
	}
	count := result.Files
	Printf("Skills restored: %d files from %s\n", count, zipPath)
	return nil
}

// restoreStagedSkillTree publishes an already-validated archive tree. Archive
// parsing and untrusted writes happen only in archiveutil's private staging
// directory; this function retains the historical restore behaviour of
// merging archive contents into the existing skills root.
func restoreStagedSkillTree(stage, root string) error {
	if err := os.MkdirAll(root, 0o755); err != nil {
		return fmt.Errorf("create skills directory: %w", err)
	}
	if err := archiveutil.MergeValidatedDirectory(stage, root); err != nil {
		return fmt.Errorf("restore staged skill backup: %w", err)
	}
	return nil
}

func skillExport(args []string) error {
	fs := flag.NewFlagSet("skill export", flag.ContinueOnError)
	fs.SetOutput(Stderr())
	outDir := fs.String("o", ".", "输出目录")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		return NewUsageError("usage: skill export <name> [-o <output-dir>]")
	}
	name, err := validateLocalSkillDirName(fs.Arg(0))
	if err != nil {
		return err
	}

	root, err := skillsRoot()
	if err != nil {
		return err
	}
	srcDir := filepath.Join(root, name)
	if !isProperSubdir(root, srcDir) {
		return fmt.Errorf("invalid skill directory for %q", name)
	}
	srcInfo, err := os.Stat(srcDir)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("skill '%s' not found at %s", name, srcDir)
		}
		return fmt.Errorf("stat skill '%s': %w", name, err)
	}
	if !srcInfo.IsDir() {
		return fmt.Errorf("skill '%s' is not a directory: %s", name, srcDir)
	}

	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		return fmt.Errorf("create output directory: %w", err)
	}
	zipPath := filepath.Join(*outDir, name+".zip")
	absZipPath, _ := filepath.Abs(zipPath)
	f, err := os.Create(zipPath)
	if err != nil {
		return fmt.Errorf("create zip: %w", err)
	}
	succeeded := false
	defer func() {
		if !succeeded {
			_ = f.Close()
			_ = os.Remove(zipPath)
		}
	}()

	w := zip.NewWriter(f)

	count := 0
	err = filepath.Walk(srcDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() || !info.Mode().IsRegular() {
			return nil
		}
		if absZipPath != "" {
			if absPath, absErr := filepath.Abs(path); absErr == nil && absPath == absZipPath {
				return nil
			}
		}
		rel, err := filepath.Rel(srcDir, path)
		if err != nil {
			return err
		}
		header, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		header.Name = filepath.ToSlash(filepath.Join(name, rel))
		header.Method = zip.Deflate
		writer, err := w.CreateHeader(header)
		if err != nil {
			return err
		}
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(writer, file)
		closeErr := file.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		count++
		return nil
	})
	if err != nil {
		_ = w.Close()
		return fmt.Errorf("zip skill: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("finalize zip: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close zip: %w", err)
	}
	succeeded = true
	Printf("Skill '%s' exported: %d files → %s\n", name, count, zipPath)
	return nil
}

func skillImport(args []string) error {
	fs := flag.NewFlagSet("skill import", flag.ContinueOnError)
	fs.SetOutput(Stderr())
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		return NewUsageError("usage: skill import <skill.zip>")
	}
	zipPath := fs.Arg(0)

	root, err := skillsRoot()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(root), 0o755); err != nil {
		return fmt.Errorf("create skills parent: %w", err)
	}
	stage, err := os.MkdirTemp(filepath.Dir(root), ".skill-import-*")
	if err != nil {
		return fmt.Errorf("create skill import staging directory: %w", err)
	}
	defer os.RemoveAll(stage)
	result := archiveutil.ExtractToDirectory(zipPath, stage, archiveutil.Limits{
		MaxInputBytes: 64 << 20,
		MaxFiles:      4_096,
		MaxFileBytes:  32 << 20,
		MaxTotalBytes: 256 << 20,
	})
	if !result.OK {
		return fmt.Errorf("extract skill package: %s: %s", result.Code, result.Message)
	}
	if result.Format != archiveutil.FormatZIP {
		return fmt.Errorf("skill package must be a ZIP archive, got %s", result.Format)
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return fmt.Errorf("create skills directory: %w", err)
	}
	count := result.Files
	entries, err := os.ReadDir(stage)
	if err != nil {
		return fmt.Errorf("read extracted skill package: %w", err)
	}
	skillName := ""
	if len(entries) > 0 {
		skillName = entries[0].Name()
	}
	if err := archiveutil.MergeValidatedDirectory(stage, root); err != nil {
		return fmt.Errorf("install imported skill package: %w", err)
	}
	Printf("Skill '%s' imported: %d files from %s\n", skillName, count, zipPath)
	return nil
}
