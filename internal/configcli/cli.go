// Package configcli implements the side-effect-free configuration commands.
package configcli

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"local-ai-runtime/internal/backend"
	"local-ai-runtime/internal/config"

	"gopkg.in/yaml.v3"
)

const (
	formatText = "text"
	formatJSON = "json"
)

// Run executes larm config commands and returns a process exit code.
// JSON errors are documents on stdout so stdout remains machine-readable.
func Run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		printUsage(stderr)
		if len(args) == 1 {
			return 0
		}
		return 2
	}

	command := args[0]
	if command != "validate" && command != "inspect" && command != "args" {
		return usageError(stdout, stderr, "", fmt.Sprintf("unknown config command %q", command))
	}

	flags := flag.NewFlagSet("larm config "+command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	configPath := flags.String("config", defaultConfigPath(), "path to LARM YAML config")
	outputFormat := flags.String("format", formatText, "output format: text or json")
	modelID := flags.String("model", "", "model ID (required by config args; optional by config inspect)")
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printCommandUsage(stderr, command)
			return 0
		}
		return usageError(stdout, stderr, *outputFormat, err.Error())
	}
	if *outputFormat != formatText && *outputFormat != formatJSON {
		return usageError(stdout, stderr, *outputFormat, "format must be text or json")
	}
	if command == "args" && strings.TrimSpace(*modelID) == "" {
		return usageError(stdout, stderr, *outputFormat, "config args requires --model")
	}
	if flags.NArg() != 0 {
		return usageError(stdout, stderr, *outputFormat, "unexpected argument "+strconv.Quote(flags.Arg(0)))
	}

	cfg, validation := config.LoadReadOnlyReport(*configPath)
	if validation.HasErrors() {
		return validationError(stdout, stderr, *outputFormat, *configPath, validation)
	}

	switch command {
	case "validate":
		return renderValidate(cfg, validation, stdout, stderr, *outputFormat, *configPath)
	case "inspect":
		return renderInspect(cfg, *configPath, *modelID, *outputFormat, stdout, stderr)
	case "args":
		return renderArgs(cfg, *configPath, *modelID, *outputFormat, stdout, stderr)
	default:
		return 2
	}
}

func defaultConfigPath() string {
	if value := os.Getenv("LARM_CONFIG"); value != "" {
		return value
	}
	return "configs/models.yaml"
}

func printUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "usage: larm config <validate|inspect|args> --config PATH [--format text|json] [--model MODEL]")
	_, _ = fmt.Fprintln(w, "  validate              validate configuration without starting services or probing the backend")
	_, _ = fmt.Fprintln(w, "  inspect               show effective configuration (optionally one model)")
	_, _ = fmt.Fprintln(w, "  args                  show backend executable and argument array for one model")
}

func printCommandUsage(w io.Writer, command string) {
	_, _ = fmt.Fprintf(w, "usage: larm config %s --config PATH [--format text|json]", command)
	if command == "inspect" || command == "args" {
		_, _ = fmt.Fprint(w, " [--model MODEL]")
	}
	_, _ = fmt.Fprintln(w)
}

func renderValidate(cfg config.Config, validation config.ValidationReport, stdout, stderr io.Writer, outputFormat, path string) int {
	warnings := validationWarningMessages(validation)
	if outputFormat == formatJSON {
		return writeJSON(stdout, map[string]any{
			"command":    "config validate",
			"valid":      true,
			"config":     path,
			"warnings":   warnings,
			"validation": validation,
			"summary":    validationSummary(validation),
			"notes": []string{
				"backend capability probing was not performed",
				"valid YAML does not establish compatibility with a particular llama-server version",
			},
		}, stderr)
	}
	_, _ = fmt.Fprintln(stdout, "VALID\tPASS")
	_, _ = fmt.Fprintf(stdout, "CONFIG\t%s\n", path)
	_, _ = fmt.Fprintln(stdout, "BACKEND_PROBE\tNOT_PERFORMED")
	_, _ = fmt.Fprintln(stdout, "NOTE\tYAML validity does not establish compatibility with a particular llama-server version")
	for _, warning := range warnings {
		_, _ = fmt.Fprintln(stdout, "WARNING\t"+warning)
	}
	_, _ = fmt.Fprintf(stdout, "SUMMARY\terrors=%d warnings=%d\n", len(validation.Errors), len(validation.Warnings))
	return 0
}

