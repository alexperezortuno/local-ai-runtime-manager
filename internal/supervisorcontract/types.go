package supervisorcontract

import "time"

const (
	ContractVersion  = "1"
	SpawnSpecVersion = "1"
)

// IDs are distinct types so a PID, inference RequestID, or another domain
// value cannot accidentally be used as authority.
type OwnerInstanceID string
type LARMRunID string
type ProcessInstanceID string
type SupervisorID string
type SupervisorInstanceID string
type RegistrationID string
type RuntimeSessionID string
type AuthorizationID string
type TransferID string
type InferenceRequestID string
type IPCRequestID string
type SupervisorKeyID string
type KeyGeneration uint64
type AuthorityEpoch uint64
type SupervisorSequence uint64

type Fingerprint string
type ModelFingerprint Fingerprint
type ConfigFingerprint Fingerprint
type ExecutableDigest Fingerprint
type SpawnSpecDigest Fingerprint
type AuthorizationDigest Fingerprint
type EvidenceDigest Fingerprint
type CheckpointDigest Fingerprint

type AuthorityState string

const (
	AuthorityNone            AuthorityState = "NONE"
	AuthorityActive          AuthorityState = "ACTIVE"
	AuthorityTransferPending AuthorityState = "TRANSFER_PENDING"
	AuthorityRevoked         AuthorityState = "REVOKED"
	AuthorityBlocked         AuthorityState = "BLOCKED"
)

type SessionState string

const (
	SessionStarting SessionState = "STARTING"
	SessionActive   SessionState = "ACTIVE"
	SessionRevoked  SessionState = "REVOKED"
	SessionExpired  SessionState = "EXPIRED"
)

type RuntimeAuthorityRecord struct {
	SchemaVersion          string
	OwnerInstanceID        OwnerInstanceID
	ActiveLARMRunID        LARMRunID
	ActiveRuntimeSessionID RuntimeSessionID
	AuthorityEpoch         AuthorityEpoch
	State                  AuthorityState
	PreviousLARMRunID      LARMRunID
	PreviousSessionDigest  CheckpointDigest
	LastTransferID         TransferID
	LastCommittedSequence  SupervisorSequence
}

type AuthorityTransfer struct {
	SchemaVersion             string
	TransferID                TransferID
	OwnerInstanceID           OwnerInstanceID
	NewLARMRunID              LARMRunID
	PreviousLARMRunID         LARMRunID
	PreviousAuthorityEpoch    AuthorityEpoch
	NewAuthorityEpoch         AuthorityEpoch
	RuntimeSessionID          RuntimeSessionID
	TransferNonce             []byte
	HistoricalRecordSetDigest CheckpointDigest
	State                     AuthorityState
}

type RuntimeSession struct {
	SchemaVersion    string
	RuntimeSessionID RuntimeSessionID
	OwnerInstanceID  OwnerInstanceID
	LARMRunID        LARMRunID
	SessionNonce     []byte
	ProtocolVersion  string
	State            SessionState
	CreatedAt        time.Time
	ExpiresAt        time.Time
}

type ProtocolEnvelope struct {
	SchemaVersion    string
	ProtocolVersion  string
	IPCRequestID     IPCRequestID
	OwnerInstanceID  OwnerInstanceID
	LARMRunID        LARMRunID
	RuntimeSessionID RuntimeSessionID
	SessionNonce     []byte
	Operation        string
	BodyDigest       CheckpointDigest
}

type ScopeMode string

const (
	ScopeLeaderOnly ScopeMode = "LEADER_ONLY"
	ScopeObserved   ScopeMode = "OBSERVED"
	ScopeConfined   ScopeMode = "CONFINED"
)

const (
	LEADER_ONLY ScopeMode = ScopeLeaderOnly
	OBSERVED    ScopeMode = ScopeObserved
	CONFINED    ScopeMode = ScopeConfined
)

type ScopeClosure string

