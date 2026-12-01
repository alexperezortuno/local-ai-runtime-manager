package supervisorcontract

import (
	"bytes"
	"time"
)

func ValidateAuthorityRecord(record RuntimeAuthorityRecord) error {
	if record.SchemaVersion != ContractVersion {
		return invalid(ErrIPCIncompatible, "authority", "schema_version", "unsupported contract version")
	}
	if err := ValidateIdentity(string(record.OwnerInstanceID), "authority", "owner_instance_id"); err != nil {
		return err
	}
	if record.AuthorityEpoch == 0 && record.State != AuthorityNone {
		return invalid(ErrAuthorityEpochInvalid, "authority", "authority_epoch", "non-NONE authority requires a non-zero epoch")
	}
	switch record.State {
	case AuthorityNone:
		if record.ActiveLARMRunID != "" || record.ActiveRuntimeSessionID != "" {
			return invalid(ErrInvariantViolation, "authority", "active_session", "NONE cannot have an active runtime")
		}
	case AuthorityActive:
		if err := ValidateIdentity(string(record.ActiveLARMRunID), "authority", "active_larm_run_id"); err != nil {
			return err
		}
		if err := ValidateIdentity(string(record.ActiveRuntimeSessionID), "authority", "active_runtime_session_id"); err != nil {
			return err
		}
	case AuthorityTransferPending:
		if record.LastTransferID == "" {
			return invalid(ErrTransferPending, "authority", "last_transfer_id", "pending transfer requires a transfer reference")
		}
	case AuthorityRevoked, AuthorityBlocked:
		// Revocation/blocking may intentionally retain historical references.
	default:
		return invalid(ErrInvalidFormat, "authority", "state", "unknown authority state")
	}
	return nil
}

func ValidateAuthorityTransfer(transfer AuthorityTransfer, current RuntimeAuthorityRecord) error {
	if transfer.SchemaVersion != ContractVersion {
		return invalid(ErrIPCIncompatible, "authority_transfer", "schema_version", "unsupported contract version")
	}
	for field, value := range map[string]string{
		"transfer_id": string(transfer.TransferID), "owner_instance_id": string(transfer.OwnerInstanceID),
		"new_larm_run_id": string(transfer.NewLARMRunID), "runtime_session_id": string(transfer.RuntimeSessionID),
	} {
		if err := ValidateIdentity(value, "authority_transfer", field); err != nil {
			return err
		}
	}
	if transfer.OwnerInstanceID != current.OwnerInstanceID {
		return invalid(ErrOwnerInstanceMismatch, "authority_transfer", "owner_instance_id", "transfer owner differs from durable authority owner")
	}
	if current.State == AuthorityBlocked {
		return invalid(ErrTransferBlocked, "authority_transfer", "state", "blocked authority cannot transfer")
	}
	if transfer.NewLARMRunID == current.ActiveLARMRunID || transfer.NewLARMRunID == LARMRunID(string(current.OwnerInstanceID)) {
		return invalid(ErrAuthorityConflict, "authority_transfer", "new_larm_run_id", "run identity is already in use")
	}
	if transfer.PreviousAuthorityEpoch != current.AuthorityEpoch {
		return invalid(ErrAuthorityFenced, "authority_transfer", "previous_authority_epoch", "transfer does not name the current epoch")
	}
	if err := ValidateEpochIncrement(current.AuthorityEpoch, transfer.NewAuthorityEpoch); err != nil {
		return err
	}
	if current.ActiveLARMRunID != "" && transfer.PreviousLARMRunID != current.ActiveLARMRunID {
		return invalid(ErrAuthorityFenced, "authority_transfer", "previous_larm_run_id", "previous run differs from active run")
	}
	if err := ValidateNonce(transfer.TransferNonce, "authority_transfer", "transfer_nonce"); err != nil {
		return err
	}
	if err := ValidateFingerprint(string(transfer.HistoricalRecordSetDigest), "authority_transfer", "historical_record_set_digest"); err != nil {
		return err
	}
	return nil
}

