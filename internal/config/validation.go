package config

import (
	"errors"
	"fmt"
	"math"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"local-ai-runtime/internal/supervisorcontract"
)

// ValidationIssue is one deterministic, machine-readable configuration
// diagnostic. Paths use dotted section names and quoted model keys, for
// example models["qwen3.8-27B"].context.
type ValidationIssue struct {
	Code    string `json:"code"`
	Path    string `json:"path"`
	Message string `json:"message"`
}

// ValidationReport separates errors from compatibility and migration warnings.
type ValidationReport struct {
	Errors   []ValidationIssue `json:"errors"`
	Warnings []ValidationIssue `json:"warnings"`
}

func (r ValidationReport) HasErrors() bool { return len(r.Errors) != 0 }

// ValidationError preserves the historical error-returning API while exposing
// the complete report to callers that need aggregation.
type ValidationError struct {
	Report ValidationReport
}

func (e *ValidationError) Error() string {
	if e == nil || len(e.Report.Errors) == 0 {
		return "configuration invalid"
	}
	messages := make([]string, 0, len(e.Report.Errors))
	for _, issue := range e.Report.Errors {
		messages = append(messages, issue.Message)
	}
	return strings.Join(messages, "; ")
}

func (e *ValidationError) Unwrap() error {
	if e == nil || len(e.Report.Errors) == 0 {
		return nil
	}
	return errors.New(e.Report.Errors[0].Message)
}

type reportBuilder struct {
	report ValidationReport
}

func (b *reportBuilder) error(code, path, message string) {
	b.report.Errors = append(b.report.Errors, ValidationIssue{Code: code, Path: path, Message: message})
}

func (b *reportBuilder) warning(code, path, message string) {
	b.report.Warnings = append(b.report.Warnings, ValidationIssue{Code: code, Path: path, Message: message})
}

func (c *Config) Validate() error {
	report := c.ValidateReport()
	if report.HasErrors() {
		return &ValidationError{Report: report}
	}
	return nil
}

