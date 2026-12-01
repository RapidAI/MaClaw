package guiapp

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/memory"
)

func TestConnectTaskGitPersistsNonSecretRepositoryBinding(t *testing.T) {
	app := newProjectSearchTestApp(t)
	task := app.createTaskRecordWithWorkingDir("Local coding", "Build the app", []string{
		taskManagementTag,
		taskUserCreatedTag,
		taskCodingDevTag,
	}, "", true)
	if task.ID == "" {
		t.Fatal("expected a created task")
	}

	view, err := app.ConnectTaskGit(task.ID, CloudGitConnect{
		Service:     "github",
		Repo:        "acme/app.git/",
		Token:       "secret-token",
		AuthorName:  "Ada",
		AuthorEmail: "ada@example.com",
	})
	if err != nil {
		t.Fatalf("ConnectTaskGit: %v", err)
	}
	if !view.Connected || view.Service != "github" || view.Origin != "https://github.com" || view.Repo != "acme/app" {
		t.Fatalf("unexpected view: %+v", view)
	}
	if view.AuthorName != "" || view.AuthorEmail != "" || view.Source != "" {
		t.Fatalf("task binding leaked authorization metadata: %+v", view)
	}
	rec := app.memoryStore.ProjectIndex().Get(task.ID)
	if rec == nil {
		t.Fatal("task disappeared from project index")
	}
	for _, tag := range rec.Tags {
		if strings.Contains(tag, "secret-token") {
			t.Fatalf("token persisted in task tag %q", tag)
		}
	}
	got, err := app.GetTaskGit(task.ID)
	if err != nil {
		t.Fatalf("GetTaskGit: %v", err)
	}
	if got != view {
		t.Fatalf("GetTaskGit = %+v, want %+v", got, view)
	}

	listed := app.SearchTasks("", 50)
	found := false
	for _, item := range listed {
		if item.ID == task.ID {
			found = true
			if item.Git == nil || *item.Git != view {
				t.Fatalf("task list git = %+v, want %+v", item.Git, view)
			}
		}
	}
	if !found {
		t.Fatal("task missing from SearchTasks")
	}

	app.stopMemoryPipelineSchedule("task-git-reopen")
	app.memoryStore.Stop()
	reopened, err := memory.OpenDataDirStore(app.getMaclawBaseDir(), memory.StoreModeSQLite)
	if err != nil {
		t.Fatalf("reopen memory store: %v", err)
	}
	app.memoryStore = reopened
	persisted := reopened.ProjectIndex().ListAllMatching(func(rec memory.ProjectRecord) bool {
		return rec.Name == "Local coding"
	})
	if len(persisted) != 1 {
		t.Fatalf("persisted task records = %d, want 1", len(persisted))
	}
	got, err = app.GetTaskGit(persisted[0].ProjectPath)
	if err != nil {
		t.Fatalf("GetTaskGit after reopen: %v", err)
	}
	if got != view {
		t.Fatalf("persisted git = %+v, want %+v", got, view)
	}
}

func TestConnectTaskGitSupportsRemoteCodingAndRejectsCloudTasks(t *testing.T) {
	app := newProjectSearchTestApp(t)
	remote := app.createTaskRecordWithWorkingDir("Remote coding", "Fix the server", []string{
		taskManagementTag,
		taskUserCreatedTag,
		taskRemoteCodingDevTag,
		"remote_host:example.test",
		"remote_user:ubuntu",
		"remote_workdir:/srv/app",
	}, "", true)
	if _, err := app.ConnectTaskGit(remote.ID, CloudGitConnect{
		Service:     "gitlab",
		Origin:      "https://gitlab.example.test/",
		Repo:        "group/sub/app",
		AuthorName:  "Ada",
		AuthorEmail: "ada@example.com",
	}); err != nil {
		t.Fatalf("ConnectTaskGit remote: %v", err)
	}
	got, err := app.GetTaskGit(remote.ID)
	if err != nil {
		t.Fatalf("GetTaskGit remote: %v", err)
	}
	if got.Origin != "https://gitlab.example.test" || got.Repo != "group/sub/app" {
		t.Fatalf("unexpected remote binding: %+v", got)
	}

	cloud := app.createTaskRecordWithWorkingDir("Cloud coding", "Cloud work", []string{
		taskManagementTag,
		taskUserCreatedTag,
		taskCodingDevTag,
		cloudWorkspaceTag("cws_test"),
	}, "", true)
	if _, err := app.ConnectTaskGit(cloud.ID, CloudGitConnect{Service: "github", Repo: "acme/app"}); err == nil {
		t.Fatal("cloud task unexpectedly accepted a local repository binding")
	}
}

