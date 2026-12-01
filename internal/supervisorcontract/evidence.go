package supervisorcontract

import (
	"crypto/ed25519"
	"strconv"
	"time"
)

func ValidateProcessIdentity(identity ProcessIdentity, expected ProcessInstanceID) error {
	if err := ValidateIdentity(string(identity.ProcessInstanceID), "process_identity", "process_instance_id"); err != nil {
		return err
	}
	if identity.ProcessInstanceID != expected {
		return invalid(ErrIdentityMismatch, "process_identity", "process_instance_id", "physical identity targets another process instance")
	}
	if identity.PID <= 0 || identity.PGID <= 0 || identity.StartIdentity == "" || !identity.Verified {
		return invalid(ErrIdentityMismatch, "process_identity", "identity", "verified PID, PGID and start identity are required")
	}
	return nil
}

func ValidateWaitResult(wait WaitResult, expectedPID int64) error {
	if !wait.Observed || !wait.Classifiable || wait.WaitOwner == "" || wait.WaitMethod == "" ||
		wait.WaitedPID <= 0 || wait.WaitedPID != expectedPID || !wait.ProcessAbsent || wait.ObservedAt.IsZero() {
		return invalid(ErrWaitUnavailable, "wait_result", "wait", "real, owned, classifiable wait result is required")
	}
	if wait.Exited == wait.Signaled {
		return invalid(ErrInvalidFormat, "wait_result", "status", "wait result must be exactly exited or signaled")
	}
	if wait.Exited && wait.ExitCode == nil {
		return invalid(ErrInvalidFormat, "wait_result", "exit_code", "exited result requires an exit code")
	}
	if wait.Signaled && wait.Signal == "" {
		return invalid(ErrInvalidFormat, "wait_result", "signal", "signaled result requires a signal")
	}
	return ValidateIdentity(string(wait.WaitOwner), "wait_result", "wait_owner")
}

func ComputeAttestationDigest(attestation PhysicalTerminationAttestation) EvidenceDigest {
	return EvidenceDigest(digest("larm/physical-termination-attestation/v1",
		attestation.SchemaVersion, attestation.EvidenceID, string(attestation.Type),
		string(attestation.Result), string(attestation.Guarantee), string(attestation.WitnessID),
		string(attestation.WitnessKeyID), strconv.FormatUint(uint64(attestation.WitnessSequence), 10),
		string(attestation.RegistrationID), string(attestation.OwnerInstanceID),
		string(attestation.LARMRunID), string(attestation.ProcessInstanceID),
		attestation.ObservedAt.UTC().Format(time.RFC3339Nano),
		string(attestation.ProcessIdentity.ProcessInstanceID),
		attestation.ProcessIdentity.StartIdentity,
		strconv.FormatInt(attestation.ProcessIdentity.PID, 10),
		strconv.FormatInt(attestation.ProcessIdentity.PGID, 10),
		attestation.Wait.WaitMethod,
		string(attestation.ScopeObservation.Mode),
		string(attestation.ScopeObservation.Closure),
		string(attestation.DescendantScopeDigest),
	))
}

func AttestationSigningBytes(attestation PhysicalTerminationAttestation) []byte {
	digestValue := ComputeAttestationDigest(attestation)
	return []byte(string(digestValue))
}

func ValidatePhysicalTerminationAttestation(attestation PhysicalTerminationAttestation, publicKey ed25519.PublicKey) error {
	if attestation.SchemaVersion != ContractVersion || attestation.Type != EvidencePhysicalAttested {
		return invalid(ErrEvidenceInvalid, "physical_termination_attestation", "type", "attestation schema or type is invalid")
	}
	if err := ValidateIdentity(attestation.EvidenceID, "physical_termination_attestation", "evidence_id"); err != nil {
		return err
	}
	for field, value := range map[string]string{
		"witness_id": string(attestation.WitnessID), "registration_id": string(attestation.RegistrationID),
		"owner_instance_id": string(attestation.OwnerInstanceID), "larm_run_id": string(attestation.LARMRunID),
		"process_instance_id": string(attestation.ProcessInstanceID),
	} {
		if err := ValidateIdentity(value, "physical_termination_attestation", field); err != nil {
			return err
		}
	}
	if attestation.WitnessKeyID == "" || attestation.WitnessSequence == 0 || attestation.ObservedAt.IsZero() {
		return invalid(ErrEvidenceInvalid, "physical_termination_attestation", "metadata", "witness key, sequence, and observation time are required")
	}
	if err := ValidateCorrelationBinding(attestation.Correlation, nil); err != nil {
		return err
	}
	if attestation.Result == AttestationSuccess {
		if err := ValidateProcessIdentity(attestation.ProcessIdentity, attestation.ProcessInstanceID); err != nil {
			return err
		}
		if err := ValidateWaitResult(attestation.Wait, attestation.ProcessIdentity.PID); err != nil {
			return err
		}
		if attestation.ScopeObservation.Closure != ObservedScopeClosed &&
			attestation.ScopeObservation.Closure != ConfinedScopeClosed &&
			attestation.ScopeObservation.Closure != LeaderWaitVerified {
			return invalid(ErrIncompleteScope, "physical_termination_attestation", "scope", "successful attestation requires a declared closed scope")
		}
	}
	if attestation.Correlation.State == CorrelationConflict {
		return invalid(ErrCorrelationConflict, "physical_termination_attestation", "correlation", "conflicting correlation cannot be accepted")
	}
	expected := ComputeAttestationDigest(attestation)
	if attestation.RecordDigest != expected {
		return invalid(ErrDigestMismatch, "physical_termination_attestation", "record_digest", "attestation digest does not match immutable fields")
	}
	if len(publicKey) != ed25519.PublicKeySize || !ed25519.Verify(publicKey, AttestationSigningBytes(attestation), attestation.Signature) {
		return invalid(ErrSignatureInvalid, "physical_termination_attestation", "signature", "fixture signature does not verify")
	}
	return nil
}