const (
	LeaderWaitVerified  ScopeClosure = "LEADER_WAIT_VERIFIED"
	ObservedScopeClosed ScopeClosure = "OBSERVED_SCOPE_CLOSED"
	ConfinedScopeClosed ScopeClosure = "CONFINED_SCOPE_CLOSED"
	IncompleteScope     ScopeClosure = "INCOMPLETE_SCOPE"
	EscapedScope        ScopeClosure = "ESCAPED_SCOPE"
	ScopeUnsupported    ScopeClosure = "UNSUPPORTED"
)

const (
	LEADER_WAIT_VERIFIED  ScopeClosure = LeaderWaitVerified
	OBSERVED_SCOPE_CLOSED ScopeClosure = ObservedScopeClosed
	CONFINED_SCOPE_CLOSED ScopeClosure = ConfinedScopeClosed
	INCOMPLETE_SCOPE      ScopeClosure = IncompleteScope
	ESCAPED_SCOPE         ScopeClosure = EscapedScope
	UNSUPPORTED           ScopeClosure = ScopeUnsupported
)

type NoDescendantsPolicy struct {
	ExecutableID                      string
	ExecutableDigest                  ExecutableDigest
	ExecutableVersion                 string
	EffectiveConfigurationFingerprint ConfigFingerprint
	RelevantCapabilities              []string
	PolicyVersion                     string
	NoDescendantsClaim                string
	EvidenceRequirements              []string
	Verified                          bool
}

type ScopePolicy struct {
	Mode               ScopeMode
	ExplicitOptIn      bool
	PolicyVersion      string
	NoDescendants      *NoDescendantsPolicy
	RequireEnumeration bool
	RequireCgroupV2    bool
}

type PlatformCapabilities struct {
	OS                    string
	LeaderWait            bool
	DescendantEnumeration bool
	CgroupV2              bool
	CgroupV2Sealed        bool
	CgroupV2Verifiable    bool
}

type ScopeObservation struct {
	Mode                   ScopeMode
	LeaderWaitVerified     bool
	WaitResultClassifiable bool
	EnumerationComplete    bool
	ObservedDescendants    []ProcessIdentity
	EscapedDescendant      bool
	Closure                ScopeClosure
}

type ProcessIdentity struct {
	ProcessInstanceID ProcessInstanceID
	PID               int64
	PGID              int64
	PPIDAtSpawn       int64
	StartIdentity     string
	BootIdentity      string
	Executable        string
	ExecutableDigest  ExecutableDigest
	EffectiveUID      uint64
	Verified          bool
}

type SpawnSpec struct {
	SchemaVersion     string
	ExecutableID      string
	ExecutablePath    string
	ExecutableDigest  ExecutableDigest
	ArgumentVector    []string
	Environment       map[string]string
	WorkingDirectory  string
	ConfigFingerprint ConfigFingerprint
	PolicyVersion     string
	Scope             ScopePolicy
	SpawnSpecDigest   SpawnSpecDigest
}

type RegistrationState string

const (
	RegistrationAbsent         RegistrationState = "ABSENT"
	RegistrationRegistering    RegistrationState = "REGISTERING"
	RegistrationRegistered     RegistrationState = "REGISTERED"
	RegistrationSpawnAttempted RegistrationState = "SPAWN_ATTEMPTED"
	RegistrationSpawned        RegistrationState = "SPAWNED"
	RegistrationCommitUnknown  RegistrationState = "SPAWN_COMMIT_UNKNOWN"
)

type SpawnRegistration struct {
	SchemaVersion        string
	RegistrationID       RegistrationID
	OwnerInstanceID      OwnerInstanceID
	LARMRunID            LARMRunID
	SupervisorID         SupervisorID
	SupervisorInstanceID SupervisorInstanceID
	ProcessInstanceID    ProcessInstanceID
	SpawnSpecDigest      SpawnSpecDigest
	State                RegistrationState
}

