package supervisorcontract

import "strings"

func ValidateScopePolicy(policy ScopePolicy) error {
	if policy.PolicyVersion == "" {
		return invalid(ErrScopeUnsupported, "scope_policy", "policy_version", "policy version is required")
	}
	switch policy.Mode {
	case ScopeLeaderOnly:
		if !policy.ExplicitOptIn {
			return invalid(ErrNoDescendantsUnverified, "scope_policy", "explicit_opt_in", "leader-only requires explicit policy selection")
		}
		if err := ValidateNoDescendantsPolicy(policy.NoDescendants); err != nil {
			return err
		}
	case ScopeObserved:
		if !policy.ExplicitOptIn {
			return invalid(ErrNoDescendantsUnverified, "scope_policy", "explicit_opt_in", "observed scope requires explicit opt-in")
		}
		if !policy.RequireEnumeration {
			return invalid(ErrIncompleteScope, "scope_policy", "require_enumeration", "observed scope requires a declared enumeration")
		}
	case ScopeConfined:
		if !policy.ExplicitOptIn || !policy.RequireCgroupV2 {
			return invalid(ErrScopeUnsupported, "scope_policy", "capabilities", "confined scope requires explicit cgroup policy")
		}
	default:
		return invalid(ErrScopeUnsupported, "scope_policy", "mode", "unknown scope mode")
	}
	return nil
}

func ValidateNoDescendantsPolicy(policy *NoDescendantsPolicy) error {
	if policy == nil || !policy.Verified || strings.TrimSpace(policy.ExecutableID) == "" ||
		policy.ExecutableVersion == "" || policy.PolicyVersion == "" ||
		policy.NoDescendantsClaim == "" || len(policy.RelevantCapabilities) == 0 ||
		len(policy.EvidenceRequirements) == 0 {
		return invalid(ErrNoDescendantsUnverified, "no_descendants_policy", "policy", "verified executable, configuration, capabilities, version, claim, and evidence requirements are required")
	}
	if err := ValidateFingerprint(string(policy.ExecutableDigest), "no_descendants_policy", "executable_digest"); err != nil {
		return err
	}
	if err := ValidateFingerprint(string(policy.EffectiveConfigurationFingerprint), "no_descendants_policy", "configuration_fingerprint"); err != nil {
		return err
	}
	return nil
}

func ValidateScopeAgainstCapabilities(policy ScopePolicy, capabilities PlatformCapabilities) error {
	if err := ValidateScopePolicy(policy); err != nil {
		return err
	}
	if !capabilities.LeaderWait {
		return invalid(ErrWaitUnavailable, "scope", "leader_wait", "leader wait capability is not declared")
	}
	switch policy.Mode {
	case ScopeLeaderOnly:
		return nil
	case ScopeObserved:
		if !capabilities.DescendantEnumeration {
			return invalid(ErrScopeUnsupported, "scope", "descendant_enumeration", "observed scope requires declared enumeration capability")
		}
		return nil
	case ScopeConfined:
		if strings.EqualFold(capabilities.OS, "darwin") || strings.EqualFold(capabilities.OS, "macos") {
			return invalid(ErrScopeUnsupported, "scope", "platform", "confined scope is unsupported on common macOS")
		}
		if !strings.EqualFold(capabilities.OS, "linux") || !capabilities.CgroupV2 || !capabilities.CgroupV2Sealed || !capabilities.CgroupV2Verifiable {
			return invalid(ErrScopeUnsupported, "scope", "cgroup_v2", "confined scope requires sealed, verifiable cgroup v2")
		}
		return nil
	}
	return invalid(ErrScopeUnsupported, "scope", "mode", "unknown scope mode")
}

func EvaluateScope(policy ScopePolicy, observation ScopeObservation, capabilities PlatformCapabilities) (ScopeClosure, error) {
	if err := ValidateScopeAgainstCapabilities(policy, capabilities); err != nil {
		return ScopeUnsupported, err
	}
	if observation.Mode != policy.Mode {
		return ScopeUnsupported, invalid(ErrInvalidIdentity, "scope_observation", "mode", "observation mode cannot change policy mode")
	}
	if !observation.LeaderWaitVerified || !observation.WaitResultClassifiable {
		return ScopeUnsupported, invalid(ErrWaitUnavailable, "scope_observation", "wait", "leader wait is not verified and classifiable")
	}
	switch policy.Mode {
	case ScopeLeaderOnly:
		if observation.EscapedDescendant {
			return EscapedScope, invalid(ErrEscapedScope, "scope_observation", "escaped_descendant", "descendant escaped leader-only policy")
		}
		return LeaderWaitVerified, nil
	case ScopeObserved:
		if observation.EscapedDescendant {
			return EscapedScope, invalid(ErrEscapedScope, "scope_observation", "escaped_descendant", "observed scope recorded an escape")
		}
		if !observation.EnumerationComplete {
			return IncompleteScope, invalid(ErrIncompleteScope, "scope_observation", "enumeration_complete", "observed enumeration is incomplete")
		}
		return ObservedScopeClosed, nil
	case ScopeConfined:
		if observation.EscapedDescendant {
			return EscapedScope, invalid(ErrEscapedScope, "scope_observation", "escaped_descendant", "confined scope recorded an escape")
		}
		if !observation.EnumerationComplete {
			return IncompleteScope, invalid(ErrIncompleteScope, "scope_observation", "enumeration_complete", "confined scope is not closed")
		}
		return ConfinedScopeClosed, nil
	}
	return ScopeUnsupported, invalid(ErrScopeUnsupported, "scope_observation", "mode", "unknown scope mode")
}

func ValidateNoAutomaticDowngrade(from, to ScopeMode) error {
	if from == ScopeConfined && to != ScopeConfined {
		return invalid(ErrScopeUnsupported, "scope", "mode", "confined scope cannot downgrade automatically")
	}
	if from == ScopeLeaderOnly && to == ScopeObserved {
		return invalid(ErrScopeUnsupported, "scope", "mode", "scope mode is immutable for a registration")
	}
	return nil
}
