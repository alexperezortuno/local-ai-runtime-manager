package supervisorstore

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"time"

	"local-ai-runtime/internal/supervisorcontract"
)

func (s *Store) validatePayloadLocked(kind RecordType, payload []byte, at time.Time) error {
	return validatePayloadState(kind, payload, at, s.state)
}

func validatePayloadState(kind RecordType, payload []byte, at time.Time, state State) error {
	switch kind {
	case RecordSupervisorIdentity:
		var value SupervisorIdentity
		if err := decodeJSON(payload, &value); err != nil {
			return storeError("validate supervisor identity", ErrCorrupt, err)
		}
		if value.SchemaVersion != supervisorcontract.ContractVersion ||
			value.StableIdentityVersion == "" {
			return storeError("validate supervisor identity", ErrInvalidInput, errors.New("identity schema and stable version are required"))
		}
		if state.SupervisorID != "" && value.SupervisorID != state.SupervisorID {
			return contractFailure("validate supervisor identity", supervisorcontract.ErrOwnerInstanceMismatch, "identity does not belong to the Store supervisor")
		}
		return supervisorcontract.ValidateIdentity(string(value.SupervisorID), "supervisor_identity", "supervisor_id")
	case RecordSupervisorInstance:
		var value SupervisorInstance
		if err := decodeJSON(payload, &value); err != nil {
			return storeError("validate supervisor instance", ErrCorrupt, err)
		}
		if value.SchemaVersion != supervisorcontract.ContractVersion {
			return storeError("validate supervisor instance", ErrIncompatible, nil)
		}
		if err := supervisorcontract.ValidateIdentity(string(value.SupervisorID), "supervisor_instance", "supervisor_id"); err != nil {
			return contractError("validate supervisor instance", err)
		}
		if state.SupervisorID != "" && value.SupervisorID != state.SupervisorID {
			return contractFailure("validate supervisor instance", supervisorcontract.ErrOwnerInstanceMismatch, "instance does not belong to the Store supervisor")
		}
		return supervisorcontract.ValidateIdentity(string(value.SupervisorInstanceID), "supervisor_instance", "supervisor_instance_id")
	case RecordRuntimeAuthority:
		var value supervisorcontract.RuntimeAuthorityRecord
		if err := decodeJSON(payload, &value); err != nil {
			return storeError("validate authority", ErrCorrupt, err)
		}
		if err := supervisorcontract.ValidateAuthorityRecord(value); err != nil {
			return contractError("validate authority", err)
		}
		if state.Authority != nil && value.AuthorityEpoch < state.Authority.AuthorityEpoch {
			return storeError("validate authority", ErrCorrupt, errors.New("authority epoch regressed"))
		}
		return nil
	case RecordAuthorityTransfer:
		var value supervisorcontract.AuthorityTransfer
		if err := decodeJSON(payload, &value); err != nil {
			return storeError("validate authority transfer", ErrCorrupt, err)
		}
		current := authorityOrNone(state, value.OwnerInstanceID)
		if err := supervisorcontract.ValidateAuthorityTransfer(value, current); err != nil {
			return contractError("validate authority transfer", err)
		}
		if value.State != supervisorcontract.AuthorityTransferPending &&
			value.State != supervisorcontract.AuthorityActive {
			return storeError("validate authority transfer", ErrInvalidInput, errors.New("transfer state must be pending or active"))
		}
		return nil
	case RecordRuntimeSession:
		var value supervisorcontract.RuntimeSession
		if err := decodeJSON(payload, &value); err != nil {
			return storeError("validate runtime session", ErrCorrupt, err)
		}
		if err := supervisorcontract.ValidateRuntimeSession(value, time.Time{}); err != nil {
			return contractError("validate runtime session", err)
		}
		return nil
	case RecordSpawnRegistration:
		var value supervisorcontract.SpawnRegistration
		if err := decodeJSON(payload, &value); err != nil {
			return storeError("validate spawn registration", ErrCorrupt, err)
		}
		return contractError("validate spawn registration", supervisorcontract.ValidateSpawnRegistration(value))
	case RecordSpawnMetadata:
		var value supervisorcontract.PersistableSpawnMetadata
		if err := decodeJSON(payload, &value); err != nil {
			return storeError("validate spawn metadata", ErrCorrupt, err)
		}
		if value.SchemaVersion != "" && value.SchemaVersion != supervisorcontract.SpawnSpecVersion {
			return storeError("validate spawn metadata", ErrIncompatible, nil)
		}
		if value.ExecutableID == "" || value.ArgumentCount < 0 || value.EnvironmentKeyCount < 0 {
			return storeError("validate spawn metadata", ErrInvalidInput, errors.New("metadata identity and non-negative counts are required"))
		}
		if len(value.SecretKeys) > 0 {
			if value.EnvironmentCommitment == "" || len(string(value.EnvironmentCommitment)) >= len("sha256:") &&
				string(value.EnvironmentCommitment)[:len("sha256:")] == "sha256:" {
				return storeError("validate spawn metadata", ErrInvalidInput, errors.New("secret-bearing metadata requires a non-public keyed commitment"))
			}
		}
		return nil
	case RecordProcessIdentity:
		var value supervisorcontract.ProcessIdentity
		if err := decodeJSON(payload, &value); err != nil {
			return storeError("validate process identity", ErrCorrupt, err)
		}
		return contractError("validate process identity", supervisorcontract.ValidateProcessIdentity(value, value.ProcessInstanceID))
	case RecordSignalAuthorization, RecordSignal:
		var value supervisorcontract.SignalRecord
		if err := decodeJSON(payload, &value); err != nil {
			return storeError("validate signal", ErrCorrupt, err)
		}
		if err := supervisorcontract.ValidateSignalRecord(value, at); err != nil {
			return contractError("validate signal", err)
		}
		authority := authorityOrNone(state, value.Authorization.OwnerInstanceID)
		session, ok := state.Sessions[value.Authorization.RuntimeSessionID]
		if !ok {
			return contractFailure("validate signal", supervisorcontract.ErrRunNotAuthorized, "runtime session is not durable")
		}
		if kind == RecordSignalAuthorization && value.State != supervisorcontract.SignalAuthorized {
			return storeError("validate signal authorization", ErrInvalidInput, errors.New("authorization record must start in SIGNAL_AUTHORIZED"))
		}
		if value.State == supervisorcontract.SignalAuthorized {
			if err := supervisorcontract.ValidateSignalAuthorization(value.Authorization, authority, session, at); err != nil {
				return contractError("validate signal authorization", err)
			}
		}
		return nil
	case RecordSyscallResult:
		var value supervisorcontract.SyscallResult
		if err := decodeJSON(payload, &value); err != nil {
			return storeError("validate syscall result", ErrCorrupt, err)
		}
		if value.Errno < 0 {
			return storeError("validate syscall result", ErrInvalidInput, errors.New("errno cannot be negative"))
		}
		return nil
	case RecordPhysicalTermination:
		var value supervisorcontract.PhysicalTerminationAttestation
		if err := decodeJSON(payload, &value); err != nil {
			return storeError("validate physical evidence", ErrCorrupt, err)
		}
		key, ok := trustKey(state.TrustManifest, value.WitnessKeyID)
		if !ok {
			return contractFailure("validate physical evidence", supervisorcontract.ErrSignatureInvalid, "witness key is not in the durable trust manifest")
		}
		if err := supervisorcontract.CanAcceptNewEvidence(state.TrustManifest.Integrity, supervisorcontract.IntegrityPolicy{}); err != nil {
			return contractError("validate physical evidence", err)
		}
		return contractError("validate physical evidence", supervisorcontract.ValidatePhysicalTerminationAttestation(value, key))
	case RecordWaitResult:
		var value supervisorcontract.WaitResult
		if err := decodeJSON(payload, &value); err != nil {
			return storeError("validate wait result", ErrCorrupt, err)
		}
		if value.WaitOwner == "" || value.WaitMethod == "" || value.WaitedPID <= 0 ||
			value.ObservedAt.IsZero() {
			return storeError("validate wait result", ErrInvalidInput, errors.New("wait owner, method, PID and supplied timestamp are required"))
		}
		return contractError("validate wait result", supervisorcontract.ValidateIdentity(string(value.WaitOwner), "wait_result", "wait_owner"))
	case RecordCorrelationBinding:
		var value supervisorcontract.CorrelationBinding
		if err := decodeJSON(payload, &value); err != nil {
			return storeError("validate correlation", ErrCorrupt, err)
		}
		var previous *supervisorcontract.CorrelationBinding
		if known, ok := state.Correlations[value.RegistrationID]; ok {
			previous = &known
		}
		return contractError("validate correlation", supervisorcontract.ValidateCorrelationBinding(value, previous))
	case RecordAcceptance:
		var value supervisorcontract.ProcessTerminationAcceptance
		if err := decodeJSON(payload, &value); err != nil {
			return storeError("validate acceptance", ErrCorrupt, err)
		}
		evidence, ok := state.Evidence[value.PhysicalEvidenceID]
		if !ok {
			return contractFailure("validate acceptance", supervisorcontract.ErrEvidenceRequired, "physical evidence is not durable")
		}
		binding, ok := state.Correlations[value.RegistrationID]
		if !ok {
			return contractFailure("validate acceptance", supervisorcontract.ErrCorrelationConflict, "correlation is not durable")
		}
		return contractError("validate acceptance", supervisorcontract.ValidateProcessTerminationAcceptance(value, evidence, binding))
	case RecordTrustManifest:
		var value supervisorcontract.TrustManifest
		if err := decodeJSON(payload, &value); err != nil {
			return storeError("validate trust manifest", ErrCorrupt, err)
		}
		if state.SupervisorID != "" && value.SupervisorID != state.SupervisorID {
			return contractFailure("validate trust manifest", supervisorcontract.ErrOwnerInstanceMismatch, "trust manifest belongs to another supervisor")
		}
		return contractError("validate trust manifest", supervisorcontract.ValidateTrustManifest(value, time.Time{}))
	case RecordKeyRotation:
		var value supervisorcontract.KeyRotationRecord
		if err := decodeJSON(payload, &value); err != nil {
			return storeError("validate key rotation", ErrCorrupt, err)
		}
		if len(value.Signature) == 0 {
			return contractFailure("validate key rotation", supervisorcontract.ErrSignatureInvalid, "rotation signature is required")
		}
		if state.TrustManifest == nil || state.TrustManifest.ActiveKey.KeyID != value.Previous.KeyID ||
			state.TrustManifest.ActiveKey.Generation != value.Previous.Generation {
			return contractFailure("validate key rotation", supervisorcontract.ErrTrustCompromised, "rotation does not extend the active trust key")
		}
		return contractError("validate key rotation", supervisorcontract.ValidateKeyRotation(value))
	case RecordKeyRevocation:
		var value supervisorcontract.KeyRevocationRecord
		if err := decodeJSON(payload, &value); err != nil {
			return storeError("validate key revocation", ErrCorrupt, err)
		}
		if len(value.Signature) == 0 {
			return contractFailure("validate key revocation", supervisorcontract.ErrSignatureInvalid, "revocation signature is required")
		}
		if state.TrustManifest == nil {
			return contractFailure("validate key revocation", supervisorcontract.ErrTrustCompromised, "revocation has no durable trust manifest")
		}
		return contractError("validate key revocation", supervisorcontract.ValidateKeyRevocation(value))
	case RecordRuntimeCheckpoint:
		var value supervisorcontract.RuntimeCheckpoint
		if err := decodeJSON(payload, &value); err != nil {
			return storeError("validate runtime checkpoint", ErrCorrupt, err)
		}
		return contractError("validate runtime checkpoint", supervisorcontract.ValidateRuntimeCheckpoint(value))
	case RecordSupervisorCheckpoint:
		var value supervisorcontract.SupervisorCheckpoint
		if err := decodeJSON(payload, &value); err != nil {
			return storeError("validate supervisor checkpoint", ErrCorrupt, err)
		}
		return contractError("validate supervisor checkpoint", supervisorcontract.ValidateSupervisorCheckpoint(value))
	case RecordAcknowledgement:
		var value Acknowledgement
		if err := decodeJSON(payload, &value); err != nil {
			return storeError("validate acknowledgement", ErrCorrupt, err)
		}
		if value.SchemaVersion != supervisorcontract.ContractVersion || value.AcknowledgementID == "" ||
			value.ReferencedRecordID == "" || value.ReferencedDigest == "" || value.Consumer == "" || value.State == "" {
			return storeError("validate acknowledgement", ErrInvalidInput, errors.New("acknowledgement fields are required"))
		}
		return supervisorcontract.ValidateFingerprint(value.ReferencedDigest, "acknowledgement", "referenced_digest")
	case RecordConfirmation:
		var value Confirmation
		if err := decodeJSON(payload, &value); err != nil {
			return storeError("validate confirmation", ErrCorrupt, err)
		}
		if value.SchemaVersion != supervisorcontract.ContractVersion || value.ConfirmationID == "" ||
			value.ReferencedID == "" || value.ReferencedDigest == "" || value.Kind == "" {
			return storeError("validate confirmation", ErrInvalidInput, errors.New("confirmation fields are required"))
		}
		return supervisorcontract.ValidateFingerprint(value.ReferencedDigest, "confirmation", "referenced_digest")
	default:
		return storeError("validate payload", ErrIncompatible, errors.New("unknown record type"))
	}
}

