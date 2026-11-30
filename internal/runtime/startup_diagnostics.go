package runtime

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"local-ai-runtime/internal/corecontract"
)

const startupDiagnosticMessageLimit = 4096

var (
	ansiEscapePattern  = regexp.MustCompile(`\x1b(?:\[[0-?]*[ -/]*[@-~]|\][^\x07]*(?:\x07|\x1b\\))`)
	secretValuePattern = regexp.MustCompile(`(?i)\b(?:authorization|proxy-authorization|bearer|token|password|passwd|secret|api[-_ ]?key|credential|prompt)\b\s*(?::|=|\s)\s*(?:bearer\s+)?[^\s,;]+`)
)

func startupOutputDiagnostic(instanceID string, p *process) *corecontract.StartupOutputDiagnostic {
	if p == nil || p.output == nil || instanceID == "" {
		return &corecontract.StartupOutputDiagnostic{
			ProcessInstanceID: instanceID,
			Source:            corecontract.StartupOutputNone,
			CaptureState:      corecontract.StartupOutputUnavailable,
			Definitive:        false,
		}
	}
	outputs := p.output.snapshots(p.instanceID, p.modelID, p.pid)
	status := startupCaptureState(p.output.drainStatus())
	var selected *CapturedProcessOutput
	for i := range outputs {
		if outputs[i].ProcessInstanceID != p.instanceID || outputs[i].ModelID != p.modelID || outputs[i].PID != p.pid {
			return &corecontract.StartupOutputDiagnostic{
				ProcessInstanceID: p.instanceID,
				Source:            corecontract.StartupOutputNone,
				CaptureState:      corecontract.StartupOutputUnavailable,
				Definitive:        false,
			}
		}
		if outputs[i].Stream == OutputStderr && len(outputs[i].Data) > 0 {
			selected = &outputs[i]
		}
	}
	if selected == nil {
		for i := range outputs {
			if outputs[i].Stream == OutputStdout && len(outputs[i].Data) > 0 {
				selected = &outputs[i]
				break
			}
		}
	}
	if selected == nil {
		if status == corecontract.StartupOutputComplete {
			status = corecontract.StartupOutputEmpty
		}
		return &corecontract.StartupOutputDiagnostic{
			ProcessInstanceID: p.instanceID,
			Source:            corecontract.StartupOutputNone,
			CaptureState:      status,
			Definitive:        false,
		}
	}
	message := sanitizeStartupOutput(selected.Data)
	definitive := status == corecontract.StartupOutputComplete && !selected.Truncated && message != ""
	return &corecontract.StartupOutputDiagnostic{
		ProcessInstanceID: p.instanceID,
		Source:            startupOutputSource(selected.Stream),
		CaptureState:      status,
		Message:           message,
		Truncated:         selected.Truncated,
		Definitive:        definitive,
	}
}

func startupCaptureState(status captureDrainStatus) corecontract.StartupOutputCaptureState {
	switch status {
	case captureDrainComplete:
		return corecontract.StartupOutputComplete
	case captureDrainExpired:
		return corecontract.StartupOutputExpired
	default:
		return corecontract.StartupOutputPartial
	}
}

func startupOutputSource(stream OutputStream) corecontract.StartupOutputSource {
	if stream == OutputStderr {
		return corecontract.StartupOutputStderr
	}
	return corecontract.StartupOutputStdout
}

func sanitizeStartupOutput(data []byte) string {
	value := ansiEscapePattern.ReplaceAllString(string(data), "")
	value = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return ' '
		}
		return r
	}, value)
	value = secretValuePattern.ReplaceAllString(value, "[REDACTED]")
	value = strings.Join(strings.Fields(value), " ")
	if !utf8.ValidString(value) {
		value = strings.ToValidUTF8(value, "�")
	}
	if len(value) > startupDiagnosticMessageLimit {
		value = value[:startupDiagnosticMessageLimit]
		for len(value) > 0 && !utf8.ValidString(value) {
			value = value[:len(value)-1]
		}
	}
	return value
}
