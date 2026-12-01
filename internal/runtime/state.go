package runtime

import "local-ai-runtime/internal/memory"

type State string

const (
	Stopped          State = "STOPPED"
	Starting         State = "STARTING"
	Ready            State = "READY"
	Stopping         State = "STOPPING"
	Failed           State = "FAILED"
	RecoveryRequired State = "RECOVERY_REQUIRED"
)

type Status struct {
	Runtime                string          `json:"runtime"`
	State                  State           `json:"state"`
	ActiveModel            string          `json:"active_model"`
	PID                    int             `json:"pid"`
	PGID                   int             `json:"pgid,omitempty"`
	ProcessInstanceID      string          `json:"process_instance_id,omitempty"`
	ProcessIdentityStatus  string          `json:"process_identity_status,omitempty"`
	OwnershipStatus        string          `json:"ownership_status,omitempty"`
	TerminationStatus      string          `json:"termination_status,omitempty"`
	DescendantStatus       string          `json:"descendant_status,omitempty"`
	RecoveryRequired       bool            `json:"recovery_required,omitempty"`
	RecoveryReason         string          `json:"recovery_reason,omitempty"`
	LifecycleMode          string          `json:"lifecycle_mode,omitempty"`
	SupervisorAvailability string          `json:"supervisor_availability,omitempty"`
	SupervisorID           string          `json:"supervisor_id,omitempty"`
	AuthorityEpoch         uint64          `json:"authority_epoch,omitempty"`
	RegistrationID         string          `json:"registration_id,omitempty"`
	PhysicalEvidenceState  string          `json:"physical_evidence_state,omitempty"`
	AcceptanceState        string          `json:"acceptance_state,omitempty"`
	IntegrityState         string          `json:"integrity_state,omitempty"`
	RecoveryBlockers       []string        `json:"recovery_blockers,omitempty"`
	UptimeSeconds          int64           `json:"uptime_seconds"`
	Memory                 memory.Snapshot `json:"memory"`
}
