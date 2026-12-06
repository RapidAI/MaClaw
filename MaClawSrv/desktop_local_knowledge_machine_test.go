package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/knowledge"
)

// Every hit says which computer it came from. The payload's local_machine
// names the computer that answered; the hit names the computer the note
// lives on. A person with two computers has two libraries, and a bot that
// cannot tell them apart quotes the wrong one.
func TestMergeLocalKnowledgeHitsNamesTheComputerOfEveryHit(t *testing.T) {
	local := []knowledge.SearchResult{{
		Source: knowledge.Source{ID: "src_local", Title: "local note", MachineID: "m_desktop"},
	}}
	cloud := []knowledge.SearchResult{{
		Source: knowledge.Source{ID: "src_cloud", Title: "cloud note", MachineID: "m_other"},
	}}

	merged := mergeLocalKnowledgeHits(local, cloud, 8)
	if len(merged) != 2 {
		t.Fatalf("merged %d hits, want 2", len(merged))
	}
	want := map[string]string{"src_local": "m_desktop", "src_cloud": "m_other"}
	for _, hit := range merged {
		sourceID, _ := hit["source"].(map[string]any)
		id, _ := sourceID["id"].(string)
		machine, _ := hit["source_machine"].(string)
		if machine != want[id] {
			t.Fatalf("hit %s machine = %q, want %q", id, machine, want[id])
		}
	}
}

// A note with no computer (the cloud's own note) names no computer.
func TestMergeLocalKnowledgeHitsLeavesTheComputerEmptyWhenThereIsNone(t *testing.T) {
	merged := mergeLocalKnowledgeHits(nil, []knowledge.SearchResult{{
		Source: knowledge.Source{ID: "src_cloud", Title: "cloud note"},
	}}, 8)
	if len(merged) != 1 {
		t.Fatalf("merged %d hits, want 1", len(merged))
	}
	if _, ok := merged[0]["source_machine"]; ok {
		t.Fatalf("hit named a computer it does not have: %#v", merged[0]["source_machine"])
	}
}

// The machine of a note travels in the package under machine_id. A side
// that does not know the field drops the machine silently, and the note
// arrives with no computer, so the field name is pinned here.
func TestKnowledgePackageSourceCarriesTheMachineOnTheWire(t *testing.T) {
	data, err := json.Marshal(knowledgePackageSource{ID: "ksrc_1", Title: "note", MachineID: "m_desktop"})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !strings.Contains(string(data), "\"machine_id\":\"m_desktop\"") {
		t.Fatalf("package source json = %s, want machine_id", data)
	}

	var back knowledgePackageSource
	if err := json.Unmarshal([]byte(`{"id":"ksrc_1","machine_id":"m_other"}`), &back); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if back.MachineID != "m_other" {
		t.Fatalf("machine = %q, want m_other", back.MachineID)
	}
}

// A note that arrives through the package import keeps the computer it was
// written on. The import is the only way a note reaches the cloud library
// from one of the person's computers, and a note that loses its computer
// there cannot be told apart from the cloud's own note.
func TestKnowledgePackageImportKeepsTheComputerOfTheNote(t *testing.T) {
	pkg := knowledgePackage{
		Manifest: knowledgePackageManifest{Format: "maclaw.knowledge.package", Version: 1, PackageID: "kxp_machine", Title: "machine"},
		Sources: []knowledgePackageSource{{
			ID:        "ksrc_machine",
			Kind:      "text",
			Title:     "note from the other computer",
			Content:   "the intranet box lives at 192.168.1.155",
			MachineID: "m_other",
		}},
	}
	sources := knowledgePackageSources(pkg)
	if len(sources) != 1 {
		t.Fatalf("converted %d sources, want 1", len(sources))
	}
	if sources[0].MachineID != "m_other" {
		t.Fatalf("converted source machine = %q, want m_other", sources[0].MachineID)
	}
}