func TestConnectTaskGitSurvivesRemoteMetadataUpdate(t *testing.T) {
	app := newProjectSearchTestApp(t)
	remote := app.createTaskRecordWithWorkingDir("Remote coding", "Fix the server", []string{
		taskManagementTag,
		taskUserCreatedTag,
		taskRemoteCodingDevTag,
		"remote_host:example.test",
		"remote_user:ubuntu",
		"remote_workdir:/srv/app",
	}, "", true)
	want, err := app.ConnectTaskGit(remote.ID, CloudGitConnect{
		Service: "gitlab",
		Origin:  "https://gitlab.example.test",
		Repo:    "group/app",
	})
	if err != nil {
		t.Fatalf("ConnectTaskGit: %v", err)
	}
	if err := app.UpdateRemoteCodingTaskMeta(remote.ID, "other.example.test", "deploy", "/srv/other", 2222); err != nil {
		t.Fatalf("UpdateRemoteCodingTaskMeta: %v", err)
	}
	got, err := app.GetTaskGit(remote.ID)
	if err != nil {
		t.Fatalf("GetTaskGit: %v", err)
	}
	if got != want {
		t.Fatalf("repository association after SSH metadata edit = %+v, want %+v", got, want)
	}
}

func TestConnectTaskGitPreservesRefOnlyForSameRepository(t *testing.T) {
	app := newProjectSearchTestApp(t)
	task := app.createTaskRecordWithWorkingDir("Ref coding", "Build the app", []string{
		taskManagementTag,
		taskUserCreatedTag,
		taskCodingDevTag,
	}, "", true)

	first, err := app.ConnectTaskGit(task.ID, CloudGitConnect{
		Service: "github",
		Repo:    "acme/app",
		Ref:     "feature/task-repo",
		Source:  "account",
	})
	if err != nil {
		t.Fatalf("ConnectTaskGit with metadata-only account source: %v", err)
	}
	if first.Ref != "feature/task-repo" {
		t.Fatalf("ref = %q", first.Ref)
	}
	reconnected, err := app.ConnectTaskGit(task.ID, CloudGitConnect{Service: "github", Repo: "acme/app"})
	if err != nil {
		t.Fatalf("ConnectTaskGit reconnect: %v", err)
	}
	if reconnected.Ref != first.Ref {
		t.Fatalf("reconnect cleared ref: got %+v, want %+v", reconnected, first)
	}
	changed, err := app.ConnectTaskGit(task.ID, CloudGitConnect{Service: "github", Repo: "acme/other"})
	if err != nil {
		t.Fatalf("ConnectTaskGit changed repo: %v", err)
	}
	if changed.Ref != "" {
		t.Fatalf("changed repository inherited ref: %+v", changed)
	}
}

