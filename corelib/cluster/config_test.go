package cluster

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"gopkg.in/yaml.v3"
)

// TestExampleClusterYAMLConfigs strictly validates both Hub and Hub Center
// example cluster YAML files with KnownFields(true) so drifted YAML keys or
// invalid roles can never sneak into operator documentation.
func TestExampleClusterYAMLConfigs(t *testing.T) {
	paths := []string{
		filepath.Join("..", "..", "hub", "configs", "config.cluster-example.yaml"),
		filepath.Join("..", "..", "hubcenter", "configs", "config.cluster-example.yaml"),
	}
	for _, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		var doc struct {
			Cluster yaml.Node `yaml:"cluster"`
		}
		if err := yaml.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("unmarshal root %s: %v", p, err)
		}
		if doc.Cluster.Kind == 0 {
			t.Fatalf("%s missing cluster section", p)
		}
		clusterBytes, err := yaml.Marshal(&doc.Cluster)
		if err != nil {
			t.Fatalf("marshal cluster node %s: %v", p, err)
		}
		dec := yaml.NewDecoder(bytes.NewReader(clusterBytes))
		dec.KnownFields(true)
		var cfg Config
		if err := dec.Decode(&cfg); err != nil {
			t.Fatalf("%s has unknown or invalid cluster YAML fields: %v", p, err)
		}
		if err := cfg.Normalize(); err != nil {
			t.Fatalf("%s Normalize() failed: %v", p, err)
		}
		if !cfg.Enabled || cfg.Role != "active" || cfg.NodeID == "" || len(cfg.Nodes) < 3 {
			t.Fatalf("%s unexpected normalized config: enabled=%v role=%q node_id=%q nodes=%d",
				p, cfg.Enabled, cfg.Role, cfg.NodeID, len(cfg.Nodes))
		}
	}
}

func TestConfigNormalizeValidation(t *testing.T) {
	badRole := Config{Enabled: true, ClusterID: "c1", NodeID: "n1", Role: "primary"}
	if err := badRole.Normalize(); err == nil {
		t.Fatalf("expected invalid role 'primary' to fail Normalize()")
	}

	badGuard := Config{Enabled: true, ClusterID: "c1", NodeID: "n1", Lease: LeaseConfig{TTLMs: 10000, GuardMs: 10000}}
	if err := badGuard.Normalize(); err == nil {
		t.Fatalf("expected guard_ms >= ttl_ms to fail Normalize()")
	}

	badRenew := Config{Enabled: true, ClusterID: "c1", NodeID: "n1", Lease: LeaseConfig{TTLMs: 10000, GuardMs: 2000, RenewIntervalMs: 8000}}
	if err := badRenew.Normalize(); err == nil {
		t.Fatalf("expected renew_interval_ms >= ttl_ms - guard_ms to fail Normalize()")
	}

	dupNodes := Config{
		Enabled: true, ClusterID: "c1", NodeID: "n1",
		Nodes: []NodeConfig{
			{NodeID: "n1", Enabled: true},
			{NodeID: "n1", Enabled: true},
		},
	}
	if err := dupNodes.Normalize(); err == nil {
		t.Fatalf("expected duplicate enabled node_id to fail Normalize()")
	}
}
