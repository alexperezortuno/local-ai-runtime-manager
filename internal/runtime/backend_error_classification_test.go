package runtime

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"syscall"
	"testing"

	"local-ai-runtime/internal/corecontract"
)

func TestClassifyBackendErrorRequiredCodes(t *testing.T) {
	tests := []struct {
		name       string
		message    string
		spawnError error
		startup    corecontract.StartupDiagnosticCategory
		reason     string
		code       string
		category   corecontract.BackendErrorCategory
	}{
		{"unsupported argument", "Unknown argument --bad", nil, "", "", corecontract.BackendErrorCodeUnsupportedArgument, corecontract.BackendErrorPermanent},
		{"invalid argument value", "Invalid argument value", nil, "", "", corecontract.BackendErrorCodeInvalidArgumentValue, corecontract.BackendErrorPermanent},
		{"unknown reasoning format", "Unknown reasoning format: on", nil, "", "", corecontract.BackendErrorCodeInvalidArgumentValue, corecontract.BackendErrorPermanent},
		{"model missing", "Failed to load model: no such file or directory", nil, "", "", corecontract.BackendErrorCodeModelFileNotFound, corecontract.BackendErrorPermanent},
		{"binary missing", "", os.ErrNotExist, corecontract.StartupDiagnosticSpawnError, "", corecontract.BackendErrorCodeBackendBinaryNotFound, corecontract.BackendErrorPermanent},
		{"unsupported architecture", "Unsupported model architecture", nil, "", "", corecontract.BackendErrorCodeUnsupportedModelArchitecture, corecontract.BackendErrorPermanent},
		{"invalid format", "Invalid model format", nil, "", "", corecontract.BackendErrorCodeInvalidModelFormat, corecontract.BackendErrorPermanent},
		{"permissions", "Permission denied", syscall.EACCES, corecontract.StartupDiagnosticSpawnError, "", corecontract.BackendErrorCodePermissionDenied, corecontract.BackendErrorPermanent},
		{"address in use", "Address already in use", nil, "", "", corecontract.BackendErrorCodeAddressInUse, corecontract.BackendErrorTransient},
		{"timeout", "", nil, corecontract.StartupDiagnosticReadinessTimeout, "startup_timeout", corecontract.BackendErrorCodeStartupTimeout, corecontract.BackendErrorTransient},
		{"ram exhausted", "Out of memory", nil, "", "", corecontract.BackendErrorCodeMemoryExhausted, corecontract.BackendErrorResource},
		{"gpu exhausted", "Failed to allocate GPU buffer: out of memory", nil, "", "", corecontract.BackendErrorCodeGPUMemoryExhausted, corecontract.BackendErrorResource},
		{"unknown", "", nil, corecontract.StartupDiagnosticBackendExited, "", corecontract.BackendErrorCodeUnknownBackendError, corecontract.BackendErrorUnknown},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			instanceID, err := corecontract.NewID()
			if err != nil {
				t.Fatal(err)
			}
			input := backendErrorClassificationInput{
				ProcessInstanceID:         instanceID,
				StartupDiagnostic:         test.startup,
				StartupCancellationReason: test.reason,
				SpawnError:                test.spawnError,
				OutputDiagnostic:          startupDiagnosticMessage(instanceID, test.message),
			}
			got := classifyBackendError(input)
			if got == nil || got.Code != test.code || got.Category != test.category {
				t.Fatalf("classification = %+v, want code=%q category=%q", got, test.code, test.category)
			}
			if err := corecontract.ValidateProcessInstance(classifiedProcess(*got)); err != nil {
				t.Fatalf("classification contract: %v", err)
			}
		})
	}
}

func TestClassifyBackendErrorCaptureQualityAndSources(t *testing.T) {
	base := backendErrorClassificationInput{
		ProcessInstanceID: "process-quality",
		OutputDiagnostic: &corecontract.StartupOutputDiagnostic{
			ProcessInstanceID: "process-quality",
			Source:            corecontract.StartupOutputStderr,
			CaptureState:      corecontract.StartupOutputPartial,
			Message:           "Unknown reasoning format: on",
		},
	}
	partial := classifyBackendError(base)
	if partial == nil || partial.Confidence != corecontract.BackendErrorConfidenceMedium || partial.Source != corecontract.BackendErrorSourceStartupOutputDiagnostic {
		t.Fatalf("partial classification = %+v", partial)
	}
	base.OutputDiagnostic.CaptureState = corecontract.StartupOutputExpired
	expired := classifyBackendError(base)
	if expired == nil || expired.Confidence != corecontract.BackendErrorConfidenceMedium {
		t.Fatalf("expired classification = %+v", expired)
	}
	base.OutputDiagnostic.CaptureState = corecontract.StartupOutputComplete
	base.OutputDiagnostic.Truncated = true
	truncated := classifyBackendError(base)
	if truncated == nil || truncated.Confidence != corecontract.BackendErrorConfidenceMedium {
		t.Fatalf("truncated classification = %+v", truncated)
	}
	base.OutputDiagnostic = &corecontract.StartupOutputDiagnostic{
		ProcessInstanceID: "process-quality",
		Source:            corecontract.StartupOutputNone,
		CaptureState:      corecontract.StartupOutputUnavailable,
	}
	base.StartupDiagnostic = corecontract.StartupDiagnosticBackendExited
	unknown := classifyBackendError(base)
	if unknown == nil || unknown.Code != corecontract.BackendErrorCodeUnknownBackendError || unknown.Confidence != corecontract.BackendErrorConfidenceLow {
		t.Fatalf("unavailable classification = %+v", unknown)
	}
}