func (s *Store) validateDomainTransitionLocked(kind RecordType, payload []byte) error {
	return s.validateDomainTransitionState(s.state, kind, payload)
}

func validateSignalTransitionForState(state State, value supervisorcontract.SignalRecord) error {
	previous, ok := state.Signals[value.Authorization.AuthorizationID]
	if !ok {
		if value.State != supervisorcontract.SignalAuthorized {
			return contractFailure("signal transition", supervisorcontract.ErrInvalidTransition, "signal must begin with authorization")
		}
		return nil
	}
	if err := supervisorcontract.ValidateSignalRecordTransition(previous, value); err != nil {
		return contractError("signal transition", err)
	}
	if value.State == supervisorcontract.SignalAttempted {
		authority := authorityOrNone(state, value.Authorization.OwnerInstanceID)
		if authority.State == supervisorcontract.AuthorityTransferPending {
			return contractFailure("signal transition", supervisorcontract.ErrTransferPending, "authority transfer is pending")
		}
		if authority.AuthorityEpoch != value.Authorization.AuthorityEpoch ||
			authority.ActiveRuntimeSessionID != value.Authorization.RuntimeSessionID {
			return contractFailure("signal transition", supervisorcontract.ErrAuthorityFenced, "signal authority is fenced")
		}
	}
	return nil
}

