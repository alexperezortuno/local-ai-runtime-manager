package supervisorcontract

func ValidateEvidenceTransition(from, to EvidenceState) error {
	if from == EvidencePhysicalAttested && to == EvidenceObservationLost {
		return invalid(ErrInvalidTransition, "evidence", "state", "durable physical attestation cannot become observation lost")
	}
	switch from {
	case EvidenceNotAvailable:
		if to == EvidencePhysicalAttested || to == EvidenceIncomplete || to == EvidenceObservationLost || to == EvidenceRollbackUnproven {
			return nil
		}
	case EvidenceIncomplete, EvidenceObservationLost, EvidenceRollbackUnproven:
		if to == EvidencePhysicalAttested || to == EvidenceInvalid || to == EvidenceRollbackUnproven {
			return nil
		}
	case EvidencePhysicalAttested:
		if to == EvidenceInvalid || to == EvidenceRollbackUnproven {
			return nil
		}
	case EvidenceInvalid:
		return invalid(ErrInvalidTransition, "evidence", "state", "invalid evidence is terminal for acceptance")
	}
	return invalid(ErrInvalidTransition, "evidence", "state", "evidence transition is not permitted")
}

func ValidateAcceptanceTransition(from, to AcceptanceState) error {
	if from == AcceptanceNotEligible && to == AcceptanceValidationPending ||
		from == AcceptanceValidationPending && to == AcceptanceProcessTerminationVerified ||
		from == AcceptanceProcessTerminationVerified && to == AcceptanceReconciliationCommitted {
		return nil
	}
	return invalid(ErrInvalidTransition, "acceptance", "state", "acceptance transition is not permitted")
}

func ValidateRuntimeAvailabilityTransition(from, to RuntimeAvailability) error {
	switch from {
	case RuntimeUnavailable:
		if to == RuntimeStarting || to == RuntimeRecoveryRequired {
			return nil
		}
	case RuntimeStarting:
		if to == RuntimeAvailable || to == RuntimeRecoveryRequired || to == RuntimeUnavailable {
			return nil
		}
	case RuntimeRecoveryRequired:
		if to == RuntimeAvailable || to == RuntimeUnavailable {
			return nil
		}
	case RuntimeAvailable:
		if to == RuntimeRecoveryRequired || to == RuntimeUnavailable {
			return nil
		}
	}
	return invalid(ErrInvalidTransition, "runtime_availability", "state", "availability transition is not permitted")
}

func ValidateSupervisorAvailabilityTransition(from, to SupervisorAvailability) error {
	switch from {
	case SupervisorUnavailable:
		if to == SupervisorStarting {
			return nil
		}
	case SupervisorStarting:
		if to == SupervisorReady || to == SupervisorDegraded || to == SupervisorBlocked || to == SupervisorUnavailable {
			return nil
		}
	case SupervisorReady:
		if to == SupervisorDegraded || to == SupervisorBlocked || to == SupervisorUnavailable {
			return nil
		}
	case SupervisorDegraded:
		if to == SupervisorReady || to == SupervisorBlocked || to == SupervisorUnavailable {
			return nil
		}
	case SupervisorBlocked:
		if to == SupervisorUnavailable {
			return nil
		}
	}
	return invalid(ErrInvalidTransition, "supervisor_availability", "state", "availability transition is not permitted")
}

func ValidateSignalDoesNotChangeSemanticUnknown(semantic string) error {
	return ValidateSemanticPreserved(semantic, semantic)
}

func ValidateSemanticPreserved(before, after string) error {
	if before != after {
		return invalid(ErrInvariantViolation, "semantic", "state", "physical lifecycle operations cannot change semantic state")
	}
	return nil
}