func TestClassifyBackendErrorAmbiguityNegationWarningsAndDeterminism(t *testing.T) {
	ambiguous := backendErrorClassificationInput{
		ProcessInstanceID: "process-ambiguous",
		OutputDiagnostic:  startupDiagnosticMessage("process-ambiguous", "Unknown argument and invalid argument value"),
	}
	got := classifyBackendError(ambiguous)
	if got == nil || got.Code != corecontract.BackendErrorCodeUnknownBackendError {
		t.Fatalf("ambiguous classification = %+v", got)
	}
	for _, message := range []string{"Warning: unsupported argument is documented", "No out of memory condition was observed", "informational: address already in use is a sample"} {
		input := backendErrorClassificationInput{ProcessInstanceID: "process-negative", OutputDiagnostic: startupDiagnosticMessage("process-negative", message)}
		if result := classifyBackendError(input); result != nil {
			t.Fatalf("false positive for %q: %+v", message, result)
		}
	}
	first := classifyBackendError(ambiguous)
	second := classifyBackendError(ambiguous)
	firstJSON, _ := json.Marshal(first)
	secondJSON, _ := json.Marshal(second)
	if string(firstJSON) != string(secondJSON) {
		t.Fatalf("classification is not deterministic: %s != %s", firstJSON, secondJSON)
	}
}

func TestClassifyBackendErrorResourceRetryabilityAndSanitizedTemplates(t *testing.T) {
	for _, code := range []string{corecontract.BackendErrorCodeMemoryExhausted, corecontract.BackendErrorCodeGPUMemoryExhausted, corecontract.BackendErrorCodeUnknownBackendError} {
		result := newBackendErrorClassification("process-resource", code, corecontract.BackendErrorSourceStructured, corecontract.BackendErrorConfidenceLow)
		if result.Retryable != nil {
			t.Fatalf("%s retryable = %v, want null", code, *result.Retryable)
		}
		if strings.Contains(result.Message, "process-resource") || strings.Contains(result.Recommendation, "process-resource") {
			t.Fatalf("classification leaked identity: %+v", result)
		}
	}
}

func TestStartupOutputDiagnosticPreference(t *testing.T) {
	final := startupDiagnosticMessage("process-preference", "Unknown reasoning format: on")
	final.CaptureState = corecontract.StartupOutputComplete
	final.Definitive = true
	partial := startupDiagnosticMessage("process-preference", "Unknown argument --old")
	partial.CaptureState = corecontract.StartupOutputPartial
	if preferStartupOutputDiagnostic(partial, final) {
		t.Fatal("partial diagnostic replaced final diagnostic")
	}
	if !preferStartupOutputDiagnostic(final, partial) {
		t.Fatal("final diagnostic did not replace provisional diagnostic")
	}
}

func startupDiagnosticMessage(instanceID, message string) *corecontract.StartupOutputDiagnostic {
	return &corecontract.StartupOutputDiagnostic{
		ProcessInstanceID: instanceID,
		Source:            corecontract.StartupOutputStderr,
		CaptureState:      corecontract.StartupOutputComplete,
		Message:           message,
		Definitive:        message != "",
	}
}

func classifiedProcess(classification corecontract.BackendErrorClassification) corecontract.ProcessInstance {
	return corecontract.ProcessInstance{
		SchemaVersion:              corecontract.ContractVersion,
		ProcessInstanceID:          classification.ProcessInstanceID,
		OwnerInstanceID:            "00000000-0000-4000-8000-000000000001",
		ModelID:                    "model-classification",
		ConfigFingerprint:          "sha256:classification",
		State:                      corecontract.ProcessFailed,
		RecoveryState:              corecontract.RecoveryNormal,
		BackendErrorClassification: &classification,
	}
}

func TestClassifyBackendErrorDoesNotPanicOnWrappedSpawnError(t *testing.T) {
	result := classifyBackendError(backendErrorClassificationInput{
		ProcessInstanceID: "process-wrapped",
		SpawnError:        fmt.Errorf("wrapped: %w", syscall.EACCES),
		StartupDiagnostic: corecontract.StartupDiagnosticSpawnError,
	})
	if result == nil || result.Code != corecontract.BackendErrorCodePermissionDenied {
		t.Fatalf("wrapped permission classification = %+v", result)
	}
}