type SpawnValidationPolicy struct {
	KnownExecutableIDs        map[string]bool
	AllowedExecutableRoots    []string
	AllowedExecutableDigests  map[string][]ExecutableDigest
	AllowedArgumentVectors    map[string][][]string
	AllowedEnvironmentKeys    map[string]bool
	AllowedWorkingDirectories []string
	MaxArguments              int
	MaxArgumentBytes          int
	MaxEnvironmentEntries     int
	MaxEnvironmentBytes       int
	AllowExplicitPathEnv      bool
}

type PersistableSpawnMetadata struct {
	SchemaVersion         string
	ExecutableID          string
	ExecutableDigest      ExecutableDigest
	ConfigFingerprint     ConfigFingerprint
	PolicyVersion         string
	Scope                 ScopePolicy
	ArgumentCount         int
	EnvironmentKeyCount   int
	EnvironmentCommitment Fingerprint
	SecretKeys            []string
}

type SecretCommitmentPolicy struct {
	Approved     bool
	KeyReference SupervisorKeyID
	Domain       string
}

type Signal string

const (
	SignalSIGTERM Signal = "SIGTERM"
	SignalSIGKILL Signal = "SIGKILL"
)

type SignalState string

const (
	SignalAuthorized    SignalState = "SIGNAL_AUTHORIZED"
	SignalAttempted     SignalState = "SIGNAL_ATTEMPTED"
	SignalResult        SignalState = "SIGNAL_RESULT"
	SignalCommitUnknown SignalState = "SIGNAL_COMMIT_UNKNOWN"
)

const (
	SIGNAL_AUTHORIZED     SignalState = SignalAuthorized
	SIGNAL_ATTEMPTED      SignalState = SignalAttempted
	SIGNAL_RESULT         SignalState = SignalResult
	SIGNAL_COMMIT_UNKNOWN SignalState = SignalCommitUnknown
)

type SignalScope string

const (
	SignalLeader SignalScope = "LEADER"
	SignalGroup  SignalScope = "GROUP"
)

type SignalAuthorization struct {
	SchemaVersion        string
	AuthorizationID      AuthorizationID
	AuthorizationDigest  AuthorizationDigest
	OwnerInstanceID      OwnerInstanceID
	LARMRunID            LARMRunID
	AuthorityEpoch       AuthorityEpoch
	RuntimeSessionID     RuntimeSessionID
	RegistrationID       RegistrationID
	ProcessInstanceID    ProcessInstanceID
	PID                  int64
	PGID                 int64
	ProcessStartIdentity string
	Signal               Signal
	Scope                SignalScope
	IssuedAt             time.Time
	ExpiresAt            time.Time
	Nonce                []byte
}

type SyscallResult struct {
	Attempted bool
	Succeeded bool
	Errno     int
}

type SignalRecord struct {
	SchemaVersion  string
	Authorization  SignalAuthorization
	State          SignalState
	AttemptedAt    time.Time
	ResultAt       time.Time
	Syscall        SyscallResult
	CommitSequence SupervisorSequence
}

type PhysicalProcessState string

const (
	PhysicalNotAvailable        PhysicalProcessState = "NOT_AVAILABLE"
	PhysicalWaitPending         PhysicalProcessState = "WAIT_PENDING"
	PhysicalLeaderWaitVerified  PhysicalProcessState = "LEADER_WAIT_VERIFIED"
	PhysicalScopeClosing        PhysicalProcessState = "SCOPE_CLOSING"
	PhysicalTerminationAttested PhysicalProcessState = "PHYSICAL_TERMINATION_ATTESTED"
)

type WaitResult struct {
	Observed      bool
	Classifiable  bool
	WaitOwner     SupervisorID
	WaitMethod    string
	WaitedPID     int64
	ProcessAbsent bool
	Exited        bool
	ExitCode      *int
	Signaled      bool
	Signal        string
	ObservedAt    time.Time
}

type EvidenceState string

