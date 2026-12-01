package supervisorcontract

import "fmt"

// ErrorCode is stable contract vocabulary. Values are deliberately safe to
// expose: validators never include argv, environment values, or credentials.
type ErrorCode string

const (
	ErrStoreAlreadyOwned         ErrorCode = "STORE_ALREADY_OWNED"
	ErrOwnerInstanceMismatch     ErrorCode = "OWNER_INSTANCE_MISMATCH"
	ErrRunNotAuthorized          ErrorCode = "RUN_NOT_AUTHORIZED"
	ErrAuthorityEpochInvalid     ErrorCode = "AUTHORITY_EPOCH_INVALID"
	ErrAuthorityFenced           ErrorCode = "AUTHORITY_FENCED"
	ErrAuthorityUnknown          ErrorCode = "AUTHORITY_UNKNOWN"
	ErrAuthorityConflict         ErrorCode = "AUTHORITY_CONFLICT"
	ErrTransferPending           ErrorCode = "TRANSFER_PENDING"
	ErrTransferBlocked           ErrorCode = "TRANSFER_BLOCKED"
	ErrHistoricalRecordNotFound  ErrorCode = "HISTORICAL_RECORD_NOT_FOUND"
	ErrSessionReplay             ErrorCode = "SESSION_REPLAY"
	ErrIPCUnauthorized           ErrorCode = "IPC_UNAUTHORIZED"
	ErrIPCIncompatible           ErrorCode = "IPC_INCOMPATIBLE"
	ErrSpawnPolicyRejected       ErrorCode = "SPAWN_POLICY_REJECTED"
	ErrExecutableChanged         ErrorCode = "EXECUTABLE_CHANGED"
	ErrExecutableRaceUnmitigated ErrorCode = "EXECUTABLE_RACE_UNMITIGATED"
	ErrArgumentPolicyRejected    ErrorCode = "ARGUMENT_POLICY_REJECTED"
	ErrEnvironmentPolicyRejected ErrorCode = "ENVIRONMENT_POLICY_REJECTED"
	ErrScopeUnsupported          ErrorCode = "SCOPE_UNSUPPORTED"
	ErrNoDescendantsUnverified   ErrorCode = "NO_DESCENDANTS_UNVERIFIED"
	ErrSignalNotAllowed          ErrorCode = "SIGNAL_NOT_ALLOWED"
	ErrAuthorizationInvalid      ErrorCode = "AUTHORIZATION_INVALID"
	ErrAuthorizationExpired      ErrorCode = "AUTHORIZATION_EXPIRED"
	ErrAuthorizationConflict     ErrorCode = "AUTHORIZATION_CONFLICT"
	ErrSignalAlreadyConsumed     ErrorCode = "SIGNAL_ALREADY_CONSUMED"
	ErrSignalCommitUnknown       ErrorCode = "SIGNAL_COMMIT_UNKNOWN"
	ErrSignalRetryUnknown        ErrorCode = "SIGNAL_RETRY_UNKNOWN"
	ErrIdentityMismatch          ErrorCode = "IDENTITY_MISMATCH"
	ErrPIDReused                 ErrorCode = "PID_REUSED"
	ErrPGIDReused                ErrorCode = "PGID_REUSED"
	ErrTOCTOUOrOSError           ErrorCode = "TOCTOU_OR_OS_ERROR"
	ErrWaitUnavailable           ErrorCode = "WAIT_UNAVAILABLE"
	ErrIncompleteScope           ErrorCode = "INCOMPLETE_SCOPE"
	ErrEscapedScope              ErrorCode = "ESCAPED_SCOPE"
	ErrEvidenceInvalid           ErrorCode = "EVIDENCE_INVALID"
	ErrEvidenceRequired          ErrorCode = "EVIDENCE_REQUIRED"
	ErrEvidenceMismatch          ErrorCode = "EVIDENCE_MISMATCH"
	ErrKeyRevoked                ErrorCode = "KEY_REVOKED"
	ErrTrustCompromised          ErrorCode = "TRUST_COMPROMISED"
	ErrRollbackKnown             ErrorCode = "ROLLBACK_KNOWN"
	ErrRollbackNotDemonstrable   ErrorCode = "ROLLBACK_NOT_DEMONSTRABLE"
	ErrCheckpointUnavailable     ErrorCode = "CHECKPOINT_UNAVAILABLE"
	ErrStoreDurabilityUnknown    ErrorCode = "STORE_DURABILITY_UNKNOWN"
	ErrCorrelationConflict       ErrorCode = "CORRELATION_CONFLICT"
	ErrRecoveryRequired          ErrorCode = "RECOVERY_REQUIRED"
	ErrUnsupported               ErrorCode = "UNSUPPORTED"
	ErrInvalidIdentity           ErrorCode = "INVALID_IDENTITY"
	ErrInvalidFormat             ErrorCode = "INVALID_FORMAT"
	ErrInvalidTransition         ErrorCode = "INVALID_TRANSITION"
	ErrInvalidState              ErrorCode = "INVALID_STATE"
	ErrInvariantViolation        ErrorCode = "INVARIANT_VIOLATION"
	ErrDigestMismatch            ErrorCode = "DIGEST_MISMATCH"
	ErrSignatureInvalid          ErrorCode = "SIGNATURE_INVALID"
	ErrSequenceInvalid           ErrorCode = "SEQUENCE_INVALID"
)

type ValidationError struct {
	Code   ErrorCode
	Entity string
	Field  string
	Detail string
}

func (e *ValidationError) Error() string {
	if e.Field == "" {
		return fmt.Sprintf("%s %s: %s", e.Entity, e.Code, e.Detail)
	}
	return fmt.Sprintf("%s %s (%s): %s", e.Entity, e.Code, e.Field, e.Detail)
}

func invalid(code ErrorCode, entity, field, detail string) error {
	return &ValidationError{Code: code, Entity: entity, Field: field, Detail: detail}
}
