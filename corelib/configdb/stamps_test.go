package configdb

import (
	"encoding/json"
	"testing"
)

// A seeded default keeps the store's first stamp, and so does a key that
// moved in a bulk write; a key written later on its own carries a stamp of its
// own. That difference is what tells a machine-seeded value from a choice
// somebody made.
func TestKeySetAfterSeed(t *testing.T) {
	original := timeNowUnixNano
	t.Cleanup(func() { timeNowUnixNano = original })
	timeNowUnixNano = func() int64 { return 1_000 }
	dir := t.TempDir()
	path := DatabasePath(dir)

	if set, err := KeySetAfterSeed(path, "skill_evolution_enabled"); err != nil || set {
		t.Fatalf("missing store: set=%v err=%v", set, err)
	}
	// pet_enabled never moves, so the store keeps a key at its first stamp.
	if err := SaveEntries(path, map[string]json.RawMessage{
		"skill_evolution_enabled":   json.RawMessage(`false`),
		"skill_auto_upload_enabled": json.RawMessage(`false`),
		"pet_enabled":               json.RawMessage(`false`),
	}); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"skill_evolution_enabled", "skill_auto_upload_enabled", "pet_enabled"} {
		if set, err := KeySetAfterSeed(path, key); err != nil || set {
			t.Fatalf("seeded %s: set=%v err=%v, want the seed stamp", key, set, err)
		}
	}
	if set, err := KeySetAfterSeed(path, "never_stored"); err != nil || set {
		t.Fatalf("absent key: set=%v err=%v", set, err)
	}

	// A later transaction writes one key: it alone was set after the seed.
	timeNowUnixNano = func() int64 { return 2_000 }
	if err := SaveEntries(path, map[string]json.RawMessage{
		"skill_evolution_enabled": json.RawMessage(`true`),
	}); err != nil {
		t.Fatal(err)
	}
	if set, err := KeySetAfterSeed(path, "skill_evolution_enabled"); err != nil || !set {
		t.Fatalf("key written on its own: set=%v err=%v, want set", set, err)
	}
	if set, err := KeySetAfterSeed(path, "skill_auto_upload_enabled"); err != nil || set {
		t.Fatalf("untouched key: set=%v err=%v, want the seed stamp", set, err)
	}

	// A bulk write that moves it with other keys is a seeding or a restore,
	// not a choice about this one key.
	timeNowUnixNano = func() int64 { return 3_000 }
	if err := SaveEntries(path, map[string]json.RawMessage{
		"skill_evolution_enabled":   json.RawMessage(`false`),
		"skill_auto_upload_enabled": json.RawMessage(`true`),
		"language":                  json.RawMessage(`"en"`),
	}); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"skill_evolution_enabled", "skill_auto_upload_enabled"} {
		if set, err := KeySetAfterSeed(path, key); err != nil || set {
			t.Fatalf("bulk-written %s: set=%v err=%v, want not set", key, set, err)
		}
	}

	// A save that changes nothing keeps every stamp.
	timeNowUnixNano = func() int64 { return 4_000 }
	if err := SaveEntries(path, map[string]json.RawMessage{
		"skill_evolution_enabled": json.RawMessage(`false`),
	}); err != nil {
		t.Fatal(err)
	}
	if set, err := KeySetAfterSeed(path, "skill_evolution_enabled"); err != nil || set {
		t.Fatalf("after a no-op save: set=%v err=%v", set, err)
	}
}
