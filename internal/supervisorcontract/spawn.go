package supervisorcontract

import (
	"path/filepath"
	"strings"
	"unicode/utf8"
)

func validateSpawnShape(spec SpawnSpec) error {
	if spec.SchemaVersion != "" && spec.SchemaVersion != SpawnSpecVersion {
		return invalid(ErrInvalidFormat, "spawn_spec", "schema_version", "unsupported spawn schema")
	}
	if strings.TrimSpace(spec.ExecutableID) == "" || strings.TrimSpace(spec.PolicyVersion) == "" {
		return invalid(ErrSpawnPolicyRejected, "spawn_spec", "identity", "executable_id and policy_version are required")
	}
	if _, err := canonicalPath(spec.ExecutablePath); err != nil {
		return err
	}
	if err := ValidateFingerprint(string(spec.ExecutableDigest), "spawn_spec", "executable_digest"); err != nil {
		return err
	}
	if err := ValidateFingerprint(string(spec.ConfigFingerprint), "spawn_spec", "config_fingerprint"); err != nil {
		return err
	}
	if spec.WorkingDirectory != "" {
		if _, err := canonicalPath(spec.WorkingDirectory); err != nil {
			return err
		}
	}
	for _, argument := range spec.ArgumentVector {
		if !utf8.ValidString(argument) || strings.ContainsAny(argument, "\x00\r\n") {
			return invalid(ErrArgumentPolicyRejected, "spawn_spec", "argument_vector", "contains invalid encoding or control characters")
		}
		if isShellArgument(argument) {
			return invalid(ErrArgumentPolicyRejected, "spawn_spec", "argument_vector", "shell execution is not permitted")
		}
		if strings.TrimSpace(argument) == "" {
			return invalid(ErrArgumentPolicyRejected, "spawn_spec", "argument_vector", "arguments cannot be empty")
		}
	}
	for key, value := range spec.Environment {
		if !utf8.ValidString(key) || !utf8.ValidString(value) || strings.ContainsAny(key+value, "\x00\r\n") {
			return invalid(ErrEnvironmentPolicyRejected, "spawn_spec", "environment", "contains invalid encoding or control characters")
		}
		if key == "" || strings.Contains(key, "=") {
			return invalid(ErrEnvironmentPolicyRejected, "spawn_spec", "environment", "environment key is invalid")
		}
		if key == "PATH" {
			return invalid(ErrEnvironmentPolicyRejected, "spawn_spec", "environment", "PATH is not an implicit executable authority")
		}
	}
	if spec.Scope.Mode == "" {
		return invalid(ErrScopeUnsupported, "spawn_spec", "scope", "scope mode is required")
	}
	if err := ValidateScopePolicy(spec.Scope); err != nil {
		return err
	}
	if spec.Scope.Mode == ScopeLeaderOnly {
		policy := spec.Scope.NoDescendants
		if policy.ExecutableID != spec.ExecutableID ||
			policy.ExecutableDigest != spec.ExecutableDigest ||
			policy.EffectiveConfigurationFingerprint != spec.ConfigFingerprint ||
			policy.PolicyVersion != spec.Scope.PolicyVersion ||
			policy.PolicyVersion != spec.PolicyVersion {
			return invalid(ErrNoDescendantsUnverified, "spawn_spec", "scope", "NoDescendants policy is not bound to executable, configuration, or policy version")
		}
	}
	return nil
}