const (
	EvidenceNotAvailable     EvidenceState = "NOT_AVAILABLE"
	EvidencePhysicalAttested EvidenceState = "PHYSICAL_TERMINATION_ATTESTED"
	EvidenceIncomplete       EvidenceState = "INCOMPLETE"
	EvidenceObservationLost  EvidenceState = "OBSERVATION_LOST"
	EvidenceInvalid          EvidenceState = "EVIDENCE_INVALID"
	EvidenceRollbackUnproven EvidenceState = "ROLLBACK_NOT_DEMONSTRABLE"
)

const PHYSICAL_TERMINATION_ATTESTED EvidenceState = EvidencePhysicalAttested

type AttestationResult string

const (
	AttestationSuccess         AttestationResult = "SUCCESS"
	AttestationIncomplete      AttestationResult = "INCOMPLETE"
	AttestationObservationLost AttestationResult = "OBSERVATION_LOST"
)

type CorrelationState string

const (
	CorrelationNotBound    CorrelationState = "NOT_BOUND"
	CorrelationOpen        CorrelationState = "OPEN"
	CorrelationBound       CorrelationState = "BOUND"
	CorrelationClosed      CorrelationState = "CLOSED"
	CorrelationUnavailable CorrelationState = "UNAVAILABLE"
	CorrelationConflict    CorrelationState = "CONFLICT"
)

type CorrelationBinding struct {
	RegistrationID    RegistrationID
	ProcessInstanceID ProcessInstanceID
	Version           uint64
	State             CorrelationState
	OwnerInstanceID   OwnerInstanceID
	ExecutionIDs      []string
	LeaseIDs          []string
	RequestIDs        []string
	BindingDigest     CheckpointDigest
}

type PhysicalTerminationAttestation struct {
	SchemaVersion         string
	EvidenceID            string
	Type                  EvidenceState
	Result                AttestationResult
	Guarantee             ScopeClosure
	WitnessID             SupervisorID
	WitnessKeyID          SupervisorKeyID
	WitnessSequence       SupervisorSequence
	RegistrationID        RegistrationID
	OwnerInstanceID       OwnerInstanceID
	LARMRunID             LARMRunID
	ProcessInstanceID     ProcessInstanceID
	ObservedAt            time.Time
	RecordDigest          EvidenceDigest
	PreviousRecordDigest  EvidenceDigest
	Signature             []byte
	ProcessIdentity       ProcessIdentity
	Wait                  WaitResult
	ScopeObservation      ScopeObservation
	Correlation           CorrelationBinding
	DescendantScopeDigest CheckpointDigest
}

type AcceptanceState string

const (
	AcceptanceNotEligible                AcceptanceState = "NOT_ELIGIBLE"
	AcceptanceValidationPending          AcceptanceState = "VALIDATION_PENDING"
	AcceptanceProcessTerminationVerified AcceptanceState = "PROCESS_TERMINATION_VERIFIED"
	AcceptanceReconciliationCommitted    AcceptanceState = "RECONCILIATION_COMMITTED"
)

const PROCESS_TERMINATION_VERIFIED AcceptanceState = AcceptanceProcessTerminationVerified

type ProcessTerminationAcceptance struct {
	SchemaVersion                  string
	AcceptanceID                   string
	State                          AcceptanceState
	ProcessInstanceID              ProcessInstanceID
	RegistrationID                 RegistrationID
	PhysicalEvidenceID             string
	PhysicalEvidenceDigest         EvidenceDigest
	PhysicalEvidenceSignatureValid bool
	GuaranteeAccepted              ScopeClosure
	AcceptedBy                     string
	AcceptedAt                     time.Time
	Correlation                    CorrelationBinding
	RegistrySnapshotDigest         CheckpointDigest
	SchedulerSnapshotDigest        CheckpointDigest
	JournalRecordDigest            CheckpointDigest
	PreconditionsDigest            CheckpointDigest
	AcceptanceDigest               EvidenceDigest
}

type IntegrityState string