func (s *Store) validateDomainTransitionState(state State, kind RecordType, payload []byte) error {
	switch kind {
	case RecordRuntimeAuthority:
		var value supervisorcontract.RuntimeAuthorityRecord
		_ = decodeJSON(payload, &value)
		if state.Authority != nil && value.AuthorityEpoch == state.Authority.AuthorityEpoch &&
			value.State != state.Authority.State && value.State != supervisorcontract.AuthorityRevoked &&
			value.State != supervisorcontract.AuthorityBlocked {
			return contractFailure("authority transition", supervisorcontract.ErrInvalidTransition, "authority state changed without a transfer record")
		}
		if state.Authority != nil && (state.Authority.State == supervisorcontract.AuthorityRevoked ||
			state.Authority.State == supervisorcontract.AuthorityBlocked) && value.State == supervisorcontract.AuthorityActive {
			return contractFailure("authority transition", supervisorcontract.ErrAuthorityFenced, "revoked or blocked authority cannot reactivate")
		}
	case RecordAuthorityTransfer:
		var value supervisorcontract.AuthorityTransfer
		_ = decodeJSON(payload, &value)
		if state.Authority != nil && value.State == supervisorcontract.AuthorityActive &&
			state.Authority.State != supervisorcontract.AuthorityTransferPending &&
			value.PreviousAuthorityEpoch != state.Authority.AuthorityEpoch {
			return contractFailure("authority transition", supervisorcontract.ErrAuthorityConflict, "authority transfer conflicts with current state")
		}
	case RecordRuntimeSession:
		var value supervisorcontract.RuntimeSession
		_ = decodeJSON(payload, &value)
		if previous, ok := state.Sessions[value.RuntimeSessionID]; ok &&
			previous.State == supervisorcontract.SessionRevoked &&
			value.State == supervisorcontract.SessionActive {
			return contractFailure("session transition", supervisorcontract.ErrAuthorityFenced, "revoked session cannot reactivate")
		}
	case RecordSpawnRegistration:
		var value supervisorcontract.SpawnRegistration
		_ = decodeJSON(payload, &value)
		if previous, ok := state.Registrations[value.RegistrationID]; ok {
			if err := supervisorcontract.ValidateRegistrationTransition(previous.State, value.State); err != nil {
				return contractError("registration transition", err)
			}
		}
	case RecordSignalAuthorization, RecordSignal:
		var value supervisorcontract.SignalRecord
		_ = decodeJSON(payload, &value)
		return validateSignalTransitionForState(state, value)
	case RecordProcessIdentity:
		var value supervisorcontract.ProcessIdentity
		_ = decodeJSON(payload, &value)
		if _, ok := state.ProcessIdentities[value.ProcessInstanceID]; ok {
			return storeError("process identity", ErrRecordConflict, errors.New("physical identity cannot be replaced"))
		}
	case RecordPhysicalTermination:
		var value supervisorcontract.PhysicalTerminationAttestation
		_ = decodeJSON(payload, &value)
		if _, ok := state.Evidence[value.EvidenceID]; ok {
			return storeError("physical evidence", ErrRecordConflict, errors.New("evidence ID already exists"))
		}
	case RecordCorrelationBinding:
		var value supervisorcontract.CorrelationBinding
		_ = decodeJSON(payload, &value)
		if previous, ok := state.Correlations[value.RegistrationID]; ok && value.Version <= previous.Version {
			return contractFailure("correlation transition", supervisorcontract.ErrInvalidTransition, "correlation version cannot regress")
		}
	case RecordAcceptance:
		var value supervisorcontract.ProcessTerminationAcceptance
		_ = decodeJSON(payload, &value)
		if previous, ok := state.Acceptances[value.AcceptanceID]; ok {
			if err := supervisorcontract.ValidateAcceptanceTransition(previous.State, value.State); err != nil {
				return contractError("acceptance transition", err)
			}
		}
	}
	return nil
}