func validationWarningMessages(report config.ValidationReport) []string {
	messages := make([]string, 0, len(report.Warnings))
	for _, warning := range report.Warnings {
		messages = append(messages, warning.Message)
	}
	return messages
}

func validationSummary(report config.ValidationReport) map[string]int {
	return map[string]int{"errors": len(report.Errors), "warnings": len(report.Warnings)}
}

func validationError(stdout, stderr io.Writer, outputFormat, path string, report config.ValidationReport) int {
	report = redactValidationReport(report, path)
	if outputFormat == formatJSON {
		if code := writeJSON(stdout, map[string]any{
			"command": "configuration load",
			"config":  path,
			"valid":   false,
			"error": map[string]string{
				"code":    "configuration_invalid",
				"message": firstValidationMessage(report),
			},
			"errors":     report.Errors,
			"warnings":   validationWarningMessages(report),
			"validation": report,
			"summary":    validationSummary(report),
		}, stderr); code != 0 {
			return code
		}
		return 1
	}
	_, _ = fmt.Fprintln(stdout, "VALID\tFAIL")
	_, _ = fmt.Fprintf(stdout, "CONFIG\t%s\n", path)
	for _, issue := range report.Errors {
		_, _ = fmt.Fprintf(stdout, "ERROR\t%s\t%s\t%s\n", issue.Code, issue.Path, issue.Message)
	}
	for _, issue := range report.Warnings {
		_, _ = fmt.Fprintf(stdout, "WARNING\t%s\t%s\t%s\n", issue.Code, issue.Path, issue.Message)
	}
	_, _ = fmt.Fprintf(stdout, "SUMMARY\terrors=%d warnings=%d\n", len(report.Errors), len(report.Warnings))
	return 1
}

func firstValidationMessage(report config.ValidationReport) string {
	if len(report.Errors) == 0 {
		return "configuration invalid"
	}
	return report.Errors[0].Message
}

func redactValidationReport(report config.ValidationReport, path string) config.ValidationReport {
	for index := range report.Errors {
		report.Errors[index].Message = safeError(errors.New(report.Errors[index].Message), path)
	}
	for index := range report.Warnings {
		report.Warnings[index].Message = safeError(errors.New(report.Warnings[index].Message), path)
	}
	return report
}

func renderInspect(cfg config.Config, path, modelID, outputFormat string, stdout, stderr io.Writer) int {
	value, err := effectiveConfig(cfg, path, modelID)
	if err != nil {
		return commandError(stdout, stderr, outputFormat, "model_not_found", safeError(err, path))
	}
	if outputFormat == formatJSON {
		return writeJSON(stdout, value, stderr)
	}
	writeTextMap(stdout, value, "")
	return 0
}

func renderArgs(cfg config.Config, path, modelID, outputFormat string, stdout, stderr io.Writer) int {
	model, ok := cfg.Models[modelID]
	if !ok {
		return commandError(stdout, stderr, outputFormat, "model_not_found", fmt.Sprintf("model %q does not exist in the loaded configuration", modelID))
	}
	args, redactions := redactArgs(backend.Args(model))
	representation := "complete argument array; executable is not invoked"
	if len(redactions) > 0 {
		representation = "redacted argument array; not an executable representation"
	}
	value := map[string]any{
		"command":        "config args",
		"config":         path,
		"model_id":       modelID,
		"backend":        cfg.Runtime.Backend,
		"executable":     cfg.Runtime.Binary,
		"args":           args,
		"dynamic_args":   []string{},
		"redacted":       len(redactions) > 0,
		"redactions":     redactions,
		"representation": representation,
		"warnings":       reasoningWarnings(cfg, modelID),
	}
	if outputFormat == formatJSON {
		return writeJSON(stdout, value, stderr)
	}
	_, _ = fmt.Fprintf(stdout, "MODEL_ID\t%s\nBACKEND\t%s\nEXECUTABLE\t%s\n", modelID, cfg.Runtime.Backend, quote(cfg.Runtime.Binary))
	_, _ = fmt.Fprintln(stdout, "ARGS")
	for index, arg := range args {
		_, _ = fmt.Fprintf(stdout, "  [%02d]\t%s\n", index, quote(arg))
	}
	_, _ = fmt.Fprintln(stdout, "DYNAMIC_ARGS\tnone")
	if len(redactions) > 0 {
		_, _ = fmt.Fprintln(stdout, "WARNING\toutput contains redacted values and is not an executable representation")
	}
	for _, warning := range reasoningWarnings(cfg, modelID) {
		_, _ = fmt.Fprintln(stdout, "WARNING\t"+warning)
	}
	return 0
}