const (
	IntegrityKnown          IntegrityState = "INTEGRITY_KNOWN"
	RollbackKnown           IntegrityState = "ROLLBACK_KNOWN"
	RollbackNotDemonstrable IntegrityState = "ROLLBACK_NOT_DEMONSTRABLE"
	IntegrityInvalid        IntegrityState = "INTEGRITY_INVALID"
	KeyRevoked              IntegrityState = "KEY_REVOKED"
)

const ROLLBACK_NOT_DEMONSTRABLE IntegrityState = RollbackNotDemonstrable

type KeyReference struct {
	KeyID      SupervisorKeyID
	Generation KeyGeneration
	PublicKey  []byte
	NotBefore  time.Time
	NotAfter   time.Time
	RevokedAt  *time.Time
}

type TrustManifest struct {
	SchemaVersion   string
	SupervisorID    SupervisorID
	PolicyVersion   string
	ActiveKey       KeyReference
	RetainedKeys    []KeyReference
	StoreGeneration uint64
	InitialSequence SupervisorSequence
	StoreDigest     CheckpointDigest
	Integrity       IntegrityState
}

type IntegrityCheckpoint struct {
	SchemaVersion   string
	SupervisorID    SupervisorID
	Sequence        SupervisorSequence
	StoreGeneration uint64
	RecordDigest    CheckpointDigest
	PreviousDigest  CheckpointDigest
	Key             KeyReference
	Signature       []byte
	Integrity       IntegrityState
}

type RuntimeCheckpoint struct {
	SchemaVersion                 string
	OwnerInstanceID               OwnerInstanceID
	LARMRunID                     LARMRunID
	RuntimeJournalGeneration      uint64
	RuntimeJournalSequence        uint64
	RuntimeJournalDigest          CheckpointDigest
	ActiveAuthorityEpoch          AuthorityEpoch
	SupervisorID                  SupervisorID
	SupervisorStoreGenerationSeen uint64
	SupervisorSequenceSeen        SupervisorSequence
	SupervisorRecordDigestSeen    CheckpointDigest
}

type SupervisorCheckpoint struct {
	SchemaVersion                string
	SupervisorID                 SupervisorID
	SupervisorInstanceID         SupervisorInstanceID
	SupervisorStoreGeneration    uint64
	SupervisorSequence           SupervisorSequence
	SupervisorRecordDigest       CheckpointDigest
	OwnerInstanceID              OwnerInstanceID
	LARMRunID                    LARMRunID
	RuntimeJournalGenerationSeen uint64
	RuntimeJournalDigestSeen     CheckpointDigest
	RegistrySnapshotDigestSeen   CheckpointDigest
	SchedulerSnapshotDigestSeen  CheckpointDigest
}

type KeyRotationRecord struct {
	Previous    KeyReference
	Next        KeyReference
	EffectiveAt time.Time
	Signature   []byte
}

type KeyRevocationRecord struct {
	Key       KeyReference
	RevokedAt time.Time
	Reason    string
	Signature []byte
}

type IntegrityPolicy struct {
	RequireIndependentFreshness      bool
	AllowIntegrityKnown              bool
	IndependentFreshnessDemonstrated bool
}

type RuntimeAvailability string

const (
	RuntimeUnavailable      RuntimeAvailability = "UNAVAILABLE"
	RuntimeStarting         RuntimeAvailability = "STARTING"
	RuntimeRecoveryRequired RuntimeAvailability = "RECOVERY_REQUIRED"
	RuntimeAvailable        RuntimeAvailability = "AVAILABLE"
)

type SupervisorAvailability string

const (
	SupervisorUnavailable SupervisorAvailability = "UNAVAILABLE"
	SupervisorStarting    SupervisorAvailability = "STARTING"
	SupervisorReady       SupervisorAvailability = "READY"
	SupervisorDegraded    SupervisorAvailability = "DEGRADED"
	SupervisorBlocked     SupervisorAvailability = "BLOCKED"
)
