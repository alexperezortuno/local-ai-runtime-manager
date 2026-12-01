package supervisor

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"gopkg.in/yaml.v3"
	"local-ai-runtime/internal/supervisorcontract"
)

// Config is deliberately independent from Runtime's configuration.
type Config struct {
	SupervisorID              supervisorcontract.SupervisorID    `yaml:"supervisor_id"`
	OwnerInstanceID           supervisorcontract.OwnerInstanceID `yaml:"owner_instance_id"`
	SocketPath                string                             `yaml:"socket_path"`
	StorePath                 string                             `yaml:"store_path"`
	TrustManifestPath         string                             `yaml:"trust_manifest_path"`
	SigningKeyPath            string                             `yaml:"signing_key_path"`
	PolicyVersion             string                             `yaml:"policy_version"`
	ExecutableAllowlist       []ExecutableRule                   `yaml:"executable_allowlist"`
	EnvironmentAllowlist      []string                           `yaml:"environment_allowlist"`
	WorkingDirectoryAllowlist []string                           `yaml:"working_directory_allowlist"`
	Scope                     ScopeConfig                        `yaml:"scope_policy"`
	IPCLimits                 IPCLimits                          `yaml:"ipc_limits"`
	ConnectionTimeout         time.Duration                      `yaml:"connection_timeout"`
	RequestTimeout            time.Duration                      `yaml:"request_timeout"`
	OutputCapture             OutputLimits                       `yaml:"output_capture"`
	ObservationInterval       time.Duration                      `yaml:"observation_interval"`
	ShutdownPolicy            string                             `yaml:"shutdown_policy"`
}

type ExecutableRule struct {
	ID      string                                `yaml:"id"`
	Path    string                                `yaml:"path"`
	Digests []supervisorcontract.ExecutableDigest `yaml:"digests"`
	Args    [][]string                            `yaml:"args"`
}

type IPCLimits struct {
	MaxConnections int `yaml:"max_connections"`
	MaxFrameBytes  int `yaml:"max_frame_bytes"`
	MaxInFlight    int `yaml:"max_in_flight"`
}

type OutputLimits struct {
	MaxBytes   int           `yaml:"max_bytes"`
	DrainGrace time.Duration `yaml:"drain_grace"`
}

type ScopeConfig struct {
	Mode               supervisorcontract.ScopeMode `yaml:"mode"`
	ExplicitOptIn      bool                         `yaml:"explicit_opt_in"`
	PolicyVersion      string                       `yaml:"policy_version"`
	RequireEnumeration bool                         `yaml:"require_enumeration"`
	RequireCgroupV2    bool                         `yaml:"require_cgroup_v2"`
}

func LoadConfig(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return Config{}, fmt.Errorf("invalid supervisor config: %w", err)
	}
	if cfg.Scope.Mode == "" {
		cfg.Scope.Mode = supervisorcontract.OBSERVED
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func (c Config) Validate() error {
	for field, value := range map[string]string{
		"supervisor_id":     string(c.SupervisorID),
		"owner_instance_id": string(c.OwnerInstanceID),
		"store_path":        c.StorePath, "socket_path": c.SocketPath,
		"trust_manifest_path": c.TrustManifestPath, "signing_key_path": c.SigningKeyPath,
		"policy_version": c.PolicyVersion,
	} {
		if value == "" {
			return fmt.Errorf("%s is required", field)
		}
	}
	if err := supervisorcontract.ValidateIdentity(string(c.SupervisorID), "config", "supervisor_id"); err != nil {
		return err
	}
	if err := supervisorcontract.ValidateIdentity(string(c.OwnerInstanceID), "config", "owner_instance_id"); err != nil {
		return err
	}
	if !filepath.IsAbs(c.StorePath) || !filepath.IsAbs(c.SocketPath) ||
		!filepath.IsAbs(c.TrustManifestPath) || !filepath.IsAbs(c.SigningKeyPath) {
		return errors.New("supervisor paths must be absolute")
	}
	if c.Scope.Mode == "" {
		c.Scope.Mode = supervisorcontract.OBSERVED
	}
	if !c.Scope.ExplicitOptIn {
		return errors.New("scope_policy.explicit_opt_in must be true")
	}
	if c.IPCLimits.MaxConnections <= 0 {
		return errors.New("ipc_limits.max_connections must be positive")
	}
	if c.IPCLimits.MaxFrameBytes < 1024 {
		return errors.New("ipc_limits.max_frame_bytes is too small")
	}
	if c.IPCLimits.MaxInFlight <= 0 {
		return errors.New("ipc_limits.max_in_flight must be positive")
	}
	if c.OutputCapture.MaxBytes <= 0 {
		return errors.New("output_capture.max_bytes must be positive")
	}
	for _, rule := range c.ExecutableAllowlist {
		if rule.ID == "" || !filepath.IsAbs(rule.Path) {
			return errors.New("executable allowlist requires an ID and absolute path")
		}
	}
	return nil
}

func (c Config) validationPolicy() (supervisorcontract.SpawnValidationPolicy, map[string]string) {
	p := supervisorcontract.SpawnValidationPolicy{
		KnownExecutableIDs:        map[string]bool{},
		AllowedExecutableRoots:    []string{},
		AllowedExecutableDigests:  map[string][]supervisorcontract.ExecutableDigest{},
		AllowedArgumentVectors:    map[string][][]string{},
		AllowedEnvironmentKeys:    map[string]bool{},
		AllowedWorkingDirectories: append([]string(nil), c.WorkingDirectoryAllowlist...),
		MaxArguments:              128, MaxArgumentBytes: 64 << 10, MaxEnvironmentEntries: 64, MaxEnvironmentBytes: 64 << 10,
	}
	paths := map[string]string{}
	for _, key := range c.EnvironmentAllowlist {
		p.AllowedEnvironmentKeys[key] = true
	}
	for _, rule := range c.ExecutableAllowlist {
		p.KnownExecutableIDs[rule.ID] = true
		p.AllowedExecutableDigests[rule.ID] = append([]supervisorcontract.ExecutableDigest(nil), rule.Digests...)
		p.AllowedArgumentVectors[rule.ID] = append([][]string(nil), rule.Args...)
		paths[rule.ID] = rule.Path
	}
	return p, paths
}
