package supervisorcontract

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

func digest(domain string, fields ...string) Fingerprint {
	h := sha256.New()
	writeCanonicalString(h, domain)
	for _, field := range fields {
		writeCanonicalString(h, field)
	}
	return Fingerprint("sha256:" + hex.EncodeToString(h.Sum(nil)))
}

func writeCanonicalString(w interface{ Write([]byte) (int, error) }, value string) {
	_, _ = fmt.Fprintf(w, "%d:", len(value))
	_, _ = w.Write([]byte(value))
}

func ValidateFingerprint(value string, entity, field string) error {
	if len(value) != len("sha256:")+64 || !strings.HasPrefix(value, "sha256:") {
		return invalid(ErrInvalidFormat, entity, field, "must use sha256:<64 lowercase hex characters>")
	}
	if _, err := hex.DecodeString(value[len("sha256:"):]); err != nil || value != strings.ToLower(value) {
		return invalid(ErrInvalidFormat, entity, field, "must use lowercase hexadecimal encoding")
	}
	return nil
}

func ComputeFingerprint(domain string, fields ...string) Fingerprint {
	return digest(domain, fields...)
}

func ComputeModelFingerprint(fields ...string) ModelFingerprint {
	return ModelFingerprint(digest("larm/model-fingerprint/v1", fields...))
}

func ComputeConfigFingerprint(fields ...string) ConfigFingerprint {
	return ConfigFingerprint(digest("larm/config-fingerprint/v1", fields...))
}

func ComputeExecutableDigest(fields ...string) ExecutableDigest {
	return ExecutableDigest(digest("larm/executable-digest/v1", fields...))
}

func ComputeAuthorizationFingerprint(fields ...string) AuthorizationDigest {
	return AuthorizationDigest(digest("larm/authorization-digest/v1", fields...))
}

func ComputeSpawnSpecDigest(spec SpawnSpec) SpawnSpecDigest {
	canonical, _ := CanonicalSpawnSpec(spec)
	return SpawnSpecDigest(digest("larm/spawn-spec/v1", string(canonical)))
}

func ComputeSpawnSpecDigestChecked(spec SpawnSpec) (SpawnSpecDigest, error) {
	canonical, err := CanonicalSpawnSpec(spec)
	if err != nil {
		return "", err
	}
	return SpawnSpecDigest(digest("larm/spawn-spec/v1", string(canonical))), nil
}

func CanonicalSpawnSpec(spec SpawnSpec) ([]byte, error) {
	if err := validateSpawnShape(spec); err != nil {
		return nil, err
	}
	var b strings.Builder
	put := func(value string) { fmt.Fprintf(&b, "%d:%s;", len(value), value) }
	put(SpawnSpecVersion)
	put(spec.ExecutableID)
	put(spec.ExecutablePath)
	put(string(spec.ExecutableDigest))
	put(strconvJoin(spec.ArgumentVector))
	keys := make([]string, 0, len(spec.Environment))
	for key := range spec.Environment {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		put(key)
		put(spec.Environment[key])
	}
	put(spec.WorkingDirectory)
	put(string(spec.ConfigFingerprint))
	put(spec.PolicyVersion)
	put(string(spec.Scope.Mode))
	put(boolString(spec.Scope.ExplicitOptIn))
	put(spec.Scope.PolicyVersion)
	put(boolString(spec.Scope.RequireEnumeration))
	put(boolString(spec.Scope.RequireCgroupV2))
	if spec.Scope.NoDescendants != nil {
		put("present")
		put(spec.Scope.NoDescendants.ExecutableID)
		put(string(spec.Scope.NoDescendants.ExecutableDigest))
		put(spec.Scope.NoDescendants.ExecutableVersion)
		put(string(spec.Scope.NoDescendants.EffectiveConfigurationFingerprint))
		put(spec.Scope.NoDescendants.PolicyVersion)
		put(spec.Scope.NoDescendants.NoDescendantsClaim)
		capabilities := append([]string(nil), spec.Scope.NoDescendants.RelevantCapabilities...)
		sort.Strings(capabilities)
		for _, capability := range capabilities {
			put(capability)
		}
		requirements := append([]string(nil), spec.Scope.NoDescendants.EvidenceRequirements...)
		sort.Strings(requirements)
		for _, requirement := range requirements {
			put(requirement)
		}
	} else {
		put("absent")
	}
	return []byte(b.String()), nil
}

func boolString(value bool) string {
	if value {
		return "true"
	}
	return "false"
}

func strconvJoin(values []string) string {
	var b strings.Builder
	for _, value := range values {
		fmt.Fprintf(&b, "%d:%s;", len(value), value)
	}
	return b.String()
}

func canonicalPath(path string) (string, error) {
	if path == "" || !filepath.IsAbs(path) {
		return "", invalid(ErrInvalidFormat, "spawn_spec", "path", "must be absolute")
	}
	clean := filepath.Clean(path)
	if clean != path {
		return "", invalid(ErrSpawnPolicyRejected, "spawn_spec", "path", "path traversal or ambiguous path")
	}
	return clean, nil
}