// ValidateReport applies the existing defaults and evaluates every
// independent semantic rule that can be checked safely.
func (c *Config) ValidateReport() ValidationReport {
	b := reportBuilder{report: ValidationReport{
		Errors:   make([]ValidationIssue, 0),
		Warnings: make([]ValidationIssue, 0),
	}}
	applyDefaults(c)

	if c.Capacity.SystemMarginPercent < 0 || c.Capacity.SystemMarginPercent >= 100 {
		b.error("capacity_margin_invalid", "capacity.system_margin_percent", "capacity.system_margin_percent must be between 0 and 100")
	}
	if c.Capacity.GPUMarginPercent < 0 || c.Capacity.GPUMarginPercent >= 100 {
		b.error("capacity_margin_invalid", "capacity.gpu_margin_percent", "capacity.gpu_margin_percent must be between 0 and 100")
	}
	if !oneOf(c.Capacity.Admission.OnInsufficient, "wait", "reject") {
		b.error("capacity_admission_policy_invalid", "capacity.admission.on_insufficient", "capacity.admission.on_insufficient must be wait or reject")
	}
	if !oneOf(c.Capacity.Admission.OnUnknown, "allow", "wait", "reject") {
		b.error("capacity_admission_policy_invalid", "capacity.admission.on_unknown", "capacity.admission.on_unknown must be allow, wait or reject")
	}
	for _, item := range []struct {
		path, name, value string
	}{
		{"capacity.admission.wait_timeout", "wait_timeout", c.Capacity.Admission.WaitTimeout},
		{"capacity.admission.reevaluation_interval", "reevaluation_interval", c.Capacity.Admission.ReevaluationInterval},
		{"capacity.admission.max_snapshot_age", "max_snapshot_age", c.Capacity.Admission.MaxSnapshotAge},
	} {
		if d, err := time.ParseDuration(item.value); err != nil || d <= 0 {
			b.error("duration_invalid", item.path, fmt.Sprintf("capacity.admission.%s must be a positive duration", item.name))
		}
	}

	if c.Proxy.InferenceMaxTerminalRecords < 1 {
		b.error("proxy_limit_invalid", "proxy.inference_max_terminal_records", "proxy.inference_max_terminal_records must be positive")
	}
	for _, item := range []struct {
		path, name, value string
	}{
		{"proxy.queue_wait_timeout", "queue_wait_timeout", c.Proxy.QueueWaitTimeout},
		{"proxy.inference_timeout", "inference_timeout", c.Proxy.InferenceTimeout},
		{"proxy.backend_connect_timeout", "backend_connect_timeout", c.Proxy.ConnectTimeout},
		{"proxy.stream_idle_timeout", "stream_idle_timeout", c.Proxy.StreamIdleTimeout},
	} {
		if d, err := time.ParseDuration(item.value); err != nil || d <= 0 {
			b.error("duration_invalid", item.path, fmt.Sprintf("proxy.%s must be a positive duration", item.name))
		}
	}

	if c.Recovery.Durability != "sync" {
		b.error("recovery_durability_invalid", "recovery.durability", "recovery.durability must be sync")
	}
	if c.Recovery.MaxRecords < 1 {
		b.error("recovery_limit_invalid", "recovery.max_records", "recovery.max_records must be positive")
	}

	if c.Admin.Enabled {
		if c.Admin.SocketPath == "" {
			// applyDefaults normally supplies this; retain this guard for
			// callers constructing an incomplete Config directly.
			b.error("admin_socket_required", "admin.socket_path", "admin.socket_path is required when admin is enabled")
		} else if !filepath.IsAbs(c.Admin.SocketPath) {
			b.error("admin_socket_not_absolute", "admin.socket_path", "admin.socket_path must be absolute when admin is enabled")
		}
		if c.Admin.PublicKeyPath == "" {
			b.error("admin_public_key_required", "admin.public_key_path", "admin.public_key_path is required when admin is enabled")
		}
		if c.Admin.AllowedUID == nil || *c.Admin.AllowedUID < 0 {
			b.error("admin_uid_invalid", "admin.allowed_uid", "admin.allowed_uid is required and must be non-negative when admin is enabled")
		}
		if d, err := time.ParseDuration(c.Admin.CapabilityTTL); err != nil || d <= 0 || d > 15*time.Minute {
			b.error("admin_capability_ttl_invalid", "admin.capability_ttl", "admin.capability_ttl must be positive and at most 15m")
		}
	}

	if c.Scheduler.MaxActiveModels < 1 {
		b.error("scheduler_limit_invalid", "scheduler.max_active_models", "scheduler.max_active_models must be positive")
	}
	if c.Scheduler.MaxQueueSize < 1 {
		b.error("scheduler_limit_invalid", "scheduler.max_queue_size", "scheduler.max_queue_size must be positive")
	}
	for _, item := range []struct {
		path, name, value string
	}{
		{"scheduler.lease_ttl", "lease_ttl", c.Scheduler.LeaseTTL},
		{"scheduler.heartbeat_interval", "heartbeat_interval", c.Scheduler.Heartbeat},
		{"scheduler.max_lease_duration", "max_lease_duration", c.Scheduler.MaxLease},
	} {
		if d, err := time.ParseDuration(item.value); err != nil || d <= 0 {
			b.error("duration_invalid", item.path, fmt.Sprintf("scheduler.%s must be a positive duration", item.name))
		}
	}
	lease, leaseErr := time.ParseDuration(c.Scheduler.LeaseTTL)
	heartbeat, heartbeatErr := time.ParseDuration(c.Scheduler.Heartbeat)
	maxLease, maxLeaseErr := time.ParseDuration(c.Scheduler.MaxLease)
	if leaseErr == nil && heartbeatErr == nil && heartbeat >= lease {
		b.error("scheduler_dependency_invalid", "scheduler.heartbeat_interval", "scheduler.heartbeat_interval must be less than lease_ttl")
	}
	if leaseErr == nil && maxLeaseErr == nil && maxLease < lease {
		b.error("scheduler_dependency_invalid", "scheduler.max_lease_duration", "scheduler.max_lease_duration must be at least lease_ttl")
	}

	if ip := net.ParseIP(c.Server.Host); ip == nil || !ip.IsLoopback() {
		b.error("server_host_invalid", "server.host", "server.host must be a loopback IP address")
	}
	if c.Server.Port < 1 || c.Server.Port > 65535 {
		b.error("port_invalid", "server.port", "server.port must be between 1 and 65535")
	}
	validateLANReport(c, &b)

	if c.Runtime.Backend != "llamacpp" {
		b.error("runtime_backend_invalid", "runtime.backend", fmt.Sprintf("unsupported runtime backend %q", c.Runtime.Backend))
	}
	if c.Lifecycle.Mode == "" {
		c.Lifecycle.Mode = "legacy"
	}
	if c.Lifecycle.Mode != "legacy" && c.Lifecycle.Mode != "supervisor" {
		b.error("lifecycle_mode_invalid", "lifecycle.mode", "lifecycle.mode must be legacy or supervisor")
	}
	if c.Lifecycle.Mode == "supervisor" {
		s := &c.Lifecycle.Supervisor
		for field, value := range map[string]string{
			"owner_instance_id": s.OwnerInstanceID,
			"supervisor_id":     s.SupervisorID,
		} {
			if value == "" {
				b.error("lifecycle_identity_required", "lifecycle.supervisor."+field, "lifecycle.supervisor."+field+" is required in supervisor mode")
				continue
			}
			if err := supervisorcontract.ValidateIdentity(value, "lifecycle.supervisor", field); err != nil {
				b.error("lifecycle_identity_invalid", "lifecycle.supervisor."+field, err.Error())
			}
		}
		if s.StoreID == "" {
			b.error("lifecycle_store_required", "lifecycle.supervisor.store_id", "lifecycle.supervisor.store_id is required in supervisor mode")
		} else if err := supervisorcontract.ValidateIdentity(s.StoreID, "lifecycle.supervisor", "store_id"); err != nil {
			b.error("lifecycle_identity_invalid", "lifecycle.supervisor.store_id", err.Error())
		}
		if s.SocketPath == "" || !filepath.IsAbs(s.SocketPath) {
			b.error("lifecycle_socket_invalid", "lifecycle.supervisor.socket_path", "lifecycle.supervisor.socket_path must be an absolute path")
		}
		if s.TrustManifestPath == "" || !filepath.IsAbs(s.TrustManifestPath) {
			b.error("lifecycle_trust_manifest_invalid", "lifecycle.supervisor.trust_manifest_path", "lifecycle.supervisor.trust_manifest_path must be an absolute path")
		} else if info, err := os.Stat(s.TrustManifestPath); err != nil {
			b.error("lifecycle_trust_manifest_unavailable", "lifecycle.supervisor.trust_manifest_path", fmt.Sprintf("lifecycle supervisor trust manifest: %v", err))
		} else if !info.Mode().IsRegular() {
			b.error("lifecycle_trust_manifest_not_regular", "lifecycle.supervisor.trust_manifest_path", "lifecycle supervisor trust manifest must be a regular file")
		}
		if s.Scope == "" {
			s.Scope = "observed"
		}
		if s.Scope != "observed" && s.Scope != "leader_only" {
			b.error("lifecycle_scope_invalid", "lifecycle.supervisor.scope", "lifecycle.supervisor.scope must be observed or leader_only")
		}
		if s.ConnectTimeout == "" {
			s.ConnectTimeout = "5s"
		}
		if s.RequestTimeout == "" {
			s.RequestTimeout = "10s"
		}
		for path, value := range map[string]string{
			"lifecycle.supervisor.connect_timeout": s.ConnectTimeout,
			"lifecycle.supervisor.request_timeout": s.RequestTimeout,
		} {
			if d, err := time.ParseDuration(value); err != nil || d <= 0 {
				b.error("duration_invalid", path, "lifecycle supervisor timeout must be a positive duration")
			}
		}
		if s.ExecutableID == "" {
			s.ExecutableID = filepath.Base(c.Runtime.Binary)
		}
		if s.PolicyVersion == "" {
			s.PolicyVersion = "larm-runtime-v1"
		}
		if s.WorkingDirectory != "" && !filepath.IsAbs(s.WorkingDirectory) {
			b.error("lifecycle_working_directory_invalid", "lifecycle.supervisor.working_directory", "lifecycle.supervisor.working_directory must be absolute")
		}
	}
	for _, item := range []struct {
		path, name, value string
	}{
		{"runtime.startup_timeout", "startup_timeout", c.Runtime.StartupTimeout},
		{"runtime.shutdown_timeout", "shutdown_timeout", c.Runtime.ShutdownTimeout},
	} {
		if d, err := time.ParseDuration(item.value); err != nil || d <= 0 {
			b.error("duration_invalid", item.path, fmt.Sprintf("runtime.%s must be a positive duration", item.name))
		}
	}
	if c.Runtime.Binary == "" {
		b.error("runtime_binary_required", "runtime.binary", "runtime.binary is required")
	} else if info, err := os.Stat(c.Runtime.Binary); err != nil {
		b.error("runtime_binary_inaccessible", "runtime.binary", fmt.Sprintf("runtime.binary: %v", err))
	} else if !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		b.error("runtime_binary_not_executable", "runtime.binary", fmt.Sprintf("runtime.binary %q must be an executable file", c.Runtime.Binary))
	}

	if len(c.Models) == 0 {
		b.error("models_required", "models", "at least one model must be configured")
	}
	validateModels(c, &b)
	return b.report
}