func TestConnectTaskGitRollsBackWhenFlushFails(t *testing.T) {
	app := newProjectSearchTestApp(t)
	task := app.createTaskRecordWithWorkingDir("Flush coding", "Build the app", []string{
		taskManagementTag,
		taskUserCreatedTag,
		taskCodingDevTag,
	}, "", true)
	if _, err := app.ConnectTaskGit(task.ID, CloudGitConnect{Service: "github", Repo: "acme/before"}); err != nil {
		t.Fatalf("ConnectTaskGit initial: %v", err)
	}

	originalFlush := taskGitFlush
	flushCalls := 0
	taskGitFlush = func(store *memory.Store) error {
		flushCalls++
		if flushCalls == 1 {
			return errors.New("flush failed")
		}
		return originalFlush(store)
	}
	t.Cleanup(func() { taskGitFlush = originalFlush })
	if _, err := app.ConnectTaskGit(task.ID, CloudGitConnect{Service: "github", Repo: "acme/after"}); err == nil {
		t.Fatal("expected flush failure")
	}
	if flushCalls != 2 {
		t.Fatalf("flush calls = %d, want failed write plus rollback write", flushCalls)
	}
	got, err := app.GetTaskGit(task.ID)
	if err != nil {
		t.Fatalf("GetTaskGit after rollback: %v", err)
	}
	if got.Repo != "acme/before" {
		t.Fatalf("failed bind was not rolled back: %+v", got)
	}

	app.stopMemoryPipelineSchedule("task-git-rollback-reopen")
	app.memoryStore.Stop()
	reopened, err := memory.OpenDataDirStore(app.getMaclawBaseDir(), memory.StoreModeSQLite)
	if err != nil {
		t.Fatalf("reopen memory store: %v", err)
	}
	app.memoryStore = reopened
	got, err = app.GetTaskGit(task.ID)
	if err != nil {
		t.Fatalf("GetTaskGit after rollback reopen: %v", err)
	}
	if got.Repo != "acme/before" {
		t.Fatalf("rollback was not durable: %+v", got)
	}
}

func TestConnectTaskGitDoesNotAdoptContentDuplicateDuringRollback(t *testing.T) {
	app := newProjectSearchTestApp(t)
	task := app.createTaskRecordWithWorkingDir("Dedup coding", "Build the app", []string{
		taskManagementTag,
		taskUserCreatedTag,
		taskCodingDevTag,
	}, "", true)
	taskFile := filepath.Join(task.ID, "task.md")
	data, err := os.ReadFile(taskFile)
	if err != nil {
		t.Fatalf("read task.md: %v", err)
	}
	const duplicateID = "task-git-content-duplicate"
	if err := app.memoryStore.Save(memory.Entry{
		ID:       duplicateID,
		Title:    "Unrelated artifact",
		Content:  string(data),
		Category: memory.CategoryTaskArtifact,
		Tags:     []string{"unrelated-artifact"},
		Boundary: &memory.MemoryBoundary{ProjectPath: filepath.Join(t.TempDir(), "other-project")},
	}); err != nil {
		t.Fatalf("seed content duplicate: %v", err)
	}

	originalFlush := taskGitFlush
	flushCalls := 0
	taskGitFlush = func(store *memory.Store) error {
		flushCalls++
		if flushCalls == 1 {
			return errors.New("flush failed")
		}
		return originalFlush(store)
	}
	t.Cleanup(func() { taskGitFlush = originalFlush })
	if _, err := app.ConnectTaskGit(task.ID, CloudGitConnect{Service: "github", Repo: "acme/app"}); err == nil {
		t.Fatal("expected flush failure")
	}
	if flushCalls != 2 {
		t.Fatalf("flush calls = %d, want failed write plus rollback write", flushCalls)
	}
	duplicate := app.memoryStore.SearchDirectByID(duplicateID)
	if len(duplicate) != 1 {
		t.Fatalf("rollback deleted the pre-existing content duplicate: %+v", duplicate)
	}
	if duplicate[0].Title != "Unrelated artifact" || duplicate[0].Content != string(data) {
		t.Fatalf("content duplicate was changed: %+v", duplicate[0])
	}
	got, err := app.GetTaskGit(task.ID)
	if err != nil {
		t.Fatalf("GetTaskGit: %v", err)
	}
	if got.Connected {
		t.Fatalf("failed bind remained visible: %+v", got)
	}
}

