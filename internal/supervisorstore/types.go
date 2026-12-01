package supervisorstore

import (
	"encoding/json"
	"time"

	"local-ai-runtime/internal/supervisorcontract"
)

const (
	EnvelopeVersion        = "1"
	JournalMagic           = "LARMSTORE2\n"
	DefaultMaxRecordBytes  = 16 << 20
	DefaultMaxPayloadBytes = 8 << 20
)

type RecordType string

const (
	RecordSupervisorIdentity   RecordType = "SUPERVISOR_IDENTITY"
	RecordSupervisorInstance   RecordType = "SUPERVISOR_INSTANCE"
	RecordRuntimeAuthority     RecordType = "RUNTIME_AUTHORITY"
	RecordAuthorityTransfer    RecordType = "AUTHORITY_TRANSFER"
	RecordRuntimeSession       RecordType = "RUNTIME_SESSION"
	RecordSpawnRegistration    RecordType = "SPAWN_REGISTRATION"
	RecordSpawnMetadata        RecordType = "SPAWN_METADATA"
	RecordProcessIdentity      RecordType = "PROCESS_IDENTITY"
	RecordSignalAuthorization  RecordType = "SIGNAL_AUTHORIZATION"
	RecordSignal               RecordType = "SIGNAL"
	RecordSyscallResult        RecordType = "SYSCALL_RESULT"
	RecordPhysicalTermination  RecordType = "PHYSICAL_TERMINATION_ATTESTED"
	RecordWaitResult           RecordType = "WAIT_RESULT"
	RecordCorrelationBinding   RecordType = "CORRELATION_BINDING"
	RecordAcceptance           RecordType = "ACCEPTANCE"
	RecordTrustManifest        RecordType = "TRUST_MANIFEST"
	RecordKeyRotation          RecordType = "KEY_ROTATION"
	RecordKeyRevocation        RecordType = "KEY_REVOCATION"
	RecordRuntimeCheckpoint    RecordType = "RUNTIME_CHECKPOINT"
	RecordSupervisorCheckpoint RecordType = "SUPERVISOR_CHECKPOINT"
	RecordAcknowledgement      RecordType = "ACKNOWLEDGEMENT"
	RecordConfirmation         RecordType = "CONFIRMATION"
)

type StoreStatus string

const (
	StatusNew          StoreStatus = "NEW"
	StatusValid        StoreStatus = "VALID"
	StatusCorrupt      StoreStatus = "CORRUPT"
	StatusIncompatible StoreStatus = "INCOMPATIBLE"
	StatusLocked       StoreStatus = "LOCKED"
	StatusUncertain    StoreStatus = "COMMIT_UNKNOWN"
	StatusClosed       StoreStatus = "CLOSED"
)

type StoreManifest struct {
	SchemaVersion   string                                `json:"schema_version"`
	EnvelopeVersion string                                `json:"envelope_version"`
	StoreID         string                                `json:"store_id"`
	SupervisorID    supervisorcontract.SupervisorID       `json:"supervisor_id"`
	StoreGeneration uint64                                `json:"store_generation"`
	InitialSequence supervisorcontract.SupervisorSequence `json:"initial_sequence"`
	Journal         string                                `json:"journal"`
}

type SupervisorIdentity struct {
	SchemaVersion         string                          `json:"schema_version"`
	SupervisorID          supervisorcontract.SupervisorID `json:"supervisor_id"`
	StableIdentityVersion string                          `json:"stable_identity_version"`
}

type SupervisorInstance struct {
	SchemaVersion        string                                  `json:"schema_version"`
	SupervisorID         supervisorcontract.SupervisorID         `json:"supervisor_id"`
	SupervisorInstanceID supervisorcontract.SupervisorInstanceID `json:"supervisor_instance_id"`
}

type Acknowledgement struct {
	SchemaVersion      string `json:"schema_version"`
	AcknowledgementID  string `json:"acknowledgement_id"`
	ReferencedRecordID string `json:"referenced_record_id"`
	ReferencedDigest   string `json:"referenced_digest"`
	Consumer           string `json:"consumer"`
	State              string `json:"state"`
}