type redaction struct {
	Index  int    `json:"index"`
	Reason string `json:"reason"`
}

func effectiveConfig(cfg config.Config, path, modelID string) (map[string]any, error) {
	raw, err := yaml.Marshal(cfg)
	if err != nil {
		return nil, fmt.Errorf("marshal effective configuration: %w", err)
	}
	var document map[string]any
	if err := yaml.Unmarshal(raw, &document); err != nil {
		return nil, fmt.Errorf("normalize effective configuration: %w", err)
	}
	document, _ = redactConfig(document).(map[string]any)
	provenance := loadProvenance(path, cfg)
	if modelID != "" {
		model, ok := document["models"].(map[string]any)[modelID]
		if !ok {
			return nil, fmt.Errorf("model %q does not exist in the loaded configuration", modelID)
		}
		return map[string]any{
			"command":        "config inspect",
			"model_id":       modelID,
			"backend":        cfg.Runtime.Backend,
			"runtime":        document["runtime"],
			"lifecycle":      document["lifecycle"],
			"model":          model,
			"provenance":     provenance,
			"redacted":       containsRedaction(model) || containsRedaction(document["runtime"]) || containsRedaction(document["lifecycle"]),
			"warnings":       reasoningWarnings(cfg, modelID),
			"representation": "effective loader configuration; runtime-only decisions are not included",
		}, nil
	}
	return map[string]any{
		"command":        "config inspect",
		"config":         path,
		"effective":      document,
		"provenance":     provenance,
		"redacted":       containsRedaction(document),
		"warnings":       reasoningWarnings(cfg, ""),
		"representation": "effective loader configuration; runtime-only decisions are not included",
	}, nil
}

func reasoningWarnings(cfg config.Config, modelID string) []string {
	warnings := make([]string, 0)
	if modelID != "" {
		if model, ok := cfg.Models[modelID]; ok {
			for _, warning := range model.ReasoningWarnings() {
				warnings = append(warnings, "models."+modelID+": "+warning)
			}
		}
		return warnings
	}
	ids := make([]string, 0, len(cfg.Models))
	for id := range cfg.Models {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		for _, warning := range cfg.Models[id].ReasoningWarnings() {
			warnings = append(warnings, "models."+id+": "+warning)
		}
	}
	return warnings
}

type provenance struct {
	Explicit          []string `json:"explicit_fields"`
	ResolvedVariables []string `json:"resolved_variables"`
	Defaults          []string `json:"defaults_applied"`
}

func loadProvenance(path string, cfg config.Config) provenance {
	data, err := os.ReadFile(path)
	if err != nil {
		return provenance{}
	}
	var node yaml.Node
	if yaml.Unmarshal(data, &node) != nil {
		return provenance{}
	}
	explicit := make([]string, 0)
	resolved := make([]string, 0)
	if len(node.Content) > 0 {
		walkYAML(node.Content[0], "", &explicit, &resolved)
	}
	sort.Strings(explicit)
	sort.Strings(resolved)
	defaults := defaultFields(cfg, explicit)
	return provenance{Explicit: explicit, ResolvedVariables: resolved, Defaults: defaults}
}

func walkYAML(node *yaml.Node, prefix string, explicit, resolved *[]string) {
	switch node.Kind {
	case yaml.MappingNode:
		for index := 0; index+1 < len(node.Content); index += 2 {
			key, value := node.Content[index], node.Content[index+1]
			name := key.Value
			if prefix != "" {
				name = prefix + "." + name
			}
			walkYAML(value, name, explicit, resolved)
		}
	case yaml.SequenceNode:
		for index, value := range node.Content {
			walkYAML(value, prefix+"["+strconv.Itoa(index)+"]", explicit, resolved)
		}
	default:
		if prefix == "" {
			return
		}
		*explicit = append(*explicit, prefix)
		if strings.Contains(node.Value, "${") {
			*resolved = append(*resolved, prefix)
		}
	}
}