func authorityOrNone(state State, owner supervisorcontract.OwnerInstanceID) supervisorcontract.RuntimeAuthorityRecord {
	if state.Authority != nil {
		return *state.Authority
	}
	return supervisorcontract.RuntimeAuthorityRecord{
		SchemaVersion:   supervisorcontract.ContractVersion,
		OwnerInstanceID: owner,
		State:           supervisorcontract.AuthorityNone,
	}
}

func trustKey(manifest *supervisorcontract.TrustManifest, id supervisorcontract.SupervisorKeyID) (ed25519.PublicKey, bool) {
	if manifest == nil {
		return nil, false
	}
	if manifest.ActiveKey.KeyID == id {
		return append(ed25519.PublicKey(nil), manifest.ActiveKey.PublicKey...), true
	}
	for _, key := range manifest.RetainedKeys {
		if key.KeyID == id {
			return append(ed25519.PublicKey(nil), key.PublicKey...), true
		}
	}
	return nil, false
}

func applyEnvelope(state State, env Envelope) (State, error) {
	state.Sequence, state.LastDigest = env.Sequence, env.RecordDigest
	state.Records = append(state.Records, cloneEnvelope(env))
	switch env.RecordType {
	case RecordRuntimeAuthority:
		var value supervisorcontract.RuntimeAuthorityRecord
		if err := decodeJSON(env.Payload, &value); err != nil {
			return State{}, err
		}
		state.Authority = &value
	case RecordAuthorityTransfer:
		var value supervisorcontract.AuthorityTransfer
		if err := decodeJSON(env.Payload, &value); err != nil {
			return State{}, err
		}
		current := authorityOrNone(state, value.OwnerInstanceID)
		if value.State == supervisorcontract.AuthorityTransferPending {
			current.LastTransferID = value.TransferID
			current.State = supervisorcontract.AuthorityTransferPending
			state.Authority = &current
		} else {
			next, err := supervisorcontract.ApplyAuthorityTransfer(current, value)
			if err != nil {
				return State{}, err
			}
			state.Authority = &next
		}
	case RecordRuntimeSession:
		var value supervisorcontract.RuntimeSession
		if err := decodeJSON(env.Payload, &value); err != nil {
			return State{}, err
		}
		state.Sessions[value.RuntimeSessionID] = value
	case RecordSpawnRegistration:
		var value supervisorcontract.SpawnRegistration
		if err := decodeJSON(env.Payload, &value); err != nil {
			return State{}, err
		}
		state.Registrations[value.RegistrationID] = value
	case RecordProcessIdentity:
		var value supervisorcontract.ProcessIdentity
		if err := decodeJSON(env.Payload, &value); err != nil {
			return State{}, err
		}
		state.ProcessIdentities[value.ProcessInstanceID] = value
	case RecordSignalAuthorization, RecordSignal:
		var value supervisorcontract.SignalRecord
		if err := decodeJSON(env.Payload, &value); err != nil {
			return State{}, err
		}
		state.Signals[value.Authorization.AuthorizationID] = value
	case RecordPhysicalTermination:
		var value supervisorcontract.PhysicalTerminationAttestation
		if err := decodeJSON(env.Payload, &value); err != nil {
			return State{}, err
		}
		state.Evidence[value.EvidenceID] = value
	case RecordCorrelationBinding:
		var value supervisorcontract.CorrelationBinding
		if err := decodeJSON(env.Payload, &value); err != nil {
			return State{}, err
		}
		state.Correlations[value.RegistrationID] = value
	case RecordAcceptance:
		var value supervisorcontract.ProcessTerminationAcceptance
		if err := decodeJSON(env.Payload, &value); err != nil {
			return State{}, err
		}
		state.Acceptances[value.AcceptanceID] = value
	case RecordTrustManifest:
		var value supervisorcontract.TrustManifest
		if err := decodeJSON(env.Payload, &value); err != nil {
			return State{}, err
		}
		state.TrustManifest = &value
	case RecordKeyRotation:
		var value supervisorcontract.KeyRotationRecord
		if err := decodeJSON(env.Payload, &value); err != nil {
			return State{}, err
		}
		if state.TrustManifest != nil {
			manifest := *state.TrustManifest
			manifest.RetainedKeys = append(manifest.RetainedKeys, manifest.ActiveKey)
			manifest.ActiveKey = value.Next
			state.TrustManifest = &manifest
		}
	case RecordKeyRevocation:
		var value supervisorcontract.KeyRevocationRecord
		if err := decodeJSON(env.Payload, &value); err != nil {
			return State{}, err
		}
		if state.TrustManifest != nil {
			manifest := *state.TrustManifest
			if manifest.ActiveKey.KeyID == value.Key.KeyID {
				revokedAt := value.RevokedAt
				manifest.ActiveKey.RevokedAt = &revokedAt
				manifest.Integrity = supervisorcontract.KeyRevoked
			}
			for i := range manifest.RetainedKeys {
				if manifest.RetainedKeys[i].KeyID == value.Key.KeyID {
					revokedAt := value.RevokedAt
					manifest.RetainedKeys[i].RevokedAt = &revokedAt
				}
			}
			state.TrustManifest = &manifest
		}
	case RecordRuntimeCheckpoint:
		var value supervisorcontract.RuntimeCheckpoint
		if err := decodeJSON(env.Payload, &value); err != nil {
			return State{}, err
		}
		state.RuntimeCheckpoints[string(value.RuntimeJournalDigest)] = value
	case RecordSupervisorCheckpoint:
		var value supervisorcontract.SupervisorCheckpoint
		if err := decodeJSON(env.Payload, &value); err != nil {
			return State{}, err
		}
		state.SupervisorCheckpoints[string(value.SupervisorRecordDigest)] = value
	}
	return state, nil
}

func cloneState(value State) State {
	data, err := json.Marshal(value)
	if err != nil {
		return value
	}
	var out State
	if err := json.Unmarshal(data, &out); err != nil {
		return value
	}
	return out
}

func cloneEnvelope(value Envelope) Envelope {
	value.Payload = append([]byte(nil), value.Payload...)
	value.CorrelationRefs = append([]string(nil), value.CorrelationRefs...)
	value.Signature = append([]byte(nil), value.Signature...)
	return value
}

func cloneEvidence(value supervisorcontract.PhysicalTerminationAttestation) supervisorcontract.PhysicalTerminationAttestation {
	value.Signature = append([]byte(nil), value.Signature...)
	value.ScopeObservation.ObservedDescendants = append([]supervisorcontract.ProcessIdentity(nil), value.ScopeObservation.ObservedDescendants...)
	value.Correlation.ExecutionIDs = append([]string(nil), value.Correlation.ExecutionIDs...)
	value.Correlation.LeaseIDs = append([]string(nil), value.Correlation.LeaseIDs...)
	value.Correlation.RequestIDs = append([]string(nil), value.Correlation.RequestIDs...)
	return value
}
