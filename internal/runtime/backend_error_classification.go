package runtime

import (
	"errors"
	"os"
	"regexp"
	"strings"
	"syscall"

	"local-ai-runtime/internal/corecontract"
)

type backendErrorClassificationInput struct {
	ProcessInstanceID         string
	StartupDiagnostic         corecontract.StartupDiagnosticCategory
	StartupCancellationReason string
	StartupError              string
	SpawnError                error
	WaitError                 string
	ExitCode                  *int
	OutputDiagnostic          *corecontract.StartupOutputDiagnostic
}

type backendErrorPattern struct {
	code string
	re   *regexp.Regexp
}

var (
	backendErrorPatterns = []backendErrorPattern{
		{corecontract.BackendErrorCodeUnsupportedArgument, regexp.MustCompile(`\bunknown argument\b|\bunrecognized option\b`)},
		{corecontract.BackendErrorCodeInvalidArgumentValue, regexp.MustCompile(`\bunknown reasoning format\b|\binvalid argument value\b`)},
		{corecontract.BackendErrorCodeAddressInUse, regexp.MustCompile(`\baddress already in use\b`)},
		{corecontract.BackendErrorCodeGPUMemoryExhausted, regexp.MustCompile(`\bfailed to allocate gpu buffer\b`)},
		{corecontract.BackendErrorCodeMemoryExhausted, regexp.MustCompile(`\bout of memory\b|\bcannot allocate memory\b|\bmemory allocation failed\b`)},
		{corecontract.BackendErrorCodeUnsupportedModelArchitecture, regexp.MustCompile(`\bunsupported model architecture\b`)},
		{corecontract.BackendErrorCodeInvalidModelFormat, regexp.MustCompile(`\binvalid model format\b`)},
		{corecontract.BackendErrorCodePermissionDenied, regexp.MustCompile(`\bpermission denied\b`)},
		{corecontract.BackendErrorCodeModelFileNotFound, regexp.MustCompile(`\b(?:model file|model)\b.{0,80}\b(?:not found|does not exist|no such file|cannot open|failed to (?:open|load))\b|\b(?:cannot open|failed to (?:open|load))\b.{0,80}\b(?:model|\.gguf)\b`)},
	}
	backendErrorWarningPattern  = regexp.MustCompile(`\b(?:warning|warn|info|information|informational)\b`)
	backendErrorNegationPattern = regexp.MustCompile(`\b(?:no|not|without|never)\s*$`)
)

func classifyBackendError(input backendErrorClassificationInput) *corecontract.BackendErrorClassification {
	if input.ProcessInstanceID == "" {
		return nil
	}

	if code := structuredBackendErrorCode(input); code != "" {
		return newBackendErrorClassification(input.ProcessInstanceID, code, corecontract.BackendErrorSourceStructured, corecontract.BackendErrorConfidenceHigh)
	}

	textCode, textEvidence := textualBackendErrorCode(input.OutputDiagnostic)
	if textCode != "" {
		source := corecontract.BackendErrorSourceStartupOutputDiagnostic
		if input.StartupDiagnostic != "" || input.StartupError != "" || input.WaitError != "" {
			source = corecontract.BackendErrorSourceMixed
		}
		confidence := corecontract.BackendErrorConfidenceHigh
		if input.OutputDiagnostic.CaptureState != corecontract.StartupOutputComplete ||
			input.OutputDiagnostic.Truncated || !input.OutputDiagnostic.Definitive {
			confidence = corecontract.BackendErrorConfidenceMedium
		}
		if !textEvidence {
			return nil
		}
		return newBackendErrorClassification(input.ProcessInstanceID, textCode, source, confidence)
	}

	if hasStartupFailureEvidence(input) {
		source := corecontract.BackendErrorSourceStructured
		if input.OutputDiagnostic != nil {
			source = corecontract.BackendErrorSourceMixed
		} else if input.StartupDiagnostic != "" {
			source = corecontract.BackendErrorSourceStartupDiagnostic
		}
		return newBackendErrorClassification(input.ProcessInstanceID, corecontract.BackendErrorCodeUnknownBackendError, source, corecontract.BackendErrorConfidenceLow)
	}
	return nil
}

func structuredBackendErrorCode(input backendErrorClassificationInput) string {
	switch {
	case input.SpawnError != nil && errors.Is(input.SpawnError, os.ErrNotExist):
		return corecontract.BackendErrorCodeBackendBinaryNotFound
	case input.SpawnError != nil && errors.Is(input.SpawnError, syscall.EACCES):
		return corecontract.BackendErrorCodePermissionDenied
	case input.StartupError == "executable_not_found":
		return corecontract.BackendErrorCodeBackendBinaryNotFound
	case input.StartupError == "permission_denied":
		return corecontract.BackendErrorCodePermissionDenied
	case input.StartupDiagnostic == corecontract.StartupDiagnosticReadinessTimeout ||
		input.StartupCancellationReason == "startup_timeout":
		return corecontract.BackendErrorCodeStartupTimeout
	default:
		return ""
	}
}