func defaultFields(cfg config.Config, explicit []string) []string {
	known := []string{
		"server.host", "server.port", "runtime.backend", "runtime.startup_timeout", "runtime.shutdown_timeout",
		"scheduler.max_active_models", "scheduler.max_queue_size", "scheduler.lease_ttl",
		"scheduler.heartbeat_interval", "scheduler.max_lease_duration", "scheduler.idempotency_store",
		"proxy.queue_wait_timeout", "proxy.inference_timeout", "proxy.backend_connect_timeout",
		"proxy.stream_idle_timeout", "proxy.inference_max_terminal_records", "recovery.journal_path",
		"recovery.durability", "recovery.max_records", "capacity.system_margin_percent",
		"capacity.gpu_margin_percent", "capacity.admission.on_insufficient", "capacity.admission.on_unknown",
		"capacity.admission.wait_timeout", "capacity.admission.reevaluation_interval",
		"capacity.admission.max_snapshot_age", "lifecycle.mode",
		"lifecycle.supervisor.connect_timeout", "lifecycle.supervisor.request_timeout",
		"lifecycle.supervisor.scope", "lifecycle.supervisor.policy_version",
	}
	for id := range cfg.Models {
		known = append(known, "models."+id+".time_alive")
	}
	explicitSet := make(map[string]bool, len(explicit))
	for _, field := range explicit {
		explicitSet[field] = true
	}
	result := make([]string, 0)
	for _, field := range known {
		if !explicitSet[field] {
			result = append(result, field)
		}
	}
	sort.Strings(result)
	return result
}

func redactConfig(value any) any {
	switch value := value.(type) {
	case map[string]any:
		result := make(map[string]any, len(value))
		for key, child := range value {
			if sensitiveKey(key) {
				result[key] = "<redacted>"
				continue
			}
			if key == "extra_args" {
				args, _ := child.([]any)
				redacted, _ := redactArgs(anyStrings(args))
				values := make([]any, len(redacted))
				for index := range redacted {
					values[index] = redacted[index]
				}
				result[key] = values
				continue
			}
			result[key] = redactConfig(child)
		}
		return result
	case []any:
		result := make([]any, len(value))
		for index, child := range value {
			result[index] = redactConfig(child)
		}
		return result
	default:
		return value
	}
}

func anyStrings(values []any) []string {
	result := make([]string, len(values))
	for index, value := range values {
		result[index], _ = value.(string)
	}
	return result
}

func containsRedaction(value any) bool {
	switch value := value.(type) {
	case string:
		return value == "<redacted>" || strings.Contains(value, "<redacted>")
	case map[string]any:
		for _, child := range value {
			if containsRedaction(child) {
				return true
			}
		}
	case []any:
		for _, child := range value {
			if containsRedaction(child) {
				return true
			}
		}
	}
	return false
}

func redactArgs(args []string) ([]string, []redaction) {
	result := append([]string(nil), args...)
	redactions := make([]redaction, 0)
	for index := 0; index < len(result); index++ {
		flagName, hasInlineValue := splitArg(result[index])
		if !sensitiveKey(flagName) {
			continue
		}
		if hasInlineValue {
			result[index] = flagName + "=<redacted>"
			redactions = append(redactions, redaction{Index: index, Reason: "sensitive argument value"})
			continue
		}
		if index+1 < len(result) {
			result[index+1] = "<redacted>"
			redactions = append(redactions, redaction{Index: index + 1, Reason: "value of " + flagName})
			index++
		}
	}
	return result, redactions
}

func splitArg(value string) (string, bool) {
	if index := strings.IndexByte(value, '='); index >= 0 {
		return value[:index], true
	}
	return value, false
}

func sensitiveKey(value string) bool {
	name := strings.ToLower(strings.TrimLeft(strings.TrimSpace(value), "-"))
	for _, part := range []string{"password", "passwd", "secret", "token", "credential", "authorization", "api_key", "apikey", "private_key", "private-key"} {
		if strings.Contains(name, part) {
			return true
		}
	}
	return name == "key" || strings.HasSuffix(name, "_key") || strings.HasSuffix(name, "-key")
}