func ValidateSpawnSpec(spec SpawnSpec, policy SpawnValidationPolicy, capabilities PlatformCapabilities) error {
	if err := validateSpawnShape(spec); err != nil {
		return err
	}
	if !policy.KnownExecutableIDs[spec.ExecutableID] {
		return invalid(ErrSpawnPolicyRejected, "spawn_spec", "executable_id", "executable is not in the provisioned policy")
	}
	if len(policy.AllowedExecutableRoots) > 0 && !underAnyRoot(spec.ExecutablePath, policy.AllowedExecutableRoots) {
		return invalid(ErrSpawnPolicyRejected, "spawn_spec", "executable_path", "path is outside the allowlist")
	}
	if allowed := policy.AllowedExecutableDigests[spec.ExecutableID]; len(allowed) > 0 && !containsDigest(allowed, spec.ExecutableDigest) {
		return invalid(ErrSpawnPolicyRejected, "spawn_spec", "executable_digest", "digest is not allowed")
	}
	if allowed := policy.AllowedArgumentVectors[spec.ExecutableID]; len(allowed) > 0 && !containsArgs(allowed, spec.ArgumentVector) {
		return invalid(ErrArgumentPolicyRejected, "spawn_spec", "argument_vector", "argument vector is not the authorized ordered vector")
	}
	if policy.MaxArguments > 0 && len(spec.ArgumentVector) > policy.MaxArguments {
		return invalid(ErrArgumentPolicyRejected, "spawn_spec", "argument_vector", "argument count exceeds policy")
	}
	if policy.MaxArgumentBytes > 0 && joinedBytes(spec.ArgumentVector) > policy.MaxArgumentBytes {
		return invalid(ErrArgumentPolicyRejected, "spawn_spec", "argument_vector", "argument size exceeds policy")
	}
	if policy.MaxEnvironmentEntries > 0 && len(spec.Environment) > policy.MaxEnvironmentEntries {
		return invalid(ErrEnvironmentPolicyRejected, "spawn_spec", "environment", "environment entry count exceeds policy")
	}
	if policy.MaxEnvironmentBytes > 0 && environmentBytes(spec.Environment) > policy.MaxEnvironmentBytes {
		return invalid(ErrEnvironmentPolicyRejected, "spawn_spec", "environment", "environment size exceeds policy")
	}
	for key := range spec.Environment {
		if key == "PATH" && !policy.AllowExplicitPathEnv {
			return invalid(ErrEnvironmentPolicyRejected, "spawn_spec", "environment", "PATH is not allowed by policy")
		}
		if !policy.AllowedEnvironmentKeys[key] {
			return invalid(ErrEnvironmentPolicyRejected, "spawn_spec", "environment", "environment key is not allowed")
		}
	}
	if spec.WorkingDirectory != "" && len(policy.AllowedWorkingDirectories) > 0 && !containsString(policy.AllowedWorkingDirectories, spec.WorkingDirectory) {
		return invalid(ErrSpawnPolicyRejected, "spawn_spec", "working_directory", "working directory is not allowlisted")
	}
	if err := ValidateScopeAgainstCapabilities(spec.Scope, capabilities); err != nil {
		return err
	}
	expected := ComputeSpawnSpecDigest(spec)
	if spec.SpawnSpecDigest != "" && spec.SpawnSpecDigest != expected {
		return invalid(ErrDigestMismatch, "spawn_spec", "spawn_spec_digest", "digest does not match canonical fields")
	}
	return nil
}

func ValidatePersistableSpawnMetadata(metadata PersistableSpawnMetadata, spec SpawnSpec, commitments SecretCommitmentPolicy) error {
	if metadata.SchemaVersion != "" && metadata.SchemaVersion != SpawnSpecVersion {
		return invalid(ErrInvalidFormat, "spawn_metadata", "schema_version", "unsupported metadata schema")
	}
	if metadata.ExecutableID != spec.ExecutableID || metadata.ExecutableDigest != spec.ExecutableDigest ||
		metadata.ConfigFingerprint != spec.ConfigFingerprint || metadata.PolicyVersion != spec.PolicyVersion {
		return invalid(ErrIdentityMismatch, "spawn_metadata", "identity", "metadata does not match spawn specification")
	}
	if metadata.Scope.Mode != spec.Scope.Mode || metadata.Scope.PolicyVersion != spec.Scope.PolicyVersion {
		return invalid(ErrIdentityMismatch, "spawn_metadata", "scope", "metadata scope does not match transient specification")
	}
	if metadata.ArgumentCount != len(spec.ArgumentVector) || metadata.EnvironmentKeyCount != len(spec.Environment) {
		return invalid(ErrInvariantViolation, "spawn_metadata", "counts", "metadata counts do not match transient specification")
	}
	if len(metadata.SecretKeys) > 0 {
		if !commitments.Approved || commitments.KeyReference == "" || commitments.Domain == "" {
			return invalid(ErrEnvironmentPolicyRejected, "spawn_metadata", "secret_keys", "secret-bearing metadata requires an approved keyed commitment")
		}
		if metadata.EnvironmentCommitment == "" {
			return invalid(ErrEnvironmentPolicyRejected, "spawn_metadata", "environment_commitment", "secret commitment is required")
		}
		if strings.HasPrefix(string(metadata.EnvironmentCommitment), "sha256:") {
			return invalid(ErrEnvironmentPolicyRejected, "spawn_metadata", "environment_commitment", "simple public digest is not a secret commitment")
		}
	}
	return nil
}

func isShellArgument(value string) bool {
	lower := strings.ToLower(value)
	if lower == "sh" || lower == "bash" || lower == "zsh" || lower == "fish" ||
		lower == "cmd" || lower == "powershell" || lower == "pwsh" {
		return true
	}
	// `-c` is a valid llama-server context flag; reject shell interpreters
	// above, but do not classify an otherwise safe backend argument as shell.
	return strings.ContainsAny(value, ";&|`$<>")
}

func underAnyRoot(path string, roots []string) bool {
	for _, root := range roots {
		if clean, err := canonicalPath(root); err == nil {
			rel, err := filepath.Rel(clean, path)
			if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return true
			}
		}
	}
	return false
}

func containsDigest(values []ExecutableDigest, wanted ExecutableDigest) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func containsArgs(values [][]string, wanted []string) bool {
	for _, value := range values {
		if len(value) != len(wanted) {
			continue
		}
		match := true
		for i := range value {
			if value[i] != wanted[i] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

func containsString(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func joinedBytes(values []string) int {
	total := 0
	for _, value := range values {
		total += len(value)
	}
	return total
}

func environmentBytes(values map[string]string) int {
	total := 0
	for key, value := range values {
		total += len(key) + len(value)
	}
	return total
}
