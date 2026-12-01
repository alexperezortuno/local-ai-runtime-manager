package supervisorcontract

import (
	"crypto/ed25519"
	"strconv"
	"time"
)

func ValidateKeyReference(key KeyReference, now time.Time) error {
	if key.KeyID == "" || key.Generation == 0 || len(key.PublicKey) != ed25519.PublicKeySize {
		return invalid(ErrInvalidFormat, "key_reference", "key", "key ID, positive generation, and Ed25519 public key are required")
	}
	if key.NotBefore.IsZero() || key.NotAfter.IsZero() || !key.NotAfter.After(key.NotBefore) {
		return invalid(ErrInvalidFormat, "key_reference", "validity", "key validity window is invalid")
	}
	if !now.IsZero() && (now.Before(key.NotBefore) || !now.Before(key.NotAfter)) {
		return invalid(ErrSignatureInvalid, "key_reference", "validity", "key is outside its validity window")
	}
	return nil
}

func ValidateTrustManifest(manifest TrustManifest, now time.Time) error {
	if manifest.SchemaVersion != ContractVersion {
		return invalid(ErrInvalidFormat, "trust_manifest", "schema_version", "unsupported trust manifest schema")
	}
	if err := ValidateIdentity(string(manifest.SupervisorID), "trust_manifest", "supervisor_id"); err != nil {
		return err
	}
	if manifest.PolicyVersion == "" || manifest.StoreGeneration == 0 || manifest.InitialSequence == 0 {
		return invalid(ErrInvalidFormat, "trust_manifest", "metadata", "policy, generation, and initial sequence are required")
	}
	if err := ValidateKeyReference(manifest.ActiveKey, now); err != nil {
		return err
	}
	if manifest.Integrity != IntegrityKnown && manifest.Integrity != RollbackNotDemonstrable &&
		manifest.Integrity != RollbackKnown && manifest.Integrity != IntegrityInvalid && manifest.Integrity != KeyRevoked {
		return invalid(ErrInvalidState, "trust_manifest", "integrity", "unknown integrity state")
	}
	for _, key := range manifest.RetainedKeys {
		if err := ValidateKeyReference(key, time.Time{}); err != nil {
			return err
		}
	}
	if manifest.StoreDigest != "" {
		return ValidateFingerprint(string(manifest.StoreDigest), "trust_manifest", "store_digest")
	}
	return nil
}

func ComputeCheckpointDigest(checkpoint IntegrityCheckpoint) CheckpointDigest {
	return CheckpointDigest(digest("larm/integrity-checkpoint/v1",
		checkpoint.SchemaVersion, string(checkpoint.SupervisorID),
		strconv.FormatUint(uint64(checkpoint.Sequence), 10),
		strconv.FormatUint(checkpoint.StoreGeneration, 10),
		string(checkpoint.RecordDigest), string(checkpoint.PreviousDigest),
		string(checkpoint.Key.KeyID), strconv.FormatUint(uint64(checkpoint.Key.Generation), 10),
	))
}

func ValidateIntegrityCheckpoint(checkpoint IntegrityCheckpoint, previous *IntegrityCheckpoint, now time.Time) error {
	if checkpoint.SchemaVersion != ContractVersion {
		return invalid(ErrInvalidFormat, "integrity_checkpoint", "schema_version", "unsupported checkpoint schema")
	}
	if err := ValidateIdentity(string(checkpoint.SupervisorID), "integrity_checkpoint", "supervisor_id"); err != nil {
		return err
	}
	if checkpoint.Sequence == 0 || checkpoint.StoreGeneration == 0 {
		return invalid(ErrSequenceInvalid, "integrity_checkpoint", "sequence", "checkpoint sequence and store generation must be positive")
	}
	if err := ValidateFingerprint(string(checkpoint.RecordDigest), "integrity_checkpoint", "record_digest"); err != nil {
		return err
	}
	if checkpoint.PreviousDigest != "" {
		if err := ValidateFingerprint(string(checkpoint.PreviousDigest), "integrity_checkpoint", "previous_digest"); err != nil {
			return err
		}
	}
	if err := ValidateKeyReference(checkpoint.Key, now); err != nil {
		return err
	}
	if previous != nil {
		if checkpoint.SupervisorID != previous.SupervisorID || checkpoint.StoreGeneration < previous.StoreGeneration ||
			checkpoint.Sequence <= previous.Sequence {
			return invalid(ErrSequenceInvalid, "integrity_checkpoint", "sequence", "checkpoint regresses or changes supervisor identity")
		}
		if checkpoint.Sequence != previous.Sequence+1 {
			return invalid(ErrSequenceInvalid, "integrity_checkpoint", "sequence", "checkpoint has a gap")
		}
		if checkpoint.PreviousDigest != checkpointDigest(previous) {
			return invalid(ErrDigestMismatch, "integrity_checkpoint", "previous_digest", "checkpoint chain does not reference previous checkpoint")
		}
	}
	if checkpoint.Integrity != IntegrityKnown && checkpoint.Integrity != RollbackNotDemonstrable &&
		checkpoint.Integrity != RollbackKnown && checkpoint.Integrity != IntegrityInvalid && checkpoint.Integrity != KeyRevoked {
		return invalid(ErrInvalidState, "integrity_checkpoint", "integrity", "unknown integrity state")
	}
	return nil
}

func checkpointDigest(checkpoint *IntegrityCheckpoint) CheckpointDigest {
	if checkpoint == nil {
		return ""
	}
	return ComputeCheckpointDigest(*checkpoint)
}

