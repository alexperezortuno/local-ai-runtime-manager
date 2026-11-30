package runtime

import (
	"bytes"
	"context"
	"os"
	"testing"

	"local-ai-runtime/internal/config"
	"local-ai-runtime/internal/corecontract"
	"local-ai-runtime/internal/inference"
)

// TestOptInRealManagerCapturedOutput is deliberately inert unless the operator
// supplies an isolated config. It starts no GGUF backend during ordinary tests.
func TestOptInRealManagerCapturedOutput(t *testing.T) {
	if os.Getenv("LARM_REAL_VALIDATION") != "1" {
		t.Skip("set LARM_REAL_VALIDATION=1 to run the opt-in backend validation")
	}
	configPath := os.Getenv("LARM_REAL_VALIDATION_CONFIG")
	if configPath == "" {
		t.Fatal("LARM_REAL_VALIDATION_CONFIG is required")
	}
	modelID := os.Getenv("LARM_REAL_VALIDATION_MODEL")
	if modelID == "" {
		modelID = "qwen3.8-27B"
	}
	if expected := os.Getenv("LARM_REAL_VALIDATION_EXPECT"); expected != "" && expected != "failure" {
		t.Fatalf("LARM_REAL_VALIDATION_EXPECT=%q: this opt-in test only validates failure", expected)
	}

	cfg, err := config.Load(configPath)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := inference.OpenJournal(inference.JournalOptions{
		Path:       cfg.Recovery.JournalPath,
		Durability: cfg.Recovery.Durability,
		MaxRecords: cfg.Recovery.MaxRecords,
	})
	if err != nil {
		t.Fatal(err)
	}
	manager := NewManager(cfg, journal)
	defer func() {
		_ = manager.Shutdown(context.Background())
	}()

	startErr := manager.Start(context.Background(), modelID)
	if startErr == nil {
		t.Fatal("expected the isolated backend start to fail")
	}

	instances := manager.ProcessInstances()
	if len(instances) != 1 {
		t.Fatalf("process instances = %d, want one", len(instances))
	}
	instance := instances[0]
	if instance.ProcessInstanceID == "" || instance.ModelID != modelID ||
		instance.PID <= 0 || instance.PGID <= 0 ||
		instance.ProcessIdentityStatus != "VERIFIED" ||
		instance.StartIdentity == "" {
		t.Fatalf("process identity metadata = %+v", instance)
	}
	instance = waitForStartupOutputDiagnostic(t, manager, instance.ProcessInstanceID)
	if diagnostic := instance.StartupOutputDiagnostic; diagnostic == nil ||
		diagnostic.ProcessInstanceID != instance.ProcessInstanceID ||
		diagnostic.Source != corecontract.StartupOutputStderr ||
		diagnostic.CaptureState != corecontract.StartupOutputComplete ||
		!bytes.Contains([]byte(diagnostic.Message), []byte("Unknown reasoning format: on")) ||
		!diagnostic.Definitive {
		t.Fatalf("structured startup diagnostic = %+v", diagnostic)
	}
	output, ok := manager.CapturedOutput(instance.ProcessInstanceID)
	if !ok || len(output) != 2 {
		t.Fatalf("captured output available=%t streams=%d", ok, len(output))
	}
	var stderr CapturedProcessOutput
	for _, stream := range output {
		if stream.ProcessInstanceID != instance.ProcessInstanceID ||
			stream.ModelID != modelID || stream.PID != instance.PID {
			t.Fatalf("capture identity = %+v", stream)
		}
		if stream.Stream == OutputStderr {
			stderr = stream
		}
	}
	if stderr.Stream != OutputStderr {
		t.Fatalf("stderr capture missing = %+v", output)
	}
	for _, stream := range output {
		t.Logf("capture process_instance_id=%s model=%s pid=%d stream=%s bytes=%d truncated=%t", stream.ProcessInstanceID, stream.ModelID, stream.PID, stream.Stream, len(stream.Data), stream.Truncated)
	}

	if instance.ExitCode == nil || *instance.ExitCode != 1 || instance.WaitError != "nonzero_exit" {
		t.Fatalf("failure wait evidence = %+v", instance)
	}
	if !bytes.Contains(stderr.Data, []byte("Unknown reasoning format: on")) {
		t.Fatal("expected diagnostic was not present in captured stderr")
	}
	if instance.State != corecontract.ProcessFailed {
		t.Fatalf("failure state = %s", instance.State)
	}
	if live, err := processIdentity(instance.PID); err == nil && sameProcessIdentity(
		osProcessIdentity{PID: instance.PID, Start: instance.StartIdentity},
		live,
	) {
		t.Fatalf("backend process still matches ProcessInstanceID=%s: pid=%d", instance.ProcessInstanceID, instance.PID)
	}
}