var safeArgument = regexp.MustCompile(`^[A-Za-z0-9_./:@%+=,-]+$`)

func quote(value string) string {
	if safeArgument.MatchString(value) {
		return value
	}
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}

func writeTextMap(w io.Writer, value any, prefix string) {
	switch value := value.(type) {
	case map[string]any:
		keys := make([]string, 0, len(value))
		for key := range value {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			next := key
			if prefix != "" {
				next = prefix + "." + key
			}
			writeTextMap(w, value[key], next)
		}
	case []any:
		data, _ := json.Marshal(value)
		_, _ = fmt.Fprintf(w, "%s\t%s\n", prefix, string(data))
	default:
		data, _ := json.Marshal(value)
		_, _ = fmt.Fprintf(w, "%s\t%s\n", prefix, string(data))
	}
}

func writeJSON(stdout io.Writer, value any, stderr io.Writer) int {
	encoder := json.NewEncoder(stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(value); err != nil {
		_, _ = fmt.Fprintf(stderr, "larm config: write JSON: %v\n", err)
		return 1
	}
	return 0
}

func usageError(stdout, stderr io.Writer, outputFormat, message string) int {
	return commandError(stdout, stderr, outputFormat, "usage_error", message)
}

func commandError(stdout, stderr io.Writer, outputFormat, code, message string) int {
	if outputFormat == formatJSON {
		_ = json.NewEncoder(stdout).Encode(map[string]any{
			"error": map[string]string{"code": code, "message": message},
		})
		return 1
	}
	_, _ = fmt.Fprintf(stderr, "larm config: %s\n", message)
	return 2
}

func safeError(err error, path string) string {
	if err == nil {
		return ""
	}
	message := err.Error()
	secrets := sensitiveValues(path)
	sort.Slice(secrets, func(i, j int) bool { return len(secrets[i]) > len(secrets[j]) })
	for _, secret := range secrets {
		if secret != "" {
			message = strings.ReplaceAll(message, secret, "<redacted>")
		}
	}
	return message
}

func sensitiveValues(path string) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var node yaml.Node
	if yaml.Unmarshal(data, &node) != nil || len(node.Content) == 0 {
		return nil
	}
	values := make([]string, 0)
	collectSensitiveValues(node.Content[0], false, &values)
	return values
}

func collectSensitiveValues(node *yaml.Node, sensitive bool, values *[]string) {
	switch node.Kind {
	case yaml.MappingNode:
		for index := 0; index+1 < len(node.Content); index += 2 {
			key, value := node.Content[index], node.Content[index+1]
			childSensitive := sensitive || sensitiveKey(key.Value)
			if key.Value == "extra_args" && value.Kind == yaml.SequenceNode {
				collectSensitiveArgumentValues(value, values)
				continue
			}
			collectSensitiveValues(value, childSensitive, values)
		}
	case yaml.SequenceNode:
		for _, child := range node.Content {
			collectSensitiveValues(child, sensitive, values)
		}
	default:
		if sensitive {
			*values = append(*values, node.Value)
		}
		// Also redact values supplied through environment expansion even when
		// the surrounding field name is not conventionally sensitive.
		for _, match := range variablePattern.FindAllStringSubmatch(node.Value, -1) {
			if value := os.Getenv(match[1]); value != "" {
				*values = append(*values, value)
			}
		}
	}
}

func collectSensitiveArgumentValues(node *yaml.Node, values *[]string) {
	args := make([]string, 0, len(node.Content))
	for _, child := range node.Content {
		if child.Kind == yaml.ScalarNode {
			args = append(args, child.Value)
		}
	}
	for index := 0; index < len(args); index++ {
		flagName, inline := splitArg(args[index])
		if !sensitiveKey(flagName) {
			continue
		}
		if inline {
			_, value := splitArgValue(args[index])
			*values = append(*values, value)
			continue
		}
		if index+1 < len(args) {
			*values = append(*values, args[index+1])
			index++
		}
	}
}

func splitArgValue(value string) (string, string) {
	if index := strings.IndexByte(value, '='); index >= 0 {
		return value[:index], value[index+1:]
	}
	return value, ""
}

var variablePattern = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)