func textualBackendErrorCode(diagnostic *corecontract.StartupOutputDiagnostic) (string, bool) {
	if diagnostic == nil || diagnostic.Message == "" || backendErrorWarningPattern.MatchString(strings.ToLower(diagnostic.Message)) {
		return "", false
	}
	message := strings.ToLower(diagnostic.Message)
	var matches []string
	for _, pattern := range backendErrorPatterns {
		match := pattern.re.FindStringIndex(message)
		if match == nil || negatedBackendError(message, match[0]) {
			continue
		}
		matches = append(matches, pattern.code)
	}
	if len(matches) == 0 {
		return "", false
	}
	unique := make(map[string]struct{}, len(matches))
	for _, code := range matches {
		unique[code] = struct{}{}
	}
	if _, gpu := unique[corecontract.BackendErrorCodeGPUMemoryExhausted]; gpu {
		delete(unique, corecontract.BackendErrorCodeMemoryExhausted)
	}
	if len(unique) != 1 {
		return corecontract.BackendErrorCodeUnknownBackendError, true
	}
	for code := range unique {
		return code, true
	}
	return "", false
}

func negatedBackendError(message string, matchStart int) bool {
	start := matchStart - 24
	if start < 0 {
		start = 0
	}
	return backendErrorNegationPattern.MatchString(message[start:matchStart])
}

func hasStartupFailureEvidence(input backendErrorClassificationInput) bool {
	return input.SpawnError != nil || input.StartupDiagnostic != "" || input.StartupError != "" ||
		input.WaitError != "" || input.ExitCode != nil
}

func preferStartupOutputDiagnostic(next, current *corecontract.StartupOutputDiagnostic) bool {
	if next == nil || current == nil {
		return next != nil
	}
	if current.Definitive && !next.Definitive {
		return false
	}
	return startupOutputDiagnosticQuality(next) >= startupOutputDiagnosticQuality(current)
}

func startupOutputDiagnosticQuality(diagnostic *corecontract.StartupOutputDiagnostic) int {
	switch diagnostic.CaptureState {
	case corecontract.StartupOutputComplete:
		if diagnostic.Truncated {
			return 2
		}
		return 3
	case corecontract.StartupOutputExpired, corecontract.StartupOutputEmpty:
		return 2
	case corecontract.StartupOutputPartial:
		return 1
	default:
		return 0
	}
}

func newBackendErrorClassification(instanceID, code string, source corecontract.BackendErrorSource, confidence corecontract.BackendErrorConfidence) *corecontract.BackendErrorClassification {
	category, retryable, message, recommendation := backendErrorDetails(code)
	return &corecontract.BackendErrorClassification{
		ProcessInstanceID: instanceID,
		Category:          category,
		Code:              code,
		Retryable:         retryable,
		Confidence:        confidence,
		Source:            source,
		Message:           message,
		Recommendation:    recommendation,
	}
}

func backendErrorDetails(code string) (corecontract.BackendErrorCategory, *bool, string, string) {
	no := false
	yes := true
	switch code {
	case corecontract.BackendErrorCodeUnsupportedArgument:
		return corecontract.BackendErrorPermanent, &no, "The backend rejected an unsupported argument.", "Review the configured backend arguments and remove unsupported options."
	case corecontract.BackendErrorCodeInvalidArgumentValue:
		return corecontract.BackendErrorPermanent, &no, "The backend rejected an argument value.", "Review the configured backend arguments and use a supported value."
	case corecontract.BackendErrorCodeModelFileNotFound:
		return corecontract.BackendErrorPermanent, &no, "The backend could not find the model file.", "Verify that the configured model file exists and is accessible."
	case corecontract.BackendErrorCodeBackendBinaryNotFound:
		return corecontract.BackendErrorPermanent, &no, "The backend executable could not be found.", "Verify the configured backend binary path."
	case corecontract.BackendErrorCodeUnsupportedModelArchitecture:
		return corecontract.BackendErrorPermanent, &no, "The backend does not support the model architecture.", "Use a backend build that supports the model architecture."
	case corecontract.BackendErrorCodeInvalidModelFormat:
		return corecontract.BackendErrorPermanent, &no, "The model file format was rejected by the backend.", "Verify the model file format and use a valid model file."
	case corecontract.BackendErrorCodePermissionDenied:
		return corecontract.BackendErrorPermanent, &no, "The backend or model could not be accessed due to permissions.", "Verify permissions for the backend executable and model file."
	case corecontract.BackendErrorCodeAddressInUse:
		return corecontract.BackendErrorTransient, &yes, "The backend could not bind its configured address.", "Check whether another process is using the configured address."
	case corecontract.BackendErrorCodeStartupTimeout:
		return corecontract.BackendErrorTransient, &yes, "The backend did not become ready before the startup deadline.", "Inspect backend startup conditions before attempting another start."
	case corecontract.BackendErrorCodeMemoryExhausted:
		return corecontract.BackendErrorResource, nil, "The backend exhausted available memory during startup.", "Free memory or reduce the model startup requirements before retrying."
	case corecontract.BackendErrorCodeGPUMemoryExhausted:
		return corecontract.BackendErrorResource, nil, "The backend exhausted available GPU memory during startup.", "Free GPU memory or reduce GPU startup requirements before retrying."
	default:
		return corecontract.BackendErrorUnknown, nil, "The backend startup failure could not be classified.", "Inspect the sanitized startup diagnostic and structured process evidence."
	}
}