// ApplyAuthorityTransfer models the single durable commit. It does not lock,
// persist, communicate, or adopt a backend.
func ApplyAuthorityTransfer(current RuntimeAuthorityRecord, transfer AuthorityTransfer) (RuntimeAuthorityRecord, error) {
	if err := ValidateAuthorityTransfer(transfer, current); err != nil {
		return RuntimeAuthorityRecord{}, err
	}
	next := current
	next.ActiveLARMRunID = transfer.NewLARMRunID
	next.ActiveRuntimeSessionID = transfer.RuntimeSessionID
	next.PreviousLARMRunID = current.ActiveLARMRunID
	next.AuthorityEpoch = transfer.NewAuthorityEpoch
	next.State = AuthorityActive
	next.LastTransferID = transfer.TransferID
	return next, nil
}

func ValidateRuntimeSession(session RuntimeSession, now time.Time) error {
	if session.SchemaVersion != ContractVersion {
		return invalid(ErrIPCIncompatible, "runtime_session", "schema_version", "unsupported contract version")
	}
	for field, value := range map[string]string{
		"runtime_session_id": string(session.RuntimeSessionID), "owner_instance_id": string(session.OwnerInstanceID),
		"larm_run_id": string(session.LARMRunID),
	} {
		if err := ValidateIdentity(value, "runtime_session", field); err != nil {
			return err
		}
	}
	if err := ValidateNonce(session.SessionNonce, "runtime_session", "session_nonce"); err != nil {
		return err
	}
	if session.ProtocolVersion == "" || session.CreatedAt.IsZero() || session.ExpiresAt.IsZero() || !session.ExpiresAt.After(session.CreatedAt) {
		return invalid(ErrInvalidFormat, "runtime_session", "timestamps", "protocol and ordered timestamps are required")
	}
	if !now.IsZero() && !now.Before(session.ExpiresAt) && session.State == SessionActive {
		return invalid(ErrAuthorizationExpired, "runtime_session", "expires_at", "active session is expired at evaluation time")
	}
	switch session.State {
	case SessionStarting, SessionActive, SessionRevoked, SessionExpired:
	default:
		return invalid(ErrInvalidFormat, "runtime_session", "state", "unknown session state")
	}
	return nil
}

func ValidateProtocolEnvelope(envelope ProtocolEnvelope, session RuntimeSession) error {
	if envelope.SchemaVersion != ContractVersion || envelope.ProtocolVersion != session.ProtocolVersion {
		return invalid(ErrIPCIncompatible, "protocol_envelope", "protocol_version", "session and envelope versions differ")
	}
	if err := ValidateIdentity(string(envelope.IPCRequestID), "protocol_envelope", "ipc_request_id"); err != nil {
		return err
	}
	if envelope.OwnerInstanceID != session.OwnerInstanceID || envelope.LARMRunID != session.LARMRunID || envelope.RuntimeSessionID != session.RuntimeSessionID {
		return invalid(ErrIPCUnauthorized, "protocol_envelope", "identity", "envelope does not belong to session")
	}
	if !bytes.Equal(envelope.SessionNonce, session.SessionNonce) {
		return invalid(ErrSessionReplay, "protocol_envelope", "session_nonce", "session nonce differs")
	}
	if envelope.Operation == "" {
		return invalid(ErrInvalidFormat, "protocol_envelope", "operation", "operation is required")
	}
	return ValidateFingerprint(string(envelope.BodyDigest), "protocol_envelope", "body_digest")
}

func ValidateAuthorityForSession(record RuntimeAuthorityRecord, session RuntimeSession) error {
	if record.State == AuthorityTransferPending {
		return invalid(ErrTransferPending, "authority", "state", "new physical operations are blocked during transfer")
	}
	if record.State == AuthorityRevoked || record.State == AuthorityBlocked {
		return invalid(ErrAuthorityFenced, "authority", "state", "authority is not active")
	}
	if record.State != AuthorityActive || record.ActiveLARMRunID != session.LARMRunID ||
		record.ActiveRuntimeSessionID != session.RuntimeSessionID {
		return invalid(ErrRunNotAuthorized, "authority", "session", "session is not the active authority")
	}
	return nil
}
