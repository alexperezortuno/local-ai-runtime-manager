package supervisorcontract

import (
	"crypto/rand"
	"encoding/hex"
	"regexp"
)

var uuidV4Pattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func NewUUIDv4() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return hex.EncodeToString(b[0:4]) + "-" + hex.EncodeToString(b[4:6]) + "-" +
		hex.EncodeToString(b[6:8]) + "-" + hex.EncodeToString(b[8:10]) + "-" +
		hex.EncodeToString(b[10:16]), nil
}

func ValidateIdentity(value string, entity, field string) error {
	if !uuidV4Pattern.MatchString(value) {
		return invalid(ErrInvalidIdentity, entity, field, "must be a canonical UUIDv4")
	}
	return nil
}

func ValidateNonce(nonce []byte, entity, field string) error {
	if len(nonce) != 32 {
		return invalid(ErrInvalidFormat, entity, field, "must contain 32 bytes")
	}
	return nil
}

func ValidateIDDomains(owner OwnerInstanceID, run LARMRunID, process ProcessInstanceID, supervisor SupervisorID, registration RegistrationID) error {
	for field, value := range map[string]string{
		"owner_instance_id": string(owner), "larm_run_id": string(run),
		"process_instance_id": string(process), "supervisor_id": string(supervisor),
		"registration_id": string(registration),
	} {
		if err := ValidateIdentity(value, "identity", field); err != nil {
			return err
		}
	}
	if owner == OwnerInstanceID(string(run)) || owner == OwnerInstanceID(string(process)) ||
		run == LARMRunID(string(process)) {
		return invalid(ErrInvariantViolation, "identity", "domains", "owner, run, and process identities must be distinct")
	}
	return nil
}

func ValidateEpochIncrement(previous, next AuthorityEpoch) error {
	if next == 0 || next <= previous {
		return invalid(ErrAuthorityEpochInvalid, "authority", "authority_epoch", "epoch must increase and cannot be zero")
	}
	if previous == ^AuthorityEpoch(0) {
		return invalid(ErrAuthorityEpochInvalid, "authority", "authority_epoch", "epoch overflow")
	}
	return nil
}

func ValidateSequenceIncrement(previous, next SupervisorSequence) error {
	if previous == ^SupervisorSequence(0) || next != previous+1 {
		return invalid(ErrSequenceInvalid, "sequence", "supervisor_sequence", "sequence must increment exactly once")
	}
	return nil
}