func applyDefaults(c *Config) {
	if c.Capacity.SystemMarginPercent == 0 {
		c.Capacity.SystemMarginPercent = 10
	}
	if c.Capacity.GPUMarginPercent == 0 {
		c.Capacity.GPUMarginPercent = 10
	}
	if c.Capacity.Admission.OnInsufficient == "" {
		c.Capacity.Admission.OnInsufficient = "wait"
	}
	if c.Capacity.Admission.OnUnknown == "" {
		c.Capacity.Admission.OnUnknown = "allow"
	}
	if c.Capacity.Admission.WaitTimeout == "" {
		c.Capacity.Admission.WaitTimeout = "5m"
	}
	if c.Capacity.Admission.ReevaluationInterval == "" {
		c.Capacity.Admission.ReevaluationInterval = "2s"
	}
	if c.Capacity.Admission.MaxSnapshotAge == "" {
		c.Capacity.Admission.MaxSnapshotAge = "6s"
	}
	if c.Proxy.QueueWaitTimeout == "" {
		c.Proxy.QueueWaitTimeout = "5m"
	}
	if c.Proxy.InferenceTimeout == "" {
		c.Proxy.InferenceTimeout = "10m"
	}
	if c.Proxy.ConnectTimeout == "" {
		c.Proxy.ConnectTimeout = "5s"
	}
	if c.Proxy.StreamIdleTimeout == "" {
		c.Proxy.StreamIdleTimeout = "2m"
	}
	if c.Proxy.InferenceMaxTerminalRecords == 0 {
		c.Proxy.InferenceMaxTerminalRecords = 1000
	}
	if c.Recovery.JournalPath == "" {
		c.Recovery.JournalPath = "larm-recovery.json"
	}
	if c.Recovery.Durability == "" {
		c.Recovery.Durability = "sync"
	}
	if c.Recovery.MaxRecords == 0 {
		c.Recovery.MaxRecords = 10000
	}
	if c.Admin.Enabled {
		if c.Admin.SocketPath == "" {
			c.Admin.SocketPath = filepath.Join(filepath.Dir(c.Recovery.JournalPath), "admin.sock")
		}
		if c.Admin.Audience == "" {
			c.Admin.Audience = "larm-admin"
		}
		if c.Admin.CapabilityTTL == "" {
			c.Admin.CapabilityTTL = "5m"
		}
	}
	if c.Scheduler.MaxActiveModels == 0 {
		c.Scheduler.MaxActiveModels = 1
	}
	if c.Scheduler.MaxQueueSize == 0 {
		c.Scheduler.MaxQueueSize = 100
	}
	if c.Scheduler.LeaseTTL == "" {
		c.Scheduler.LeaseTTL = "10m"
	}
	if c.Scheduler.Heartbeat == "" {
		c.Scheduler.Heartbeat = "30s"
	}
	if c.Scheduler.MaxLease == "" {
		c.Scheduler.MaxLease = "2h"
	}
	if c.Server.Host == "" {
		c.Server.Host = "127.0.0.1"
	}
	if c.Server.Port == 0 {
		c.Server.Port = 8090
	}
	if c.Runtime.Backend == "" {
		c.Runtime.Backend = "llamacpp"
	}
	if c.Runtime.StartupTimeout == "" {
		c.Runtime.StartupTimeout = "120s"
	}
	if c.Runtime.ShutdownTimeout == "" {
		c.Runtime.ShutdownTimeout = "15s"
	}
	for id, model := range c.Models {
		if model.TimeAlive == "" {
			model.TimeAlive = "0s"
			c.Models[id] = model
		}
	}
}