func ValidateCheckpointSignature(checkpoint IntegrityCheckpoint, publicKey ed25519.PublicKey) error {
	if len(publicKey) != ed25519.PublicKeySize || !ed25519.Verify(publicKey, []byte(string(ComputeCheckpointDigest(checkpoint))), checkpoint.Signature) {
		return invalid(ErrSignatureInvalid, "integrity_checkpoint", "signature", "checkpoint signature does not verify")
	}
	return nil
}

func ValidateRuntimeCheckpoint(checkpoint RuntimeCheckpoint) error {
	if checkpoint.SchemaVersion != ContractVersion {
		return invalid(ErrInvalidFormat, "runtime_checkpoint", "schema_version", "unsupported checkpoint schema")
	}
	for field, value := range map[string]string{
		"owner_instance_id": string(checkpoint.OwnerInstanceID), "larm_run_id": string(checkpoint.LARMRunID),
		"supervisor_id": string(checkpoint.SupervisorID),
	} {
		if err := ValidateIdentity(value, "runtime_checkpoint", field); err != nil {
			return err
		}
	}
	if checkpoint.RuntimeJournalGeneration == 0 || checkpoint.RuntimeJournalSequence == 0 || checkpoint.ActiveAuthorityEpoch == 0 {
		return invalid(ErrInvalidFormat, "runtime_checkpoint", "continuity", "runtime generation, sequence, and active epoch are required")
	}
	for field, value := range map[string]string{
		"runtime_journal_digest":        string(checkpoint.RuntimeJournalDigest),
		"supervisor_record_digest_seen": string(checkpoint.SupervisorRecordDigestSeen),
	} {
		if err := ValidateFingerprint(value, "runtime_checkpoint", field); err != nil {
			return err
		}
	}
	return nil
}

func ValidateSupervisorCheckpoint(checkpoint SupervisorCheckpoint) error {
	if checkpoint.SchemaVersion != ContractVersion {
		return invalid(ErrInvalidFormat, "supervisor_checkpoint", "schema_version", "unsupported checkpoint schema")
	}
	for field, value := range map[string]string{
		"supervisor_id": string(checkpoint.SupervisorID), "supervisor_instance_id": string(checkpoint.SupervisorInstanceID),
		"owner_instance_id": string(checkpoint.OwnerInstanceID), "larm_run_id": string(checkpoint.LARMRunID),
	} {
		if err := ValidateIdentity(value, "supervisor_checkpoint", field); err != nil {
			return err
		}
	}
	if checkpoint.SupervisorStoreGeneration == 0 || checkpoint.SupervisorSequence == 0 {
		return invalid(ErrSequenceInvalid, "supervisor_checkpoint", "sequence", "supervisor generation and sequence are required")
	}
	for field, value := range map[string]string{
		"supervisor_record_digest":    string(checkpoint.SupervisorRecordDigest),
		"runtime_journal_digest_seen": string(checkpoint.RuntimeJournalDigestSeen),
	} {
		if err := ValidateFingerprint(value, "supervisor_checkpoint", field); err != nil {
			return err
		}
	}
	return nil
}

func ValidateCheckpointConsistency(runtime RuntimeCheckpoint, supervisor SupervisorCheckpoint) error {
	if err := ValidateRuntimeCheckpoint(runtime); err != nil {
		return err
	}
	if err := ValidateSupervisorCheckpoint(supervisor); err != nil {
		return err
	}
	if runtime.OwnerInstanceID != supervisor.OwnerInstanceID || runtime.LARMRunID != supervisor.LARMRunID ||
		runtime.SupervisorID != supervisor.SupervisorID ||
		runtime.RuntimeJournalDigest != supervisor.RuntimeJournalDigestSeen ||
		runtime.SupervisorRecordDigestSeen != supervisor.SupervisorRecordDigest {
		return invalid(ErrCheckpointUnavailable, "checkpoint", "binding", "cross-checkpoint references are inconsistent")
	}
	return nil
}

func ValidateKeyRotation(rotation KeyRotationRecord) error {
	if err := ValidateKeyReference(rotation.Previous, time.Time{}); err != nil {
		return err
	}
	if err := ValidateKeyReference(rotation.Next, time.Time{}); err != nil {
		return err
	}
	if rotation.Next.Generation <= rotation.Previous.Generation || rotation.EffectiveAt.IsZero() {
		return invalid(ErrSequenceInvalid, "key_rotation", "generation", "key generation must increase")
	}
	return nil
}

func ValidateKeyRevocation(revocation KeyRevocationRecord) error {
	if err := ValidateKeyReference(revocation.Key, time.Time{}); err != nil {
		return err
	}
	if revocation.RevokedAt.IsZero() || revocation.Reason == "" {
		return invalid(ErrKeyRevoked, "key_revocation", "revocation", "revocation time and reason are required")
	}
	return nil
}

func CanAcceptNewEvidence(state IntegrityState, policy IntegrityPolicy) error {
	switch state {
	case IntegrityKnown:
		if policy.RequireIndependentFreshness && !policy.IndependentFreshnessDemonstrated {
			return invalid(ErrCheckpointUnavailable, "integrity", "state", "independent freshness is required but not demonstrated")
		}
		return nil
	case RollbackNotDemonstrable:
		if policy.RequireIndependentFreshness {
			return invalid(ErrRollbackNotDemonstrable, "integrity", "state", "anti-rollback freshness is not demonstrable")
		}
		return nil
	case RollbackKnown:
		return invalid(ErrRollbackKnown, "integrity", "state", "known rollback blocks guaranteed acceptance")
	case IntegrityInvalid:
		return invalid(ErrEvidenceInvalid, "integrity", "state", "invalid integrity blocks guaranteed acceptance")
	case KeyRevoked:
		return invalid(ErrKeyRevoked, "integrity", "state", "revoked key blocks new guaranteed evidence")
	default:
		return invalid(ErrInvalidState, "integrity", "state", "unknown integrity state")
	}
}