func TestConnectTaskGitRollbackPreservesProjectSedimentTags(t *testing.T) {
	app := newProjectSearchTestApp(t)
	task := app.createTaskRecordWithWorkingDir("Rollback coding", "Build the app", []string{
		taskManagementTag,
		taskUserCreatedTag,
		taskCodingDevTag,
	}, "", true)
	if _, err := app.ConnectTaskGit(task.ID, CloudGitConnect{Service: "github", Repo: "acme/before"}); err != nil {
		t.Fatalf("ConnectTaskGit initial: %v", err)
	}
	pi := app.memoryStore.ProjectIndex()
	pi.ReplacePrefixedTags(task.ID, nil, []string{"sediment:unrelated-output"})

	originalFlush := taskGitFlush
	flushCalls := 0
	taskGitFlush = func(store *memory.Store) error {
		flushCalls++
		if flushCalls == 1 {
			return errors.New("flush failed")
		}
		return originalFlush(store)
	}
	t.Cleanup(func() { taskGitFlush = originalFlush })
	if _, err := app.ConnectTaskGit(task.ID, CloudGitConnect{Service: "github", Repo: "acme/after"}); err == nil {
		t.Fatal("expected flush failure")
	}
	rec := pi.Get(task.ID)
	if rec == nil || !containsString(rec.Tags, "sediment:unrelated-output") {
		t.Fatalf("rollback lost project-only tag: %+v", rec)
	}
	got, err := app.GetTaskGit(task.ID)
	if err != nil {
		t.Fatalf("GetTaskGit after rollback: %v", err)
	}
	if got.Repo != "acme/before" {
		t.Fatalf("rollback changed repository binding: %+v", got)
	}
}

func TestConnectTaskGitDoesNotCopyProjectSedimentTagsToArtifact(t *testing.T) {
	app := newProjectSearchTestApp(t)
	task := app.createTaskRecordWithWorkingDir("Clean coding", "Build the app", []string{
		taskManagementTag,
		taskUserCreatedTag,
		taskCodingDevTag,
	}, "", true)
	pi := app.memoryStore.ProjectIndex()
	pi.ReplacePrefixedTags(task.ID, nil, []string{"sediment:unrelated-output"})
	if _, err := app.ConnectTaskGit(task.ID, CloudGitConnect{Service: "github", Repo: "acme/app"}); err != nil {
		t.Fatalf("ConnectTaskGit: %v", err)
	}
	identityPath := taskArtifactIdentityPath(task.ID, pi.Get(task.ID).Tags)
	entry, ok := taskGitArtifactEntry(app.memoryStore, []string{taskLegacyManualTag, taskLegacyRecentTag, identityPath})
	if !ok {
		t.Fatal("task artifact not found")
	}
	for _, tag := range entry.Tags {
		if tag == "sediment:unrelated-output" {
			t.Fatalf("project sediment copied onto task artifact: %+v", entry.Tags)
		}
	}
	if rec := pi.Get(task.ID); rec == nil || !containsString(rec.Tags, "sediment:unrelated-output") {
		t.Fatalf("project index lost unrelated tag: %+v", rec)
	}
}

func TestConnectTaskGitFailsBeforeBindingWhenTaskFileCannotBeWritten(t *testing.T) {
	app := newProjectSearchTestApp(t)
	task := app.createTaskRecordWithWorkingDir("Readonly coding", "Build the app", []string{
		taskManagementTag,
		taskUserCreatedTag,
		taskCodingDevTag,
	}, "", true)
	taskFile := filepath.Join(task.ID, "task.md")
	if err := os.Remove(taskFile); err != nil {
		t.Fatalf("remove task.md: %v", err)
	}
	if err := os.Mkdir(taskFile, 0o755); err != nil {
		t.Fatalf("replace task.md with directory: %v", err)
	}
	if _, err := app.ConnectTaskGit(task.ID, CloudGitConnect{Service: "github", Repo: "acme/app"}); err == nil {
		t.Fatal("expected task.md write failure")
	}
	got, err := app.GetTaskGit(task.ID)
	if err != nil {
		t.Fatalf("GetTaskGit: %v", err)
	}
	if got.Connected {
		t.Fatalf("binding persisted after task.md failure: %+v", got)
	}
}

