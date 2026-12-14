package skill

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestEvolutionCompensationCheckSkipsTheReadWhenTheQueueIsUnchanged(t *testing.T) {
	base := t.TempDir()
	oldBase := corelib.MaclawBaseDir()
	corelib.SetMaclawBaseDir(base)
	t.Cleanup(func() { corelib.SetMaclawBaseDir(oldBase) })

	reads := 0
	evolutionCompensationBeforeRead = func() { reads++ }
	t.Cleanup(func() { evolutionCompensationBeforeRead = nil })

	if err := CheckEvolutionCompensationQueue(); err != nil {
		t.Fatal(err)
	}
	if err := CheckEvolutionCompensationQueue(); err != nil {
		t.Fatal(err)
	}
	if reads != 0 {
		t.Fatalf("a missing queue was read %d times", reads)
	}

	record := newEvolutionCompensationRecord("req-cache", "cache-skill", "repair", filepath.Join(base, "skill.yaml"), nil, false, nil, "")
	if err := appendEvolutionCompensation(record); err != nil {
		t.Fatal(err)
	}
	if err := CheckEvolutionCompensationQueue(); err != nil {
		t.Fatal(err)
	}
	if reads != 2 {
		t.Fatalf("first look at a current queue read %d times, want 2", reads)
	}
	if err := CheckEvolutionCompensationQueue(); err != nil {
		t.Fatal(err)
	}
	if reads != 2 {
		t.Fatalf("an unchanged queue was read again, reads=%d", reads)
	}

	path := DefaultEvolutionCompensationPath()
	if err := os.WriteFile(path, []byte("{\"schema_version\":\"1\",\"skill\":\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := CheckEvolutionCompensationQueue(); err == nil {
		t.Fatal("a corrupt queue was accepted")
	}
	afterCorrupt := reads
	if afterCorrupt <= 2 {
		t.Fatal("a corrupt queue was not read")
	}
	if err := CheckEvolutionCompensationQueue(); err == nil {
		t.Fatal("a corrupt queue was accepted on the next check")
	}
	if reads <= afterCorrupt {
		t.Fatal("a corrupt queue was cached")
	}
}

func TestEvolutionCompensationAdmissionReusesAnUnchangedQueue(t *testing.T) {
	base := t.TempDir()
	oldBase := corelib.MaclawBaseDir()
	corelib.SetMaclawBaseDir(base)
	t.Cleanup(func() {
		corelib.SetMaclawBaseDir(oldBase)
		forgetCompensationQueueCheckCache()
	})

	reads := 0
	evolutionCompensationBeforeRead = func() { reads++ }
	t.Cleanup(func() { evolutionCompensationBeforeRead = nil })

	pipeline := &EvolutionPipeline{}
	if pipeline.HasPendingCompensation("cache-skill") {
		t.Fatal("a missing queue blocked a skill")
	}
	if pipeline.HasPendingCompensation("cache-skill") {
		t.Fatal("a missing queue blocked a skill on the next check")
	}
	if reads != 0 {
		t.Fatalf("a missing queue was read %d times", reads)
	}

	record := newEvolutionCompensationRecord("req-admit", "cache-skill", "repair", filepath.Join(base, "skill.yaml"), nil, false, nil, "")
	if err := appendEvolutionCompensation(record); err != nil {
		t.Fatal(err)
	}
	if !pipeline.HasPendingCompensation("cache-skill") {
		t.Fatal("the pending skill was not blocked")
	}
	if reads != 1 {
		t.Fatalf("first admission read %d times, want 1", reads)
	}
	if !pipeline.HasPendingCompensation("cache-skill") {
		t.Fatal("the pending skill was not blocked on the next check")
	}
	if pipeline.HasPendingCompensation("other-skill") {
		t.Fatal("a different skill was blocked")
	}
	if reads != 1 {
		t.Fatalf("an unchanged queue was read again, reads=%d", reads)
	}

	path := DefaultEvolutionCompensationPath()
	if err := os.WriteFile(path, []byte("{\"schema_version\":\"1\",\"skill\":\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !pipeline.HasPendingCompensation("cache-skill") {
		t.Fatal("a corrupt queue did not fail closed")
	}
	afterCorrupt := reads
	if afterCorrupt <= 1 {
		t.Fatal("a corrupt queue was not read")
	}
	if !pipeline.HasPendingCompensation("cache-skill") {
		t.Fatal("a corrupt queue did not fail closed on the next check")
	}
	if reads <= afterCorrupt {
		t.Fatal("a corrupt queue was cached")
	}
}
