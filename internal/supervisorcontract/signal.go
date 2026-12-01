package supervisorcontract

import (
	"bytes"
	"strconv"
	"time"
)

func ComputeAuthorizationDigest(auth SignalAuthorization) AuthorizationDigest {
	fields := []string{
		string(auth.AuthorizationID), string(auth.OwnerInstanceID), string(auth.LARMRunID),
		strconv.FormatUint(uint64(auth.AuthorityEpoch), 10), string(auth.RuntimeSessionID), string(auth.RegistrationID),
		string(auth.ProcessInstanceID), strconv.FormatInt(auth.PID, 10), strconv.FormatInt(auth.PGID, 10),
		auth.ProcessStartIdentity, string(auth.Signal), string(auth.Scope),
		auth.IssuedAt.UTC().Format(time.RFC3339Nano), auth.ExpiresAt.UTC().Format(time.RFC3339Nano),
		string(auth.Nonce),
	}
	return AuthorizationDigest(digest("larm/signal-authorization/v1", fields...))
}

func ValidateSignalAuthorization(auth SignalAuthorization, authority RuntimeAuthorityRecord, session RuntimeSession, now time.Time) error {
	if auth.SchemaVersion != ContractVersion {
		return invalid(ErrAuthorizationInvalid, "signal_authorization", "schema_version", "unsupported contract version")
	}
	for field, value := range map[string]string{
		"authorization_id": string(auth.AuthorizationID), "owner_instance_id": string(auth.OwnerInstanceID),
		"larm_run_id": string(auth.LARMRunID), "runtime_session_id": string(auth.RuntimeSessionID),
		"registration_id": string(auth.RegistrationID), "process_instance_id": string(auth.ProcessInstanceID),
	} {
		if err := ValidateIdentity(value, "signal_authorization", field); err != nil {
			return err
		}
	}
	if auth.OwnerInstanceID != authority.OwnerInstanceID || auth.OwnerInstanceID != session.OwnerInstanceID {
		return invalid(ErrOwnerInstanceMismatch, "signal_authorization", "owner_instance_id", "owner does not match authority and session")
	}
	if auth.LARMRunID != session.LARMRunID || auth.RuntimeSessionID != session.RuntimeSessionID {
		return invalid(ErrRunNotAuthorized, "signal_authorization", "session", "authorization is not bound to the active session")
	}
	if session.State != SessionActive || !now.Before(session.ExpiresAt) {
		return invalid(ErrRunNotAuthorized, "signal_authorization", "session", "session is not active at evaluation time")
	}
	if authority.State == AuthorityTransferPending {
		return invalid(ErrTransferPending, "signal_authorization", "authority_state", "transfer pending blocks new physical operations")
	}
	if authority.State != AuthorityActive {
		return invalid(ErrAuthorityFenced, "signal_authorization", "authority_state", "authority is not active")
	}
	if auth.AuthorityEpoch < authority.AuthorityEpoch {
		return invalid(ErrAuthorityFenced, "signal_authorization", "authority_epoch", "authorization belongs to a fenced epoch")
	}
	if auth.AuthorityEpoch > authority.AuthorityEpoch {
		return invalid(ErrAuthorityUnknown, "signal_authorization", "authority_epoch", "future epoch is unknown")
	}
	if err := ValidateNonce(auth.Nonce, "signal_authorization", "nonce"); err != nil {
		return err
	}
	if auth.PID <= 0 || auth.PGID <= 0 || auth.ProcessStartIdentity == "" {
		return invalid(ErrIdentityMismatch, "signal_authorization", "process_identity", "PID/PGID alone are insufficient; start identity is required")
	}
	if auth.IssuedAt.IsZero() || auth.ExpiresAt.IsZero() || !auth.ExpiresAt.After(auth.IssuedAt) {
		return invalid(ErrAuthorizationInvalid, "signal_authorization", "expiry", "authorization requires ordered issue and expiry timestamps")
	}
	if !now.Before(auth.ExpiresAt) {
		return invalid(ErrAuthorizationExpired, "signal_authorization", "expires_at", "authorization has expired at evaluation time")
	}
	if auth.Signal != SignalSIGTERM && auth.Signal != SignalSIGKILL {
		return invalid(ErrSignalNotAllowed, "signal_authorization", "signal", "signal is not in the initial allowlist")
	}
	if auth.Scope != SignalLeader && auth.Scope != SignalGroup {
		return invalid(ErrSignalNotAllowed, "signal_authorization", "scope", "signal scope is not allowed")
	}
	expected := ComputeAuthorizationDigest(auth)
	if auth.AuthorizationDigest != expected {
		return invalid(ErrDigestMismatch, "signal_authorization", "authorization_digest", "digest does not match authorization fields")
	}
	return nil
}