func TestConnectTaskGitAcceptsWindowsPathCaseVariant(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows path casing")
	}
	app := newProjectSearchTestApp(t)
	task := app.createTaskRecordWithWorkingDir("Case coding", "Build the app", []string{
		taskManagementTag,
		taskUserCreatedTag,
		taskCodingDevTag,
	}, "", true)
	if _, err := app.ConnectTaskGit(strings.ToUpper(task.ID), CloudGitConnect{Service: "github", Repo: "acme/app"}); err != nil {
		t.Fatalf("ConnectTaskGit with case variant: %v", err)
	}
	got, err := app.GetTaskGit(task.ID)
	if err != nil {
		t.Fatalf("GetTaskGit after case-variant connect: %v", err)
	}
	if got.Repo != "acme/app" {
		t.Fatalf("case-variant connect did not update the task: %+v", got)
	}
}

func TestConnectTaskGitRejectsTaskDeletionWithoutResurrectingArtifact(t *testing.T) {
	app := newProjectSearchTestApp(t)
	task := app.createTaskRecordWithWorkingDir("Deleting coding", "Build the app", []string{
		taskManagementTag,
		taskUserCreatedTag,
		taskCodingDevTag,
	}, "", true)
	if _, err := app.ConnectTaskGit(task.ID, CloudGitConnect{Service: "github", Repo: "acme/before"}); err != nil {
		t.Fatalf("ConnectTaskGit initial: %v", err)
	}
	identity := []string{taskLegacyManualTag, taskLegacyRecentTag, taskArtifactIdentityPath(task.ID, app.memoryStore.ProjectIndex().Get(task.ID).Tags)}
	before, ok := taskGitArtifactEntry(app.memoryStore, identity)
	if !ok {
		t.Fatal("task artifact not found")
	}

	originalHook := deleteTaskDurableStarted
	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	free := func() { releaseOnce.Do(func() { close(release) }) }
	deleteTaskDurableStarted = func() {
		close(started)
		<-release
	}
	done := make(chan struct{})
	var deleteErr error
	go func() {
		deleteErr = app.DeleteTask(task.ID)
		close(done)
	}()
	t.Cleanup(func() {
		free()
		deleteTaskDurableStarted = originalHook
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("DeleteTask did not finish after release")
		}
	})
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("DeleteTask did not reach durable deletion")
	}

	if _, err := app.ConnectTaskGit(task.ID, CloudGitConnect{Service: "github", Repo: "acme/after"}); err == nil {
		t.Fatal("binding unexpectedly succeeded while task was deleting")
	}
	during, ok := taskGitArtifactEntry(app.memoryStore, identity)
	if !ok || during.ID != before.ID || during.Content != before.Content || len(during.Tags) != len(before.Tags) {
		t.Fatalf("deleting task artifact was modified: before=%+v during=%+v", before, during)
	}
	for _, tag := range before.Tags {
		if !containsString(during.Tags, tag) {
			t.Fatalf("deleting task artifact lost tag %q", tag)
		}
	}

	free()
	select {
	case <-done:
		if deleteErr != nil {
			t.Fatalf("DeleteTask: %v", deleteErr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("DeleteTask did not finish")
	}
	if _, err := app.ConnectTaskGit(task.ID, CloudGitConnect{Service: "github", Repo: "acme/after"}); err == nil {
		t.Fatal("binding unexpectedly succeeded after task deletion")
	}
	if entries := app.memoryStore.SearchDirectByID(before.ID); len(entries) != 0 {
		t.Fatalf("binding resurrected deleted task artifact: %+v", entries)
	}
}

func TestDuplicateTaskPreservesRepositoryAssociation(t *testing.T) {
	app := newProjectSearchTestApp(t)
	source := app.createTaskRecordWithWorkingDir("Bound coding", "Build the app", []string{
		taskManagementTag,
		taskUserCreatedTag,
		taskCodingDevTag,
	}, "", true)
	want, err := app.ConnectTaskGit(source.ID, CloudGitConnect{
		Service: "gitlab",
		Origin:  "https://gitlab.example.test",
		Repo:    "group/app",
		Ref:     "feature/copy",
		Dir:     "services/api",
	})
	if err != nil {
		t.Fatalf("ConnectTaskGit: %v", err)
	}
	copied, err := app.DuplicateTask(source.ID)
	if err != nil {
		t.Fatalf("DuplicateTask: %v", err)
	}
	got, err := app.GetTaskGit(copied.ProjectPath)
	if err != nil {
		t.Fatalf("GetTaskGit copy: %v", err)
	}
	if got != want {
		t.Fatalf("copied repository association = %+v, want %+v", got, want)
	}
}

func TestTaskGitViewFromTagsRejectsMalformedBindings(t *testing.T) {
	tests := []struct {
		name string
		tags []string
	}{
		{name: "provider", tags: []string{taskGitServiceTagPrefix + "bitbucket", taskGitRepoTagPrefix + "acme/app"}},
		{name: "origin", tags: []string{taskGitServiceTagPrefix + "gitlab", taskGitOriginTagPrefix + "http://gitlab.com", taskGitRepoTagPrefix + "acme/app"}},
		{name: "repo traversal", tags: []string{taskGitServiceTagPrefix + "gitlab", taskGitRepoTagPrefix + "acme/../app"}},
		{name: "ref", tags: []string{taskGitServiceTagPrefix + "github", taskGitRepoTagPrefix + "acme/app", taskGitRefTagPrefix + "bad ref"}},
		{name: "gitlab on github", tags: []string{taskGitServiceTagPrefix + "gitlab", taskGitOriginTagPrefix + "https://github.com", taskGitRepoTagPrefix + "acme/app"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := taskGitViewFromTags(tt.tags); got.Connected {
				t.Fatalf("malformed binding surfaced: %+v", got)
			}
		})
	}
}

func TestConnectTaskGitSubdirectoryRoundTripAndClear(t *testing.T) {
	app := newProjectSearchTestApp(t)
	task := app.createTaskRecordWithWorkingDir("Local coding", "Build the module", []string{
		taskManagementTag,
		taskUserCreatedTag,
		taskCodingDevTag,
	}, "", true)
	view, err := app.ConnectTaskGit(task.ID, CloudGitConnect{
		Service: "gitlab",
		Origin:  "https://gitlab.example.test",
		Repo:    "group/app",
		Ref:     "main",
		Dir:     ` .\modules\foo\ `,
	})
	if err != nil {
		t.Fatalf("ConnectTaskGit: %v", err)
	}
	if view.Dir != "modules/foo" || view.Ref != "main" || view.Service != "gitlab" {
		t.Fatalf("unexpected view: %+v", view)
	}
	got, err := app.GetTaskGit(task.ID)
	if err != nil {
		t.Fatalf("GetTaskGit: %v", err)
	}
	if got != view {
		t.Fatalf("GetTaskGit = %+v, want %+v", got, view)
	}

	cleared, err := app.ConnectTaskGit(task.ID, CloudGitConnect{
		Service: "gitlab",
		Origin:  "https://gitlab.example.test",
		Repo:    "group/app",
	})
	if err != nil {
		t.Fatalf("clear dir: %v", err)
	}
	if cleared.Dir != "" || cleared.Ref != "main" || cleared.Repo != "group/app" {
		t.Fatalf("cleared binding = %+v", cleared)
	}
	rec := app.memoryStore.ProjectIndex().Get(task.ID)
	if rec == nil {
		t.Fatal("task disappeared")
	}
	for _, tag := range rec.Tags {
		if strings.HasPrefix(tag, taskGitDirTagPrefix) {
			t.Fatalf("directory tag remained: %s", tag)
		}
	}
}

func TestTaskGitViewFromTagsDropsBadSubdirectory(t *testing.T) {
	got := taskGitViewFromTags([]string{
		taskGitServiceTagPrefix + "gitlab",
		taskGitOriginTagPrefix + "https://gitlab.example.test",
		taskGitRepoTagPrefix + "group/app",
		taskGitDirTagPrefix + "modules/../../etc",
	})
	if !got.Connected || got.Repo != "group/app" || got.Dir != "" || got.Origin != "https://gitlab.example.test" {
		t.Fatalf("bad directory hid the repository: %+v", got)
	}
}

func TestNormalizeTaskGitConnectRejectsUnsafeValues(t *testing.T) {
	tests := []struct {
		name string
		body CloudGitConnect
	}{
		{name: "provider", body: CloudGitConnect{Service: "bitbucket", Repo: "acme/app"}},
		{name: "origin", body: CloudGitConnect{Service: "gitlab", Origin: "http://gitlab.com", Repo: "acme/app"}},
		{name: "origin userinfo", body: CloudGitConnect{Service: "gitlab", Origin: "https://user:pass@gitlab.com", Repo: "acme/app"}},
		{name: "origin query", body: CloudGitConnect{Service: "gitlab", Origin: "https://gitlab.com?token=x", Repo: "acme/app"}},
		{name: "origin fragment", body: CloudGitConnect{Service: "gitlab", Origin: "https://gitlab.com/#repo", Repo: "acme/app"}},
		{name: "github host", body: CloudGitConnect{Service: "github", Origin: "https://git.example.com", Repo: "acme/app"}},
		{name: "repo depth", body: CloudGitConnect{Service: "github", Repo: "acme/team/app"}},
		{name: "repo traversal", body: CloudGitConnect{Service: "gitlab", Repo: "acme/../app"}},
		{name: "repo query", body: CloudGitConnect{Service: "gitlab", Repo: "acme/app?token=x"}},
		{name: "repo encoded separator", body: CloudGitConnect{Service: "gitlab", Repo: "acme/app%2Fother"}},
		{name: "ref", body: CloudGitConnect{Service: "github", Repo: "acme/app", Ref: "feature bad"}},
		{name: "ref traversal after suffix", body: CloudGitConnect{Service: "github", Repo: "acme/app.git/../other"}},
		{name: "ref hidden", body: CloudGitConnect{Service: "github", Repo: "acme/app", Ref: ".hidden"}},
		{name: "ref lock", body: CloudGitConnect{Service: "github", Repo: "acme/app", Ref: "foo.lock"}},
		{name: "ref trailing dot", body: CloudGitConnect{Service: "github", Repo: "acme/app", Ref: "foo."}},
		{name: "gitlab on github", body: CloudGitConnect{Service: "gitlab", Origin: "https://github.com", Repo: "acme/app"}},
		{name: "gitlab on www github", body: CloudGitConnect{Service: "gitlab", Origin: "https://www.github.com", Repo: "acme/app"}},
		{name: "dir traversal", body: CloudGitConnect{Service: "github", Repo: "acme/app", Dir: "modules/../../etc"}},
		{name: "dir absolute", body: CloudGitConnect{Service: "github", Repo: "acme/app", Dir: `C:\modules\foo`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := normalizeTaskGitConnect(tt.body); err == nil {
				t.Fatalf("expected %s to be rejected", tt.name)
			}
		})
	}
}
