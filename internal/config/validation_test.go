package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateReportAggregatesDeterministicallyAcrossSectionsAndModels(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "llama-server")
	model := filepath.Join(dir, "model.gguf")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(model, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := Config{
		Server:    ServerConfig{Host: "0.0.0.0", Port: 8090},
		Runtime:   RuntimeConfig{Binary: binary},
		Scheduler: SchedulerConfig{LeaseTTL: "1s", Heartbeat: "1s", MaxLease: "500ms"},
		Models: map[string]ModelConfig{
			"z-model": {
				Path: model, Port: 8090, Context: 0, Batch: 0, UBatch: 2, Parallel: 0,
				GPULayers: "all", TopP: float64Ptr(2), Reasoning: "maybe",
			},
			"qwen3.8-27B": {
				Path: model, Port: 18069, Context: 4096, Batch: 512, UBatch: 128,
				GPULayers: "all", Parallel: 1, Reasoning: "off",
				PresencePenalty: float64Ptr(1), ExtraArgs: []string{"--presence-penalty", "0"},
			},
		},
	}

	first := cfg.ValidateReport()
	second := cfg.ValidateReport()
	if len(first.Errors) < 8 || len(first.Warnings) != 1 {
		t.Fatalf("report = %+v", first)
	}
	if first.Errors[0].Path != "scheduler.heartbeat_interval" {
		t.Fatalf("first error order = %+v", first.Errors[0])
	}
	joined := issuePaths(first.Errors)
	for _, want := range []string{
		`models["qwen3.8-27B"].extra_args[0]`,
		`models["z-model"].context`,
		`models["z-model"].reasoning`,
		"server.host",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in paths %s", want, joined)
		}
	}
	if !sameIssues(first.Errors, second.Errors) || !sameIssues(first.Warnings, second.Warnings) {
		t.Fatalf("validation order changed:\nfirst=%+v\nsecond=%+v", first, second)
	}
}

func TestValidateReportPreservesDefaults(t *testing.T) {
	cfg := Config{Models: map[string]ModelConfig{"model": {Path: "/missing", Port: 1, Context: 1, Batch: 1, UBatch: 1, GPULayers: "all", Parallel: 1}}}
	_ = cfg.ValidateReport()
	if cfg.Server.Host != "127.0.0.1" || cfg.Server.Port != 8090 ||
		cfg.Runtime.Backend != "llamacpp" || cfg.Runtime.StartupTimeout != "120s" ||
		cfg.Scheduler.LeaseTTL != "10m" || cfg.Models["model"].TimeAlive != "0s" {
		t.Fatalf("defaults not preserved: %+v", cfg)
	}
}

func TestSupervisorLifecycleRequiresPinnedIdentities(t *testing.T) {
	cfg := Config{
		Lifecycle: LifecycleConfig{Mode: "supervisor"},
		Runtime:   RuntimeConfig{Binary: "/missing"},
		Models:    map[string]ModelConfig{"model": {Path: "/missing", Port: 1, Context: 1, Batch: 1, UBatch: 1, GPULayers: "all", Parallel: 1}},
	}
	report := cfg.ValidateReport()
	for _, path := range []string{
		"lifecycle.supervisor.owner_instance_id",
		"lifecycle.supervisor.supervisor_id",
		"lifecycle.supervisor.store_id",
	} {
		if !strings.Contains(issuePaths(report.Errors), path) {
			t.Fatalf("missing supervisor identity validation for %s: %+v", path, report.Errors)
		}
	}
}

func issuePaths(issues []ValidationIssue) string {
	paths := make([]string, 0, len(issues))
	for _, issue := range issues {
		paths = append(paths, issue.Path)
	}
	return strings.Join(paths, "\n")
}

func sameIssues(left, right []ValidationIssue) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

func float64Ptr(value float64) *float64 { return &value }