func ValidateAuthorizationDuplicate(auth SignalAuthorization, records map[AuthorizationID]SignalRecord) error {
	previous, ok := records[auth.AuthorizationID]
	if !ok {
		return nil
	}
	if previous.Authorization.AuthorizationDigest != auth.AuthorizationDigest {
		return invalid(ErrAuthorizationConflict, "signal_authorization", "authorization_id", "same authorization ID has a different digest")
	}
	return invalid(ErrSignalAlreadyConsumed, "signal_authorization", "authorization_id", "authorization already has a durable record")
}

func ValidateSignalTransition(from, to SignalState) error {
	if from == SignalAuthorized && to == SignalAttempted ||
		from == SignalAttempted && (to == SignalResult || to == SignalCommitUnknown) {
		return nil
	}
	return invalid(ErrInvalidTransition, "signal", "state", "signal transition is not permitted")
}

func ValidateSignalRecord(record SignalRecord, now time.Time) error {
	if err := ValidateSignalTransitionOrInitial(record.State); err != nil {
		return err
	}
	switch record.State {
	case SignalAuthorized:
		if !record.AttemptedAt.IsZero() || !record.ResultAt.IsZero() || record.Syscall.Attempted {
			return invalid(ErrInvariantViolation, "signal_record", "state", "authorized record cannot contain physical attempt data")
		}
	case SignalAttempted:
		if record.AttemptedAt.IsZero() || !record.ResultAt.IsZero() || record.Syscall.Attempted {
			return invalid(ErrInvariantViolation, "signal_record", "attempted_at", "attempted state requires durable attempt intent and no result")
		}
	case SignalResult:
		if record.AttemptedAt.IsZero() || record.ResultAt.IsZero() || !record.Syscall.Attempted {
			return invalid(ErrInvariantViolation, "signal_record", "syscall", "result requires an attempted syscall and result timestamp")
		}
	case SignalCommitUnknown:
		if record.AttemptedAt.IsZero() {
			return invalid(ErrInvariantViolation, "signal_record", "attempted_at", "unknown commit requires an attempted intent")
		}
	default:
		return invalid(ErrInvalidFormat, "signal_record", "state", "unknown signal state")
	}
	if !now.IsZero() && record.State == SignalAuthorized && !now.Before(record.Authorization.ExpiresAt) {
		return invalid(ErrAuthorizationExpired, "signal_record", "authorization", "authorization expired before attempt")
	}
	return nil
}

func ValidateSignalRecordTransition(from, to SignalRecord) error {
	if from.Authorization.AuthorizationID != to.Authorization.AuthorizationID ||
		from.Authorization.AuthorizationDigest != to.Authorization.AuthorizationDigest {
		return invalid(ErrAuthorizationConflict, "signal_record", "authorization", "record identity cannot change")
	}
	if err := ValidateSignalTransition(from.State, to.State); err != nil {
		return err
	}
	if from.State == SignalAttempted && to.State == SignalResult && !to.Syscall.Attempted {
		return invalid(ErrInvariantViolation, "signal_record", "syscall", "result must retain physical-attempt marker")
	}
	return nil
}

func ValidateSignalExecution(auth SignalAuthorization, record SignalRecord, authority RuntimeAuthorityRecord, session RuntimeSession, now time.Time) error {
	if err := ValidateSignalAuthorization(auth, authority, session, now); err != nil {
		return err
	}
	if record.State == SignalCommitUnknown {
		return invalid(ErrSignalRetryUnknown, "signal", "state", "uncertain signal commits cannot be retried automatically")
	}
	if record.State != SignalAuthorized {
		return invalid(ErrSignalAlreadyConsumed, "signal", "state", "authorization is not pending physical execution")
	}
	if !bytes.Equal(record.Authorization.Nonce, auth.Nonce) {
		return invalid(ErrAuthorizationConflict, "signal", "nonce", "authorization nonce differs")
	}
	return nil
}

func ValidateSignalRetryAfterUnknown(auth SignalAuthorization, previous SignalRecord, authority RuntimeAuthorityRecord, session RuntimeSession, now time.Time) error {
	if previous.State != SignalCommitUnknown {
		return invalid(ErrInvalidState, "signal", "previous_state", "retry rule applies only to uncertain commits")
	}
	if auth.AuthorizationID == previous.Authorization.AuthorizationID || auth.AuthorizationDigest == previous.Authorization.AuthorizationDigest {
		return invalid(ErrSignalRetryUnknown, "signal", "authorization", "uncertain authorization cannot be reused")
	}
	return ValidateSignalAuthorization(auth, authority, session, now)
}

func ValidateSignalRecordState(state SignalState) error {
	return ValidateSignalTransitionOrInitial(state)
}

func ValidateSignalTransitionOrInitial(state SignalState) error {
	switch state {
	case SignalAuthorized, SignalAttempted, SignalResult, SignalCommitUnknown:
		return nil
	default:
		return invalid(ErrInvalidFormat, "signal", "state", "unknown signal state")
	}
}