type Confirmation struct {
	SchemaVersion    string `json:"schema_version"`
	ConfirmationID   string `json:"confirmation_id"`
	ReferencedID     string `json:"referenced_id"`
	ReferencedDigest string `json:"referenced_digest"`
	Kind             string `json:"kind"`
}

// Envelope is the durable, versioned frame payload. Payload is a canonical
// JSON representation of one contract value; it is never interpreted as an
// executable command.
type Envelope struct {
	SchemaVersion   string                                `json:"schema_version"`
	RecordType      RecordType                            `json:"record_type"`
	RecordID        string                                `json:"record_id"`
	StoreID         string                                `json:"store_id"`
	SupervisorID    supervisorcontract.SupervisorID       `json:"supervisor_id"`
	Sequence        supervisorcontract.SupervisorSequence `json:"sequence"`
	PreviousDigest  string                                `json:"previous_digest,omitempty"`
	Payload         json.RawMessage                       `json:"payload"`
	PayloadDigest   string                                `json:"payload_digest"`
	RecordDigest    string                                `json:"record_digest"`
	Timestamp       time.Time                             `json:"timestamp"`
	CorrelationRefs []string                              `json:"correlation_refs,omitempty"`
	KeyID           supervisorcontract.SupervisorKeyID    `json:"key_id,omitempty"`
	Signature       []byte                                `json:"signature,omitempty"`
}

type RecordInput struct {
	RecordType      RecordType
	RecordID        string
	Payload         any
	Timestamp       time.Time
	CorrelationRefs []string
	KeyID           supervisorcontract.SupervisorKeyID
	Signature       []byte
}

type CommitResult struct {
	Envelope Envelope
	Replayed bool
}

type State struct {
	StoreID               string
	SupervisorID          supervisorcontract.SupervisorID
	Sequence              supervisorcontract.SupervisorSequence
	LastDigest            string
	Integrity             supervisorcontract.IntegrityState
	Authority             *supervisorcontract.RuntimeAuthorityRecord
	Sessions              map[supervisorcontract.RuntimeSessionID]supervisorcontract.RuntimeSession
	Registrations         map[supervisorcontract.RegistrationID]supervisorcontract.SpawnRegistration
	ProcessIdentities     map[supervisorcontract.ProcessInstanceID]supervisorcontract.ProcessIdentity
	Signals               map[supervisorcontract.AuthorizationID]supervisorcontract.SignalRecord
	Evidence              map[string]supervisorcontract.PhysicalTerminationAttestation
	Correlations          map[supervisorcontract.RegistrationID]supervisorcontract.CorrelationBinding
	Acceptances           map[string]supervisorcontract.ProcessTerminationAcceptance
	TrustManifest         *supervisorcontract.TrustManifest
	RuntimeCheckpoints    map[string]supervisorcontract.RuntimeCheckpoint
	SupervisorCheckpoints map[string]supervisorcontract.SupervisorCheckpoint
	Records               []Envelope
}

type Checkpoints struct {
	Runtime    []supervisorcontract.RuntimeCheckpoint
	Supervisor []supervisorcontract.SupervisorCheckpoint
}

type RecordQuery struct {
	RecordType     RecordType
	RecordID       string
	CorrelationRef string
	Limit          int
}

type CheckpointComparison struct {
	Integrity supervisorcontract.IntegrityState
	Current   bool
	Reason    string
}

type TestFaults struct {
	BeforeOpen       func() error
	BeforeLock       func() error
	BeforeWrite      func() error
	PartialWrite     int
	AfterWrite       func() error
	BeforeSync       func() error
	AfterSync        func() error
	BeforePublish    func() error
	BeforeRead       func() error
	BeforeInitialize func() error
}

type Options struct {
	MaxRecordBytes  int
	MaxPayloadBytes int
	Faults          *TestFaults
}

type EvidenceStore interface {
	Status() StoreStatus
	Manifest() StoreManifest
	State() (State, error)
	Commit(RecordInput) (CommitResult, error)
	Records(RecordQuery) ([]Envelope, error)
	Evidence(string) (supervisorcontract.PhysicalTerminationAttestation, error)
	Checkpoints() (Checkpoints, error)
	Replay() (State, error)
	Close() error
}
