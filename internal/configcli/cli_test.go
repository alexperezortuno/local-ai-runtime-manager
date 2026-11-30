package configcli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"local-ai-runtime/internal/backend"
	"local-ai-runtime/internal/config"
)

func TestCommandsAreReadOnlyAndDoNotProbeBackend(t *testing.T) {
	dir := t.TempDir()
	modelPath := filepath.Join(dir, "model with spaces.gguf")
	marker := filepath.Join(dir, "backend-invoked")
	binary := filepath.Join(dir, "llama-server")
	if err := os.WriteFile(modelPath, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nprintf invoked > " + shellQuote(marker) + "\n"
	if err := os.WriteFile(binary, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MODEL_FIXTURE", modelPath)
	path := writeConfig(t, dir, binary, `${MODEL_FIXTURE}`, "")

	var output, stderr strings.Builder
	if code := Run([]string{"validate", "--config", path, "--format", "json"}, &output, &stderr); code != 0 {
		t.Fatalf("validate code=%d stdout=%q stderr=%q", code, output.String(), stderr.String())
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("backend probe marker exists: %v", err)
	}
	var document map[string]any
	if err := json.Unmarshal([]byte(output.String()), &document); err != nil {
		t.Fatal(err)
	}
	if document["valid"] != true || stderr.Len() != 0 {
		t.Fatalf("validation document=%v stderr=%q", document, stderr.String())
	}
}

func TestInspectReportsEffectiveValuesProvenanceAndRedactsExtraArgs(t *testing.T) {
	dir := t.TempDir()
	modelPath := filepath.Join(dir, "model with spaces.gguf")
	binary := filepath.Join(dir, "llama server")
	if err := os.WriteFile(modelPath, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binary, []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MODEL_FIXTURE", modelPath)
	path := writeConfig(t, dir, binary, `${MODEL_FIXTURE}`, `    extra_args:
      - "--jinja"
      - "--api-key"
      - "do-not-print"
`)

	var output, stderr strings.Builder
	if code := Run([]string{"inspect", "--config", path, "--model", "qwen3.8-27B", "--format", "json"}, &output, &stderr); code != 0 {
		t.Fatalf("inspect code=%d stdout=%q stderr=%q", code, output.String(), stderr.String())
	}
	if stderr.Len() != 0 || strings.Contains(output.String(), "do-not-print") {
		t.Fatalf("inspect leaked output=%q stderr=%q", output.String(), stderr.String())
	}
	var document map[string]any
	if err := json.Unmarshal([]byte(output.String()), &document); err != nil {
		t.Fatal(err)
	}
	model, ok := document["model"].(map[string]any)
	if !ok {
		t.Fatalf("model document=%v", document["model"])
	}
	if model["path"] != modelPath || model["reasoning"] != "on" {
		t.Fatalf("effective model=%v", model)
	}
	provenance, _ := document["provenance"].(map[string]any)
	resolved, _ := provenance["resolved_variables"].([]any)
	if !slices.Contains(resolved, any("models.qwen3.8-27B.path")) {
		t.Fatalf("resolved provenance=%v", provenance)
	}
	defaults, _ := provenance["defaults_applied"].([]any)
	if !slices.Contains(defaults, any("server.host")) {
		t.Fatalf("default provenance=%v", provenance)
	}
}

func TestArgsUsesRuntimeGeneratorAndPreservesReasoningAndSpecialCharacters(t *testing.T) {
	dir := t.TempDir()
	modelPath := filepath.Join(dir, `model "quoted".gguf`)
	binary := filepath.Join(dir, "llama server")
	if err := os.WriteFile(modelPath, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binary, []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	path := writeConfig(t, dir, binary, modelPath, `    extra_args:
      - "--jinja"
      - "value with spaces"
`)
	cfg, err := config.LoadReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	expected := backend.Args(cfg.Models["qwen3.8-27B"])

	var output, stderr strings.Builder
	if code := Run([]string{"args", "--config", path, "--model", "qwen3.8-27B", "--format", "json"}, &output, &stderr); code != 0 {
		t.Fatalf("args code=%d stdout=%q stderr=%q", code, output.String(), stderr.String())
	}
	var document struct {
		Args        []string `json:"args"`
		DynamicArgs []string `json:"dynamic_args"`
		Redacted    bool     `json:"redacted"`
	}
	if err := json.Unmarshal([]byte(output.String()), &document); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(document.Args, expected) || len(document.DynamicArgs) != 0 || document.Redacted {
		t.Fatalf("args=%v expected=%v dynamic=%v redacted=%v", document.Args, expected, document.DynamicArgs, document.Redacted)
	}
	if !slices.Contains(document.Args, "--reasoning") || !slices.Contains(document.Args, "on") || !slices.Contains(document.Args, "value with spaces") {
		t.Fatalf("reasoning or special argument missing: %v", document.Args)
	}
}

func TestInspectorShowsReasoningWarningsAndTextJSONContracts(t *testing.T) {
	dir := t.TempDir()
	modelPath := filepath.Join(dir, "model.gguf")
	binary := filepath.Join(dir, "llama-server")
	_ = os.WriteFile(modelPath, []byte("fixture"), 0600)
	_ = os.WriteFile(binary, []byte("#!/bin/sh\n"), 0755)
	path := writeConfig(t, dir, binary, modelPath, "")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(data), `reasoning: "on"`, `reasoning: "off"`, 1)), 0600); err != nil {
		t.Fatal(err)
	}

	var validationOutput, validationStderr strings.Builder
	if code := Run([]string{"validate", "--config", path, "--format", "json"}, &validationOutput, &validationStderr); code != 0 {
		t.Fatalf("warning-only validation code=%d stdout=%q stderr=%q", code, validationOutput.String(), validationStderr.String())
	}
	var validationDocument struct {
		Validation config.ValidationReport `json:"validation"`
	}
	if err := json.Unmarshal([]byte(validationOutput.String()), &validationDocument); err != nil {
		t.Fatal(err)
	}
	if len(validationDocument.Validation.Errors) != 0 || len(validationDocument.Validation.Warnings) != 1 {
		t.Fatalf("warning-only validation=%+v", validationDocument.Validation)
	}

	var text, stderr strings.Builder
	if code := Run([]string{"inspect", "--config", path, "--model", "qwen3.8-27B"}, &text, &stderr); code != 0 {
		t.Fatalf("text inspect code=%d stderr=%q", code, stderr.String())
	}
	if !strings.Contains(text.String(), "warnings") || stderr.Len() != 0 {
		t.Fatalf("text warning=%q stderr=%q", text.String(), stderr.String())
	}

	var output strings.Builder
	if code := Run([]string{"args", "--config", path, "--model", "qwen3.8-27B", "--format", "json"}, &output, &stderr); code != 0 {
		t.Fatalf("JSON args code=%d stderr=%q", code, stderr.String())
	}
	var document struct {
		Args     []string `json:"args"`
		Warnings []string `json:"warnings"`
	}
	if err := json.Unmarshal([]byte(output.String()), &document); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(document.Args, "--reasoning") || !slices.Contains(document.Warnings, `models.qwen3.8-27B: reasoning: "off" now emits --reasoning off; previous versions emitted --reasoning-format none. Use reasoning_format: "none" to preserve the previous format contract.`) {
		t.Fatalf("JSON reasoning representation=%+v", document)
	}
}

func TestArgsMissingModelHasStructuredError(t *testing.T) {
	dir := t.TempDir()
	modelPath := filepath.Join(dir, "model.gguf")
	binary := filepath.Join(dir, "llama-server")
	_ = os.WriteFile(modelPath, []byte("fixture"), 0600)
	_ = os.WriteFile(binary, []byte("#!/bin/sh\n"), 0755)
	path := writeConfig(t, dir, binary, modelPath, "")

	var output, stderr strings.Builder
	if code := Run([]string{"args", "--config", path, "--model", "missing", "--format", "json"}, &output, &stderr); code == 0 {
		t.Fatal("missing model unexpectedly succeeded")
	}
	var document map[string]any
	if err := json.Unmarshal([]byte(output.String()), &document); err != nil {
		t.Fatalf("stdout=%q stderr=%q: %v", output.String(), stderr.String(), err)
	}
	errorDocument, _ := document["error"].(map[string]any)
	if errorDocument["code"] != "model_not_found" || stderr.Len() != 0 {
		t.Fatalf("error document=%v stderr=%q", document, stderr.String())
	}
}

func TestConfigurationErrorsRedactExpandedEnvironmentValues(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "invalid.yaml")
	if err := os.WriteFile(path, []byte("server:\n  port: \"${LARM_FIXTURE_SECRET}\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LARM_FIXTURE_SECRET", "super-secret-token")

	var output, stderr strings.Builder
	if code := Run([]string{"validate", "--config", path, "--format", "json"}, &output, &stderr); code == 0 {
		t.Fatal("invalid configuration unexpectedly succeeded")
	}
	if strings.Contains(output.String(), "super-secret-token") || stderr.Len() != 0 {
		t.Fatalf("secret leaked: stdout=%q stderr=%q", output.String(), stderr.String())
	}
	var document map[string]any
	if err := json.Unmarshal([]byte(output.String()), &document); err != nil {
		t.Fatal(err)
	}
}

func TestValidateReportsAllIndependentErrorsAndWarnings(t *testing.T) {
	dir := t.TempDir()
	modelPath := filepath.Join(dir, "model.gguf")
	binary := filepath.Join(dir, "llama-server")
	if err := os.WriteFile(modelPath, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nprintf invoked > "+shellQuote(filepath.Join(dir, "invoked"))+"\n"), 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "invalid.yaml")
	content := `server:
  port: 0
runtime:
  binary: ` + yamlQuote(binary) + `
models:
  qwen3.8-27B:
    path: ` + yamlQuote(modelPath) + `
    port: 18069
    context: 0
    batch: 512
    ubatch: 128
    gpu_layers: "0"
    parallel: 1
    reasoning: off
    top_p: 2
  second:
    path: ` + yamlQuote(modelPath) + `
    port: 18069
    context: 4096
    batch: 512
    ubatch: 128
    gpu_layers: "0"
    parallel: 1
    reasoning: maybe
`
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}

	var output, stderr strings.Builder
	if code := Run([]string{"validate", "--config", path, "--format", "json"}, &output, &stderr); code == 0 {
		t.Fatal("invalid configuration unexpectedly succeeded")
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr=%q", stderr.String())
	}
	var document struct {
		Valid      bool                     `json:"valid"`
		Errors     []config.ValidationIssue `json:"errors"`
		Warnings   []config.ValidationIssue `json:"-"`
		Summary    map[string]any           `json:"summary"`
		Validation config.ValidationReport  `json:"validation"`
	}
	if err := json.Unmarshal([]byte(output.String()), &document); err != nil {
		t.Fatalf("stdout=%q: %v", output.String(), err)
	}
	if document.Valid || len(document.Errors) < 4 || len(document.Validation.Warnings) != 1 {
		t.Fatalf("validation document=%+v", document)
	}
	if document.Summary["errors"] == nil || len(document.Errors) == 0 || document.Errors[0].Path != `models["qwen3.8-27B"].context` {
		t.Fatalf("missing structured summary/path: %s", output.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "invoked")); !os.IsNotExist(err) {
		t.Fatalf("backend was invoked: %v", err)
	}
	if _, err := os.Stat(path + ".idempotency.json"); !os.IsNotExist(err) {
		t.Fatalf("validation created idempotency store: %v", err)
	}
}

func TestInvalidYAMLStopsBeforeSemanticValidation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "broken.yaml")
	if err := os.WriteFile(path, []byte("server:\n  host: [\nmodels:\n  broken:\n    context: 0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var output, stderr strings.Builder
	if code := Run([]string{"validate", "--config", path, "--format", "json"}, &output, &stderr); code == 0 {
		t.Fatal("invalid YAML unexpectedly succeeded")
	}
	var document struct {
		Validation config.ValidationReport `json:"validation"`
	}
	if err := json.Unmarshal([]byte(output.String()), &document); err != nil {
		t.Fatalf("stdout=%q: %v", output.String(), err)
	}
	if len(document.Validation.Errors) != 1 || document.Validation.Errors[0].Code != "yaml_decode" || len(document.Validation.Warnings) != 0 {
		t.Fatalf("invalid YAML report=%+v", document.Validation)
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr=%q", stderr.String())
	}
}

func writeConfig(t *testing.T, dir, binary, modelPath, extra string) string {
	t.Helper()
	path := filepath.Join(dir, "models.yaml")
	content := "runtime:\n  binary: " + yamlQuote(binary) + "\nmodels:\n  qwen3.8-27B:\n    path: " + yamlQuote(modelPath) + "\n    port: 18069\n    context: 4096\n    batch: 512\n    ubatch: 128\n    gpu_layers: \"0\"\n    parallel: 1\n    reasoning: \"on\"\n" + extra
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func yamlQuote(value string) string {
	return `"` + strings.ReplaceAll(strings.ReplaceAll(value, `\`, `\\`), `"`, `\"`) + `"`
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}