func ValidateCorrelationBinding(binding CorrelationBinding, previous *CorrelationBinding) error {
	if err := ValidateIdentity(string(binding.RegistrationID), "correlation", "registration_id"); err != nil {
		return err
	}
	if err := ValidateIdentity(string(binding.ProcessInstanceID), "correlation", "process_instance_id"); err != nil {
		return err
	}
	if binding.Version == 0 {
		return invalid(ErrInvalidFormat, "correlation", "version", "correlation version starts at one")
	}
	switch binding.State {
	case CorrelationNotBound, CorrelationOpen, CorrelationBound, CorrelationClosed, CorrelationUnavailable:
	case CorrelationConflict:
		return invalid(ErrCorrelationConflict, "correlation", "state", "conflicting correlation is not valid for acceptance")
	default:
		return invalid(ErrInvalidFormat, "correlation", "state", "unknown correlation state")
	}
	if previous != nil {
		if binding.RegistrationID != previous.RegistrationID || binding.ProcessInstanceID != previous.ProcessInstanceID ||
			binding.Version <= previous.Version {
			return invalid(ErrInvalidTransition, "correlation", "version", "correlation versions must increase for one registration")
		}
		if previous.State == CorrelationClosed && binding.State != CorrelationClosed {
			return invalid(ErrInvalidTransition, "correlation", "state", "closed correlation cannot reopen")
		}
	}
	if binding.State == CorrelationClosed && binding.BindingDigest == "" {
		return invalid(ErrDigestMismatch, "correlation", "binding_digest", "closed correlation requires a binding digest")
	}
	return nil
}

func ValidateProcessTerminationAcceptance(acceptance ProcessTerminationAcceptance, attestation PhysicalTerminationAttestation, binding CorrelationBinding) error {
	if acceptance.SchemaVersion != "" && acceptance.SchemaVersion != ContractVersion {
		return invalid(ErrInvalidFormat, "acceptance", "schema_version", "unsupported acceptance schema")
	}
	if err := ValidateIdentity(acceptance.AcceptanceID, "acceptance", "acceptance_id"); err != nil {
		return err
	}
	if acceptance.State != AcceptanceProcessTerminationVerified {
		return invalid(ErrInvalidState, "acceptance", "state", "only verified acceptance is validated by this function")
	}
	if attestation.Result != AttestationSuccess || attestation.Type != EvidencePhysicalAttested {
		return invalid(ErrEvidenceRequired, "acceptance", "physical_evidence", "successful physical attestation is required")
	}
	if acceptance.ProcessInstanceID != attestation.ProcessInstanceID || acceptance.RegistrationID != attestation.RegistrationID ||
		acceptance.PhysicalEvidenceID != attestation.EvidenceID || acceptance.PhysicalEvidenceDigest != attestation.RecordDigest {
		return invalid(ErrEvidenceMismatch, "acceptance", "references", "acceptance references do not match attestation")
	}
	if acceptance.GuaranteeAccepted == "" || acceptance.GuaranteeAccepted != attestation.ScopeObservation.Closure {
		return invalid(ErrEvidenceMismatch, "acceptance", "guarantee", "accepted scope guarantee differs from physical evidence")
	}
	if !acceptance.PhysicalEvidenceSignatureValid {
		return invalid(ErrSignatureInvalid, "acceptance", "signature", "acceptance requires verified physical evidence")
	}
	if binding.State != CorrelationClosed {
		return invalid(ErrCorrelationConflict, "acceptance", "correlation", "acceptance requires closed correlation")
	}
	if acceptance.Correlation.Version != binding.Version || acceptance.Correlation.BindingDigest != binding.BindingDigest {
		return invalid(ErrCorrelationConflict, "acceptance", "correlation", "acceptance correlation reference differs")
	}
	if acceptance.AcceptedBy != "Runtime" && acceptance.AcceptedBy != "Recovery" {
		return invalid(ErrInvalidIdentity, "acceptance", "accepted_by", "acceptance authority must be Runtime or Recovery")
	}
	if acceptance.AcceptedAt.IsZero() || acceptance.RegistrySnapshotDigest == "" ||
		acceptance.SchedulerSnapshotDigest == "" || acceptance.JournalRecordDigest == "" ||
		acceptance.PreconditionsDigest == "" || acceptance.AcceptanceDigest == "" {
		return invalid(ErrEvidenceRequired, "acceptance", "preconditions", "acceptance requires owner references and precondition digests")
	}
	return nil
}

func PreserveAttestationAfterSupervisorLoss(attestation PhysicalTerminationAttestation, availability SupervisorAvailability) (EvidenceState, SupervisorAvailability, error) {
	if attestation.Type != EvidencePhysicalAttested || attestation.Result != AttestationSuccess {
		return EvidenceInvalid, availability, invalid(ErrEvidenceInvalid, "attestation", "state", "only durable physical attestations are preserved")
	}
	if availability == SupervisorUnavailable {
		return EvidencePhysicalAttested, SupervisorUnavailable, nil
	}
	return EvidencePhysicalAttested, availability, nil
}
