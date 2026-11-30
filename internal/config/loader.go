package config

import (
	"bytes"
	"crypto/tls"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

func Load(path string) (Config, error) {
	cfg, report := LoadReport(path)
	if report.HasErrors() {
		return Config{}, &ValidationError{Report: report}
	}
	return cfg, nil
}

// LoadReadOnly applies the same YAML decoding, environment expansion, defaults,
// and structural validation as Load without probing or executing the backend.
// It is intended for configuration inspection and validation commands.
func LoadReadOnly(path string) (Config, error) {
	cfg, report := LoadReadOnlyReport(path)
	if report.HasErrors() {
		return Config{}, &ValidationError{Report: report}
	}
	return cfg, nil
}

// LoadReport is the startup loader's aggregated validation entry point.
func LoadReport(path string) (Config, ValidationReport) {
	return loadReport(path, true)
}

// LoadReadOnlyReport is the inspector's aggregated, side-effect-free entry
// point. Backend capability probing is intentionally not performed.
func LoadReadOnlyReport(path string) (Config, ValidationReport) {
	return loadReport(path, false)
}

func loadReport(path string, checkBackendOptions bool) (Config, ValidationReport) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, reportWithError("config_file_unreadable", "$file", err.Error())
	}
	var cfg Config
	expanded := os.ExpandEnv(string(data))
	decoder := yaml.NewDecoder(bytes.NewReader([]byte(expanded)))
	decoder.KnownFields(true)
	if err := decoder.Decode(&cfg); err != nil {
		return Config{}, redactReport(data, reportWithError("yaml_decode", "$file", fmt.Sprintf("decode config: %v", err)))
	}
	if cfg.Scheduler.IdempotencyStore == "" {
		cfg.Scheduler.IdempotencyStore = path + ".idempotency.json"
	}
	if cfg.Recovery.JournalPath == "" {
		cfg.Recovery.JournalPath = path + ".recovery.json"
	}
	if host := os.Getenv("LARM_HOST"); host != "" {
		cfg.Server.Host = host
	}
	if port := os.Getenv("LARM_PORT"); port != "" {
		cfg.Server.Port, err = strconv.Atoi(port)
		if err != nil {
			return Config{}, redactReport(data, reportWithError("environment_override_invalid", "server.port", fmt.Sprintf("LARM_PORT: %v", err)))
		}
	}
	if binary := os.Getenv("LARM_BINARY"); binary != "" {
		cfg.Runtime.Binary = binary
	}
	report := cfg.ValidateReport()
	if !report.HasErrors() && checkBackendOptions {
		for _, issue := range cfg.ValidateBackendOptionsReport() {
			report.Errors = append(report.Errors, issue)
		}
	}
	if cfg.Server.LAN.Enabled && cfg.Server.LAN.TLS.UsesTLS() {
		if !hasIssue(report, "server.lan.tls.cert_file") &&
			!hasIssue(report, "server.lan.tls.key_file") &&
			cfg.Server.LAN.TLS.CertFile != "" && cfg.Server.LAN.TLS.KeyFile != "" &&
			filepath.IsAbs(cfg.Server.LAN.TLS.CertFile) && filepath.IsAbs(cfg.Server.LAN.TLS.KeyFile) {
			if _, err := tls.LoadX509KeyPair(cfg.Server.LAN.TLS.CertFile, cfg.Server.LAN.TLS.KeyFile); err != nil {
				report.Errors = append(report.Errors, ValidationIssue{Code: "tls_certificate_invalid", Path: "server.lan.tls", Message: fmt.Sprintf("server.lan.tls: %v", err)})
			}
		}
	}
	return cfg, redactReport(data, report)
}

func hasIssue(report ValidationReport, path string) bool {
	for _, issue := range report.Errors {
		if issue.Path == path {
			return true
		}
	}
	return false
}

func reportWithError(code, path, message string) ValidationReport {
	return ValidationReport{
		Errors:   []ValidationIssue{{Code: code, Path: path, Message: message}},
		Warnings: make([]ValidationIssue, 0),
	}
}

var environmentVariablePattern = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

func redactReport(data []byte, report ValidationReport) ValidationReport {
	secrets := make([]string, 0)
	for _, match := range environmentVariablePattern.FindAllSubmatch(data, -1) {
		if value := os.Getenv(string(match[1])); value != "" {
			secrets = append(secrets, value)
		}
	}
	for _, name := range []string{"LARM_HOST", "LARM_PORT", "LARM_BINARY"} {
		if value := os.Getenv(name); value != "" {
			secrets = append(secrets, value)
		}
	}
	sort.Slice(secrets, func(i, j int) bool { return len(secrets[i]) > len(secrets[j]) })
	for index := range report.Errors {
		for _, secret := range secrets {
			report.Errors[index].Message = strings.ReplaceAll(report.Errors[index].Message, secret, "<redacted>")
		}
	}
	for index := range report.Warnings {
		for _, secret := range secrets {
			report.Warnings[index].Message = strings.ReplaceAll(report.Warnings[index].Message, secret, "<redacted>")
		}
	}
	return report
}
