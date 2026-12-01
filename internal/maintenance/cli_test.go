package maintenance

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeCLIConfig(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	binary := filepath.Join(dir, "llama-server")
	model := filepath.Join(dir, "model.gguf")
	state := filepath.Join(dir, "state")
	if err := os.Mkdir(state, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(model, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(dir, "models.yaml")
	config := strings.ReplaceAll(`
server:
  host: "127.0.0.1"
  port: 8090
runtime:
  backend: "llamacpp"
  binary: "BINARY"
models:
  fixture:
    path: "MODEL"
    port: 18069
    context: 1
    batch: 1
    ubatch: 1
    parallel: 1
    gpu_layers: "all"
recovery:
  journal_path: "JOURNAL"
scheduler:
  idempotency_store: "IDEMPOTENCY"
`, "BINARY", binary)
	config = strings.ReplaceAll(config, "MODEL", model)
	config = strings.ReplaceAll(config, "JOURNAL", filepath.Join(state, "recovery.json"))
	config = strings.ReplaceAll(config, "IDEMPOTENCY", filepath.Join(state, "leases.json"))
	if err := os.WriteFile(configPath, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	return configPath
}

func TestRunInspectJSONKeepsStdoutMachineReadable(t *testing.T) {
	configPath := writeCLIConfig(t)
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"inspect", "--config", configPath, "--format", "json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("inspect failed: code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	var value map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &value); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout.String())
	}
	if value["command"] != "maintenance inspect" {
		t.Fatalf("unexpected command: %v", value["command"])
	}
	files, ok := value["files"].([]any)
	if !ok {
		t.Fatalf("files is not an array: %#v", value["files"])
	}
	foundConfig := false
	for _, item := range files {
		file, ok := item.(map[string]any)
		if ok && file["path"] == configPath && file["classification"] == string(Protected) {
			foundConfig = true
		}
	}
	if !foundConfig {
		t.Fatalf("configuration was not protected: %#v", files)
	}
	if stderr.Len() != 0 {
		t.Fatalf("unexpected stderr: %s", stderr.String())
	}
}

func TestRunCleanupDryRunHasNoEffects(t *testing.T) {
	configPath := writeCLIConfig(t)
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"cleanup", "--config", configPath}, &stdout, &stderr); code != 0 {
		t.Fatalf("dry-run failed: code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "DRY_RUN\ttrue") {
		t.Fatalf("dry-run marker missing: %s", stdout.String())
	}
}

func TestRunCleanupApplyReturnsJSONRejection(t *testing.T) {
	configPath := writeCLIConfig(t)
	var stdout, stderr bytes.Buffer
	code := Run([]string{"cleanup", "--config", configPath, "--apply", "--format", "json"}, &stdout, &stderr)
	if code == 0 {
		t.Fatal("unsafe effective cleanup was accepted")
	}
	var value map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &value); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout.String())
	}
	if value["dry_run"] != false {
		t.Fatalf("apply was reported as dry-run: %v", value["dry_run"])
	}
	if stderr.Len() != 0 {
		t.Fatalf("unexpected stderr for JSON: %s", stderr.String())
	}
}

func TestRunRejectsApplyForInspect(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"inspect", "--apply", "--format", "json"}, &stdout, &stderr); code == 0 {
		t.Fatal("inspect accepted --apply")
	}
	var value map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &value); err != nil {
		t.Fatalf("usage output is not JSON: %v", err)
	}
}
