package supervisorcontract

func ValidateSpawnRegistration(registration SpawnRegistration) error {
	if registration.SchemaVersion != ContractVersion {
		return invalid(ErrInvalidFormat, "registration", "schema_version", "unsupported registration schema")
	}
	for _, identity := range []struct {
		field string
		value string
	}{
		{"registration_id", string(registration.RegistrationID)},
		{"owner_instance_id", string(registration.OwnerInstanceID)},
		{"larm_run_id", string(registration.LARMRunID)},
		{"supervisor_id", string(registration.SupervisorID)},
		{"supervisor_instance_id", string(registration.SupervisorInstanceID)},
		{"process_instance_id", string(registration.ProcessInstanceID)},
	} {
		if err := ValidateIdentity(identity.value, "registration", identity.field); err != nil {
			return err
		}
	}
	if registration.OwnerInstanceID == OwnerInstanceID(string(registration.LARMRunID)) ||
		registration.ProcessInstanceID == ProcessInstanceID(string(registration.RegistrationID)) {
		return invalid(ErrInvariantViolation, "registration", "domains", "historical identities must not be reused across domains")
	}
	if err := ValidateFingerprint(string(registration.SpawnSpecDigest), "registration", "spawn_spec_digest"); err != nil {
		return err
	}
	switch registration.State {
	case RegistrationRegistering, RegistrationRegistered, RegistrationSpawnAttempted,
		RegistrationSpawned, RegistrationCommitUnknown:
		return nil
	case RegistrationAbsent:
		return invalid(ErrInvalidState, "registration", "state", "an absent registration cannot contain registration identity")
	default:
		return invalid(ErrInvalidState, "registration", "state", "unknown registration state")
	}
}

func ValidateRegistrationTransition(from, to RegistrationState) error {
	if from == RegistrationAbsent && to == RegistrationRegistering ||
		from == RegistrationRegistering && to == RegistrationRegistered ||
		from == RegistrationRegistered && to == RegistrationSpawnAttempted ||
		from == RegistrationSpawnAttempted && (to == RegistrationSpawned || to == RegistrationCommitUnknown) {
		return nil
	}
	return invalid(ErrInvalidTransition, "registration", "state", "registration transition is not permitted")
}