func modelFieldPath(id, field string) string {
	return `models["` + strings.ReplaceAll(id, `"`, `\"`) + `"].` + field
}

func validateModels(c *Config, b *reportBuilder) {
	ids := make([]string, 0, len(c.Models))
	for id := range c.Models {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	ports := make(map[int]string)
	for _, id := range ids {
		model := c.Models[id]
		base := func(field string) string { return modelFieldPath(id, field) }
		if !modelIDPattern.MatchString(id) {
			b.error("model_id_invalid", modelFieldPath(id, "$key"), fmt.Sprintf("invalid model ID %q", id))
		}
		if model.Path == "" {
			b.error("model_path_required", base("path"), fmt.Sprintf("models.%s.path is required", id))
		} else if file, err := os.Stat(model.Path); err != nil {
			b.error("model_path_inaccessible", base("path"), fmt.Sprintf("models.%s.path: %v", id, err))
		} else if !file.Mode().IsRegular() {
			b.error("model_path_not_regular", base("path"), fmt.Sprintf("models.%s.path must be a regular file", id))
		}
		portValid := model.Port >= 1 && model.Port <= 65535
		if !portValid {
			b.error("model_port_invalid", base("port"), fmt.Sprintf("models.%s.port must be between 1 and 65535", id))
		} else {
			if previous, ok := ports[model.Port]; ok {
				b.error("model_port_duplicate", base("port"), fmt.Sprintf("models %q and %q use duplicate port %d", previous, id, model.Port))
			} else {
				ports[model.Port] = id
			}
			if model.Port == c.Server.Port {
				b.error("model_port_conflict", base("port"), fmt.Sprintf("models.%s.port conflicts with server.port", id))
			}
			if c.Server.LAN.Enabled && model.Port == c.Server.LAN.Port {
				b.error("model_port_conflict", base("port"), fmt.Sprintf("models.%s.port conflicts with server.lan.port", id))
			}
		}
		if model.Host != "" {
			ip := net.ParseIP(model.Host)
			if ip == nil || ip.IsUnspecified() {
				b.error("model_host_invalid", base("host"), fmt.Sprintf("models.%s.host must be a valid, non-unspecified IP address", id))
			}
		}
		if model.Context <= 0 {
			b.error("model_context_invalid", base("context"), fmt.Sprintf("models.%s.context must be positive", id))
		}
		if model.Batch <= 0 {
			b.error("model_batch_invalid", base("batch"), fmt.Sprintf("models.%s.batch must be positive", id))
		}
		if model.UBatch <= 0 {
			b.error("model_ubatch_invalid", base("ubatch"), fmt.Sprintf("models.%s.ubatch must be positive", id))
		} else if model.Batch > 0 && model.UBatch > model.Batch {
			b.error("model_ubatch_invalid", base("ubatch"), fmt.Sprintf("models.%s.ubatch must be no greater than batch", id))
		}
		if model.Parallel <= 0 {
			b.error("model_parallel_invalid", base("parallel"), fmt.Sprintf("models.%s.parallel must be positive", id))
		}
		if model.Temperature != nil && (math.IsNaN(*model.Temperature) || math.IsInf(*model.Temperature, 0) || *model.Temperature < 0) {
			b.error("sampling_invalid", base("temperature"), fmt.Sprintf("models.%s.temperature must be a finite non-negative number", id))
		}
		if model.TopP != nil && (math.IsNaN(*model.TopP) || math.IsInf(*model.TopP, 0) || *model.TopP <= 0 || *model.TopP > 1) {
			b.error("sampling_invalid", base("top_p"), fmt.Sprintf("models.%s.top_p must be greater than 0 and at most 1", id))
		}
		if model.TopK != nil && *model.TopK < 0 {
			b.error("sampling_invalid", base("top_k"), fmt.Sprintf("models.%s.top_k must be non-negative", id))
		}
		if model.PresencePenalty != nil && !finite(*model.PresencePenalty) {
			b.error("sampling_invalid", base("presence_penalty"), fmt.Sprintf("models.%s.presence_penalty must be finite", id))
		}
		if model.FrequencyPenalty != nil && !finite(*model.FrequencyPenalty) {
			b.error("sampling_invalid", base("frequency_penalty"), fmt.Sprintf("models.%s.frequency_penalty must be finite", id))
		}
		if model.NPredict != nil && *model.NPredict < -1 {
			b.error("sampling_invalid", base("n_predict"), fmt.Sprintf("models.%s.n_predict must be -1 or non-negative", id))
		}
		if model.RepeatPenalty != nil && (!finite(*model.RepeatPenalty) || *model.RepeatPenalty < 0) {
			b.error("sampling_invalid", base("repeat_penalty"), fmt.Sprintf("models.%s.repeat_penalty must be a finite non-negative number", id))
		}
		if model.FlashAttn != nil && !oneOf(*model.FlashAttn, "on", "off", "auto") {
			b.error("sampling_invalid", base("flash_attn"), fmt.Sprintf("models.%s.flash_attn must be on, off or auto", id))
		}
		if model.Device != nil {
			if err := validateDevice(*model.Device); err != nil {
				b.error("sampling_invalid", base("device"), fmt.Sprintf("models.%s.device: %v", id, err))
			}
		}
		if model.GPULayers != "" && model.NGPULayers != nil && model.GPULayers != *model.NGPULayers {
			b.error("model_gpu_layers_conflict", base("gpu_layers"), fmt.Sprintf("models.%s.gpu_layers and models.%s.n_gpu_layers conflict", id, id))
		}
		gpuLayers := model.EffectiveGPULayers()
		if gpuLayers == "" {
			b.error("model_gpu_layers_required", base("gpu_layers"), fmt.Sprintf("models.%s.gpu_layers or models.%s.n_gpu_layers is required", id, id))
		} else if gpuLayers != "all" {
			layers, err := strconv.Atoi(gpuLayers)
			if err != nil || layers < 0 {
				b.error("model_gpu_layers_invalid", base("gpu_layers"), fmt.Sprintf("models.%s.gpu_layers/n_gpu_layers must be a non-negative integer or all", id))
			}
		}
		if model.SplitMode != nil && !oneOf(*model.SplitMode, "none", "layer", "row", "tensor") {
			b.error("sampling_invalid", base("split_mode"), fmt.Sprintf("models.%s.split_mode must be none, layer, row or tensor", id))
		}
		validateReasoningReport(id, model, b)
		validateExtraArgsReport(id, model, b)
		if duration, err := time.ParseDuration(model.TimeAlive); err != nil || duration < 0 {
			b.error("model_time_alive_invalid", base("time_alive"), fmt.Sprintf("models.%s.time_alive must be a non-negative duration", id))
		}
	}
}

func validateReasoningReport(id string, model ModelConfig, b *reportBuilder) {
	if model.Reasoning != "" && !oneOf(model.Reasoning, "on", "off", "auto", "none", "deepseek", "deepseek-legacy") {
		b.error("reasoning_value_invalid", modelFieldPath(id, "reasoning"), fmt.Sprintf("models.%s.reasoning must be on, off or auto; legacy format values are none, deepseek or deepseek-legacy", id))
	}
	if model.ReasoningFormat != "" && !oneOf(model.ReasoningFormat, "auto", "none", "deepseek", "deepseek-legacy") {
		b.error("reasoning_format_invalid", modelFieldPath(id, "reasoning_format"), fmt.Sprintf("models.%s.reasoning_format must be auto, none, deepseek or deepseek-legacy", id))
	}
	if model.ReasoningEffort != "" && !oneOf(model.ReasoningEffort, "low", "medium", "high") {
		b.error("reasoning_effort_invalid", modelFieldPath(id, "reasoning_effort"), fmt.Sprintf("models.%s.reasoning_effort must be low, medium or high", id))
	}
	if model.UsesLegacyReasoningFormat() && model.ReasoningFormat != "" {
		b.error("reasoning_conflict", modelFieldPath(id, "reasoning"), fmt.Sprintf("models.%s.reasoning is a legacy format value and conflicts with reasoning_format; use reasoning_format only", id))
	}
	for _, warning := range model.ReasoningWarnings() {
		b.warning("reasoning_legacy", modelFieldPath(id, "reasoning"), fmt.Sprintf("models.%s: %s", id, warning))
	}
}

func validateExtraArgsReport(id string, model ModelConfig, b *reportBuilder) {
	flags := map[string]string{}
	add := func(parameter string, names ...string) {
		for _, name := range names {
			flags[name] = parameter
		}
	}
	add("path", "-m", "--model")
	add("host", "--host")
	add("port", "--port")
	add("context", "-c", "--ctx-size")
	add("batch", "-b", "--batch-size")
	add("ubatch", "-ub", "--ubatch-size")
	add("gpu_layers/n_gpu_layers", "-ngl", "--gpu-layers", "--n-gpu-layers")
	add("cache_type_k", "--cache-type-k")
	add("cache_type_v", "--cache-type-v")
	add("parallel", "--parallel")
	add("temperature", "--temp", "--temperature")
	add("top_p", "--top-p")
	add("top_k", "--top-k")
	add("presence_penalty", "--presence-penalty")
	add("frequency_penalty", "--frequency-penalty")
	add("n_predict", "-n", "--predict", "--n-predict")
	add("repeat_penalty", "--repeat-penalty")
	add("flash_attn", "-fa", "--flash-attn")
	add("device", "-dev", "--device")
	add("split_mode", "-sm", "--split-mode")
	add("metrics", "--metrics")
	add("fit", "--fit")
	add("cache_prompt", "--cache-prompt", "--no-cache-prompt")
	add("no_nmproj", "--mmproj-auto", "--no-mmproj", "--no-mmproj-auto")
	add("log_file", "--log-file")
	add("alias", "--alias")
	if model.Reasoning != "" {
		if model.UsesLegacyReasoningFormat() {
			add("reasoning (legacy format)", "--reasoning-format")
		} else {
			add("reasoning", "--reasoning")
		}
	}
	if model.ReasoningFormat != "" {
		add("reasoning_format", "--reasoning-format")
	}
	if model.ReasoningEffort != "" {
		add("reasoning_effort", "--reasoning-effort")
	}
	for index, raw := range model.ExtraArgs {
		flag := strings.TrimSpace(raw)
		if split := strings.IndexByte(flag, '='); split >= 0 {
			flag = flag[:split]
		}
		if parameter, ok := flags[flag]; ok {
			path := modelFieldPath(id, fmt.Sprintf("extra_args[%d]", index))
			b.error("extra_args_conflict", path, fmt.Sprintf("models.%s.%s duplicates typed flag %q in extra_args", id, parameter, flag))
		}
	}
}

func validateLANReport(c *Config, b *reportBuilder) {
	lan := c.Server.LAN
	if !lan.Enabled {
		return
	}
	ip := net.ParseIP(lan.Host)
	if ip == nil || ip.IsLoopback() || ip.IsUnspecified() {
		b.error("lan_host_invalid", "server.lan.host", "server.lan.host must be a non-loopback, non-unspecified IP address")
	}
	if lan.Port < 1 || lan.Port > 65535 {
		b.error("port_invalid", "server.lan.port", "server.lan.port must be between 1 and 65535")
	} else if lan.Port == c.Server.Port {
		b.error("port_conflict", "server.lan.port", "server.lan.port conflicts with server.port")
	}
	if lan.Auth.Type != "bearer" {
		b.error("lan_auth_type_invalid", "server.lan.auth.type", "server.lan.auth.type must be bearer")
	}
	if lan.Auth.APIKeysEnv == "" {
		b.error("lan_auth_env_required", "server.lan.auth.api_keys_env", "server.lan.auth.api_keys_env is required when LAN is enabled")
	} else if strings.TrimSpace(os.Getenv(lan.Auth.APIKeysEnv)) == "" {
		b.error("lan_auth_env_missing", "server.lan.auth.api_keys_env", fmt.Sprintf("server.lan.auth environment variable %q is not set", lan.Auth.APIKeysEnv))
	} else {
		for _, key := range strings.Split(os.Getenv(lan.Auth.APIKeysEnv), ",") {
			if strings.TrimSpace(key) == "" {
				b.error("lan_auth_env_invalid", "server.lan.auth.api_keys_env", fmt.Sprintf("server.lan.auth environment variable %q contains an empty API key", lan.Auth.APIKeysEnv))
				break
			}
		}
	}
	if len(lan.Access.Allow) == 0 {
		b.error("lan_allowlist_required", "server.lan.access.allow", "server.lan.access.allow must not be empty when LAN is enabled")
	}
	for index, cidr := range lan.Access.Allow {
		if _, _, err := net.ParseCIDR(cidr); err != nil {
			b.error("lan_cidr_invalid", fmt.Sprintf("server.lan.access.allow[%d]", index), fmt.Sprintf("server.lan.access.allow contains invalid CIDR %q", cidr))
		}
	}
	if lan.TLS.UsesTLS() {
		if lan.TLS.CertFile == "" || lan.TLS.KeyFile == "" {
			b.error("tls_files_required", "server.lan.tls", "server.lan.tls cert_file and key_file are required when TLS is enabled")
		} else if !filepath.IsAbs(lan.TLS.CertFile) || !filepath.IsAbs(lan.TLS.KeyFile) {
			b.error("tls_paths_invalid", "server.lan.tls", "server.lan.tls cert_file and key_file must be absolute paths")
		}
		for _, item := range []struct {
			name, path string
		}{{"cert_file", lan.TLS.CertFile}, {"key_file", lan.TLS.KeyFile}} {
			if item.path == "" || !filepath.IsAbs(item.path) {
				continue
			}
			info, err := os.Stat(item.path)
			if err != nil {
				b.error("tls_file_inaccessible", "server.lan.tls."+item.name, fmt.Sprintf("server.lan.tls.%s: %v", item.name, err))
			} else if !info.Mode().IsRegular() {
				b.error("tls_file_not_regular", "server.lan.tls."+item.name, fmt.Sprintf("server.lan.tls.%s must be a regular file", item.name))
			}
		}
	}
}

func (c *Config) ValidateBackendOptionsReport() []ValidationIssue {
	needsInspection := false
	for _, model := range c.Models {
		if model.HasExtendedLlamaOptions() {
			needsInspection = true
			break
		}
	}
	if !needsInspection {
		return nil
	}
	output, err := exec.Command(c.Runtime.Binary, "--help").CombinedOutput()
	if err != nil {
		return []ValidationIssue{{
			Code:    "backend_capability_probe_failed",
			Path:    "runtime.binary",
			Message: "runtime.binary --help failed while checking configured llama.cpp options",
		}}
	}
	help := string(output)
	ids := make([]string, 0, len(c.Models))
	for id := range c.Models {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	issues := make([]ValidationIssue, 0)
	for _, id := range ids {
		for _, option := range c.Models[id].llamaOptionRequirements() {
			if !strings.Contains(help, option.flag) {
				issues = append(issues, ValidationIssue{
					Code:    "backend_option_unsupported",
					Path:    modelFieldPath(id, option.parameter),
					Message: fmt.Sprintf("models.%s.%s is not supported by the configured llama.cpp backend (missing %s)", id, option.parameter, option.flag),
				})
			}
		}
	}
	return issues
}

func (c *Config) ValidateBackendOptions() error {
	issues := c.ValidateBackendOptionsReport()
	if len(issues) != 0 {
		return &ValidationError{Report: ValidationReport{Errors: issues}}
	}
	return nil
}
