package llmservice

import (
	"encoding/json"
	"testing"
)

func cloneRegistryForReadyTest(t *testing.T, reg *Registry) *Registry {
	t.Helper()
	if reg == nil {
		return nil
	}
	data, err := json.Marshal(reg)
	if err != nil {
		t.Fatalf("marshal registry: %v", err)
	}
	var clone Registry
	if err := json.Unmarshal(data, &clone); err != nil {
		t.Fatalf("unmarshal registry: %v", err)
	}
	return &clone
}

func TestSystemFreeServiceGroupReadyMatchesEnsure(t *testing.T) {
	ensured := &Registry{}
	EnsureSystemFreeServiceGroup(ensured)
	emptyName := &Registry{
		SystemDefaultServiceGroupID: SystemFreeServiceGroupID,
		ModelServiceGroups: []ModelServiceGroup{{
			ID:           SystemFreeServiceGroupID,
			Name:         "",
			AccessPolicy: AccessPolicyFree,
			Models:       SystemFreeTemplate().Models,
		}},
	}
	wrongPolicy := &Registry{
		SystemDefaultServiceGroupID: SystemFreeServiceGroupID,
		ModelServiceGroups: []ModelServiceGroup{{
			ID:           SystemFreeServiceGroupID,
			Name:         "SF",
			AccessPolicy: AccessPolicyGrantRequired,
			Models:       SystemFreeTemplate().Models,
		}},
	}
	unusableModel := &Registry{
		SystemDefaultServiceGroupID: SystemFreeServiceGroupID,
		ModelServiceGroups: []ModelServiceGroup{{
			ID:           SystemFreeServiceGroupID,
			Name:         "SF",
			AccessPolicy: AccessPolicyFree,
			Models:       []ModelServiceModel{{Name: "auto"}},
		}},
	}
	wrongCaseID := &Registry{
		SystemDefaultServiceGroupID: SystemFreeServiceGroupID,
		ModelServiceGroups: []ModelServiceGroup{{
			ID:           "System-Free",
			Name:         "SF",
			AccessPolicy: AccessPolicyFree,
			Models:       SystemFreeTemplate().Models,
		}},
	}
	otherDefault := &Registry{
		SystemDefaultServiceGroupID: "paid",
		ModelServiceGroups: []ModelServiceGroup{{
			ID:           SystemFreeServiceGroupID,
			Name:         "SF",
			AccessPolicy: AccessPolicyFree,
			Models:       SystemFreeTemplate().Models,
		}},
	}
	cases := []struct {
		name string
		reg  *Registry
		want bool
	}{
		{name: "nil", reg: nil, want: true},
		{name: "missing", reg: &Registry{}, want: false},
		{name: "ensured", reg: ensured, want: true},
		{name: "empty name", reg: emptyName, want: false},
		{name: "wrong policy", reg: wrongPolicy, want: false},
		{name: "unusable model", reg: unusableModel, want: false},
		{name: "wrong case id", reg: wrongCaseID, want: false},
		{name: "other default", reg: otherDefault, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clone := cloneRegistryForReadyTest(t, tc.reg)
			if got := SystemFreeServiceGroupReady(tc.reg); got != tc.want {
				t.Fatalf("SystemFreeServiceGroupReady() = %v, want %v", got, tc.want)
			}
			changed := EnsureSystemFreeServiceGroup(clone)
			if changed == tc.want {
				t.Fatalf("Ensure changed = %v, Ready = %v; Ready must be !changed", changed, tc.want)
			}
			if tc.want {
				before, _ := json.Marshal(tc.reg)
				after, _ := json.Marshal(clone)
				if string(before) != string(after) {
					t.Fatalf("Ready registry was modified by Ensure\nbefore=%s\nafter=%s", before, after)
				}
			}
		})
	}
}
