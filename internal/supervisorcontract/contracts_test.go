package supervisorcontract

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"strings"
	"testing"
	"time"
)

var testTime = time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)

func id(n string) string           { return "00000000-0000-4000-8000-" + strings.Repeat("0", 12-len(n)) + n }
func fp(domain string) Fingerprint { return ComputeFingerprint(domain, "fixture") }

func authorityFixture() RuntimeAuthorityRecord {
	return RuntimeAuthorityRecord{
		SchemaVersion: ContractVersion, OwnerInstanceID: OwnerInstanceID(id("1")),
		ActiveLARMRunID: LARMRunID(id("2")), ActiveRuntimeSessionID: RuntimeSessionID(id("3")),
		AuthorityEpoch: 2, State: AuthorityActive,
	}
}

func sessionFixture() RuntimeSession {
	return RuntimeSession{
		SchemaVersion: ContractVersion, RuntimeSessionID: RuntimeSessionID(id("3")),
		OwnerInstanceID: OwnerInstanceID(id("1")), LARMRunID: LARMRunID(id("2")),
		SessionNonce: []byte("01234567890123456789012345678901"), ProtocolVersion: ContractVersion,
		State: SessionActive, CreatedAt: testTime.Add(-time.Minute), ExpiresAt: testTime.Add(time.Hour),
	}
}

func signalFixture() SignalAuthorization {
	a := SignalAuthorization{
		SchemaVersion: ContractVersion, AuthorizationID: AuthorizationID(id("4")),
		OwnerInstanceID: OwnerInstanceID(id("1")), LARMRunID: LARMRunID(id("2")),
		AuthorityEpoch: 2, RuntimeSessionID: RuntimeSessionID(id("3")),
		RegistrationID: RegistrationID(id("5")), ProcessInstanceID: ProcessInstanceID(id("6")),
		PID: 42, PGID: 42, ProcessStartIdentity: "darwin:1:2", Signal: SignalSIGTERM,
		Scope: SignalLeader, IssuedAt: testTime.Add(-time.Minute), ExpiresAt: testTime.Add(time.Minute),
		Nonce: []byte("01234567890123456789012345678901"),
	}
	a.AuthorizationDigest = ComputeAuthorizationDigest(a)
	return a
}

func spawnFixture() SpawnSpec {
	s := SpawnSpec{
		SchemaVersion: SpawnSpecVersion, ExecutableID: "llama-server",
		ExecutablePath:    "/opt/larm/bin/llama-server",
		ExecutableDigest:  ExecutableDigest(fp("executable")),
		ArgumentVector:    []string{"llama-server", "--model", "/models/a.gguf", "--port", "8080"},
		Environment:       map[string]string{"LARM_MODE": "test"},
		WorkingDirectory:  "/opt/larm",
		ConfigFingerprint: ConfigFingerprint(fp("config")), PolicyVersion: "policy-1",
		Scope: ScopePolicy{Mode: ScopeObserved, ExplicitOptIn: true, PolicyVersion: "scope-1", RequireEnumeration: true},
	}
	s.SpawnSpecDigest = ComputeSpawnSpecDigest(s)
	return s
}

func scopeCapabilities(os string) PlatformCapabilities {
	return PlatformCapabilities{OS: os, LeaderWait: true, DescendantEnumeration: true}
}

func TestIdentityAndEpochContracts(t *testing.T) {
	for _, value := range []string{id("1"), id("2"), id("3"), id("4")} {
		if err := ValidateIdentity(value, "test", "id"); err != nil {
			t.Fatalf("valid identity: %v", err)
		}
	}
	if err := ValidateIDDomains(OwnerInstanceID(id("1")), LARMRunID(id("2")), ProcessInstanceID(id("3")), SupervisorID(id("4")), RegistrationID(id("5"))); err != nil {
		t.Fatalf("distinct identity domains: %v", err)
	}
	if err := ValidateIDDomains(OwnerInstanceID(id("1")), LARMRunID(id("1")), ProcessInstanceID(id("3")), SupervisorID(id("4")), RegistrationID(id("5"))); err == nil {
		t.Fatal("reused owner/run identity accepted")
	}
	if err := ValidateEpochIncrement(1, 2); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name       string
		prev, next AuthorityEpoch
	}{
		{"zero", 0, 0}, {"decrease", 2, 1}, {"overflow", ^AuthorityEpoch(0), ^AuthorityEpoch(0)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateEpochIncrement(tc.prev, tc.next); err == nil {
				t.Fatal("invalid epoch accepted")
			}
		})
	}
}

func TestAuthorityTransferAndPendingFence(t *testing.T) {
	current := authorityFixture()
	transfer := AuthorityTransfer{
		SchemaVersion: ContractVersion, TransferID: TransferID(id("7")),
		OwnerInstanceID: current.OwnerInstanceID, NewLARMRunID: LARMRunID(id("8")),
		PreviousLARMRunID: current.ActiveLARMRunID, PreviousAuthorityEpoch: current.AuthorityEpoch,
		NewAuthorityEpoch: 3, RuntimeSessionID: RuntimeSessionID(id("9")),
		TransferNonce:             []byte("01234567890123456789012345678901"),
		HistoricalRecordSetDigest: CheckpointDigest(fp("history")),
	}
	if err := ValidateAuthorityTransfer(transfer, current); err != nil {
		t.Fatalf("valid transfer: %v", err)
	}
	next, err := ApplyAuthorityTransfer(current, transfer)
	if err != nil || next.AuthorityEpoch != 3 || next.ActiveLARMRunID != transfer.NewLARMRunID {
		t.Fatalf("transfer result: %+v, %v", next, err)
	}
	pending := current
	pending.State = AuthorityTransferPending
	a := signalFixture()
	if err := ValidateSignalAuthorization(a, pending, sessionFixture(), testTime); err == nil {
		t.Fatal("transfer pending did not block signal")
	}
}

func TestAuthorityEpochSessionAndOwnerCases(t *testing.T) {
	base := signalFixture()
	cases := []struct {
		name string
		edit func(*SignalAuthorization, *RuntimeAuthorityRecord, *RuntimeSession)
		code ErrorCode
	}{
		{"old epoch", func(a *SignalAuthorization, r *RuntimeAuthorityRecord, _ *RuntimeSession) {
			a.AuthorityEpoch = 1
			a.AuthorizationDigest = ComputeAuthorizationDigest(*a)
		}, ErrAuthorityFenced},
		{"future epoch", func(a *SignalAuthorization, r *RuntimeAuthorityRecord, _ *RuntimeSession) {
			a.AuthorityEpoch = 3
			a.AuthorizationDigest = ComputeAuthorizationDigest(*a)
		}, ErrAuthorityUnknown},
		{"owner mismatch", func(*SignalAuthorization, *RuntimeAuthorityRecord, *RuntimeSession) {}, ErrOwnerInstanceMismatch},
	}
	_ = base
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, r, s := signalFixture(), authorityFixture(), sessionFixture()
			if tc.name == "owner mismatch" {
				a.OwnerInstanceID = OwnerInstanceID(id("8"))
				a.AuthorizationDigest = ComputeAuthorizationDigest(a)
			} else {
				tc.edit(&a, &r, &s)
			}
			err := ValidateSignalAuthorization(a, r, s, testTime)
			if err == nil {
				t.Fatal("invalid authority accepted")
			}
			var validation *ValidationError
			if !errors.As(err, &validation) || validation.Code != tc.code {
				t.Fatalf("error = %v, want %s", err, tc.code)
			}
		})
	}
}

func TestSignalAuthorizationDedupAndTransitions(t *testing.T) {
	auth := signalFixture()
	records := map[AuthorizationID]SignalRecord{
		auth.AuthorizationID: {Authorization: auth, State: SignalAuthorized},
	}
	if err := ValidateAuthorizationDuplicate(auth, records); err == nil {
		t.Fatal("same digest duplicate not identified")
	}
	conflict := auth
	conflict.Nonce = []byte("11234567890123456789012345678901")
	conflict.AuthorizationDigest = ComputeAuthorizationDigest(conflict)
	if err := ValidateAuthorizationDuplicate(conflict, records); err == nil {
		t.Fatal("different digest duplicate accepted")
	}
	for _, tc := range []struct {
		from, to SignalState
		ok       bool
	}{{SignalAuthorized, SignalAttempted, true}, {SignalAttempted, SignalResult, true}, {SignalAttempted, SignalCommitUnknown, true}, {SignalCommitUnknown, SignalResult, false}, {SignalResult, SignalAttempted, false}} {
		if err := ValidateSignalTransition(tc.from, tc.to); (err == nil) != tc.ok {
			t.Fatalf("%s -> %s: err=%v", tc.from, tc.to, err)
		}
	}
	unknown := SignalRecord{Authorization: auth, State: SignalCommitUnknown, AttemptedAt: testTime}
	if err := ValidateSignalExecution(auth, unknown, authorityFixture(), sessionFixture(), testTime); err == nil {
		t.Fatal("unknown commit was retryable")
	}
	retry := auth
	retry.AuthorizationID = AuthorizationID(id("8"))
	retry.Nonce = []byte("21234567890123456789012345678901")
	retry.AuthorizationDigest = ComputeAuthorizationDigest(retry)
	if err := ValidateSignalRetryAfterUnknown(retry, unknown, authorityFixture(), sessionFixture(), testTime); err != nil {
		t.Fatalf("explicit new authorization rejected: %v", err)
	}
}

func TestSpawnCanonicalizationAndPolicy(t *testing.T) {
	spec := spawnFixture()
	if err := ValidateSpawnSpec(spec, SpawnValidationPolicy{
		KnownExecutableIDs:        map[string]bool{"llama-server": true},
		AllowedExecutableRoots:    []string{"/opt/larm/bin"},
		AllowedExecutableDigests:  map[string][]ExecutableDigest{"llama-server": {spec.ExecutableDigest}},
		AllowedArgumentVectors:    map[string][][]string{"llama-server": {spec.ArgumentVector}},
		AllowedEnvironmentKeys:    map[string]bool{"LARM_MODE": true},
		AllowedWorkingDirectories: []string{"/opt/larm"},
	}, scopeCapabilities("linux")); err != nil {
		t.Fatalf("valid spawn: %v", err)
	}
	canonicalA, err := CanonicalSpawnSpec(spec)
	if err != nil {
		t.Fatal(err)
	}
	swapped := spec
	swapped.Environment = map[string]string{"LARM_MODE": "test"}
	canonicalB, err := CanonicalSpawnSpec(swapped)
	if err != nil || string(canonicalA) != string(canonicalB) {
		t.Fatal("map iteration changed canonical representation")
	}
	reordered := spec
	reordered.ArgumentVector = append([]string(nil), spec.ArgumentVector...)
	reordered.ArgumentVector[1], reordered.ArgumentVector[2] = reordered.ArgumentVector[2], reordered.ArgumentVector[1]
	if ComputeSpawnSpecDigest(reordered) == spec.SpawnSpecDigest {
		t.Fatal("argv order was not part of digest")
	}
	for _, bad := range []SpawnSpec{
		func() SpawnSpec { x := spec; x.ExecutablePath = "relative"; return x }(),
		func() SpawnSpec { x := spec; x.ArgumentVector = []string{"sh", "-c", "echo unsafe"}; return x }(),
		func() SpawnSpec { x := spec; x.Environment = map[string]string{"PATH": "/tmp"}; return x }(),
	} {
		if err := validateSpawnShape(bad); err == nil {
			t.Fatal("invalid spawn shape accepted")
		}
	}
}

func TestPersistableSpawnMetadataSecretRule(t *testing.T) {
	spec := spawnFixture()
	metadata := PersistableSpawnMetadata{
		SchemaVersion: SpawnSpecVersion, ExecutableID: spec.ExecutableID,
		ExecutableDigest: spec.ExecutableDigest, ConfigFingerprint: spec.ConfigFingerprint,
		PolicyVersion: spec.PolicyVersion, Scope: spec.Scope, ArgumentCount: len(spec.ArgumentVector),
		EnvironmentKeyCount: len(spec.Environment), SecretKeys: []string{"TOKEN"},
		EnvironmentCommitment: Fingerprint("sha256:" + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"),
	}
	if err := ValidatePersistableSpawnMetadata(metadata, spec, SecretCommitmentPolicy{}); err == nil {
		t.Fatal("simple secret digest accepted")
	}
	metadata.EnvironmentCommitment = Fingerprint("keyed:commitment")
	if err := ValidatePersistableSpawnMetadata(metadata, spec, SecretCommitmentPolicy{Approved: true, KeyReference: SupervisorKeyID("test-key"), Domain: "larm/env/v1"}); err != nil {
		t.Fatalf("approved commitment rejected: %v", err)
	}
}

func TestScopeProfilesAndNoDowngrade(t *testing.T) {
	noDesc := &NoDescendantsPolicy{
		ExecutableID: "x", ExecutableDigest: ExecutableDigest(fp("x")),
		ExecutableVersion: "1", EffectiveConfigurationFingerprint: ConfigFingerprint(fp("config")),
		PolicyVersion: "p", NoDescendantsClaim: "claim", RelevantCapabilities: []string{"exec"},
		EvidenceRequirements: []string{"policy"}, Verified: true,
	}
	leader := ScopePolicy{Mode: ScopeLeaderOnly, ExplicitOptIn: true, PolicyVersion: "p", NoDescendants: noDesc}
	if _, err := EvaluateScope(leader, ScopeObservation{Mode: ScopeLeaderOnly, LeaderWaitVerified: true, WaitResultClassifiable: true}, scopeCapabilities("darwin")); err != nil {
		t.Fatalf("leader scope: %v", err)
	}
	observed := ScopePolicy{Mode: ScopeObserved, ExplicitOptIn: true, PolicyVersion: "p", RequireEnumeration: true}
	if got, err := EvaluateScope(observed, ScopeObservation{Mode: ScopeObserved, LeaderWaitVerified: true, WaitResultClassifiable: true, EnumerationComplete: true, Closure: ObservedScopeClosed}, scopeCapabilities("darwin")); err != nil || got != ObservedScopeClosed {
		t.Fatalf("observed scope: %s, %v", got, err)
	}
	if _, err := EvaluateScope(observed, ScopeObservation{Mode: ScopeObserved, LeaderWaitVerified: true, WaitResultClassifiable: true}, scopeCapabilities("darwin")); err == nil {
		t.Fatal("incomplete observed scope accepted")
	}
	confined := ScopePolicy{Mode: ScopeConfined, ExplicitOptIn: true, PolicyVersion: "p", RequireCgroupV2: true}
	if _, err := EvaluateScope(confined, ScopeObservation{Mode: ScopeConfined}, PlatformCapabilities{OS: "darwin", LeaderWait: true}); err == nil {
		t.Fatal("confined macOS scope accepted")
	}
	if err := ValidateNoAutomaticDowngrade(ScopeConfined, ScopeObserved); err == nil {
		t.Fatal("confined downgrade accepted")
	}
}

func attestationFixture(t *testing.T) (PhysicalTerminationAttestation, ed25519.PublicKey) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	a := PhysicalTerminationAttestation{
		SchemaVersion: ContractVersion, EvidenceID: id("20"), Type: EvidencePhysicalAttested,
		Result: AttestationSuccess, Guarantee: ObservedScopeClosed, WitnessID: SupervisorID(id("21")),
		WitnessKeyID: SupervisorKeyID("fixture-key"), WitnessSequence: 1, RegistrationID: RegistrationID(id("22")),
		OwnerInstanceID: OwnerInstanceID(id("1")), LARMRunID: LARMRunID(id("2")), ProcessInstanceID: ProcessInstanceID(id("6")),
		ObservedAt: testTime, ProcessIdentity: ProcessIdentity{ProcessInstanceID: ProcessInstanceID(id("6")), PID: 42, PGID: 42, StartIdentity: "darwin:1:2", Verified: true},
		Wait:             WaitResult{Observed: true, Classifiable: true, WaitOwner: SupervisorID(id("21")), WaitMethod: "wait4", WaitedPID: 42, ProcessAbsent: true, Exited: true, ExitCode: intPtr(0), ObservedAt: testTime},
		ScopeObservation: ScopeObservation{Mode: ScopeObserved, LeaderWaitVerified: true, WaitResultClassifiable: true, EnumerationComplete: true, Closure: ObservedScopeClosed},
		Correlation:      CorrelationBinding{RegistrationID: RegistrationID(id("22")), ProcessInstanceID: ProcessInstanceID(id("6")), Version: 1, State: CorrelationOpen},
	}
	a.RecordDigest = ComputeAttestationDigest(a)
	a.Signature = ed25519.Sign(private, AttestationSigningBytes(a))
	return a, public
}

func intPtr(value int) *int { return &value }

func TestEvidenceAcceptanceAndAvailabilityIndependence(t *testing.T) {
	a, public := attestationFixture(t)
	if err := ValidatePhysicalTerminationAttestation(a, public); err != nil {
		t.Fatalf("valid attestation: %v", err)
	}
	bad := a
	bad.Signature = []byte("bad")
	if err := ValidatePhysicalTerminationAttestation(bad, public); err == nil {
		t.Fatal("invalid signature accepted")
	}
	closed := a.Correlation
	closed.State = CorrelationClosed
	closed.Version = 2
	closed.BindingDigest = CheckpointDigest(fp("binding"))
	acceptance := ProcessTerminationAcceptance{
		SchemaVersion: ContractVersion, AcceptanceID: id("23"), State: AcceptanceProcessTerminationVerified,
		ProcessInstanceID: a.ProcessInstanceID, RegistrationID: a.RegistrationID, PhysicalEvidenceID: a.EvidenceID,
		PhysicalEvidenceDigest: a.RecordDigest, PhysicalEvidenceSignatureValid: true, AcceptedBy: "Recovery",
		GuaranteeAccepted: a.ScopeObservation.Closure,
		AcceptedAt:        testTime, Correlation: closed, RegistrySnapshotDigest: CheckpointDigest(fp("registry")),
		SchedulerSnapshotDigest: CheckpointDigest(fp("scheduler")), JournalRecordDigest: CheckpointDigest(fp("journal")),
		PreconditionsDigest: CheckpointDigest(fp("preconditions")), AcceptanceDigest: EvidenceDigest(fp("acceptance")),
	}
	if err := ValidateProcessTerminationAcceptance(acceptance, a, closed); err != nil {
		t.Fatalf("valid acceptance: %v", err)
	}
	if err := ValidateProcessTerminationAcceptance(acceptance, a, a.Correlation); err == nil {
		t.Fatal("acceptance without closed correlation accepted")
	}
	state, available, err := PreserveAttestationAfterSupervisorLoss(a, SupervisorUnavailable)
	if err != nil || state != EvidencePhysicalAttested || available != SupervisorUnavailable {
		t.Fatalf("attestation was rewritten on availability loss: %s %s %v", state, available, err)
	}
}

func TestTrustFixturesAndIntegrityProfiles(t *testing.T) {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key := KeyReference{KeyID: SupervisorKeyID("fixture-key"), Generation: 1, PublicKey: public, NotBefore: testTime.Add(-time.Hour), NotAfter: testTime.Add(time.Hour)}
	checkpoint := IntegrityCheckpoint{SchemaVersion: ContractVersion, SupervisorID: SupervisorID(id("30")), Sequence: 1, StoreGeneration: 1, RecordDigest: CheckpointDigest(fp("record")), Key: key, Integrity: IntegrityKnown}
	checkpoint.Signature = ed25519.Sign(private, []byte(string(ComputeCheckpointDigest(checkpoint))))
	if err := ValidateIntegrityCheckpoint(checkpoint, nil, testTime); err != nil {
		t.Fatalf("valid checkpoint: %v", err)
	}
	if err := ValidateCheckpointSignature(checkpoint, public); err != nil {
		t.Fatalf("valid checkpoint signature: %v", err)
	}
	checkpoint.Signature[0] ^= 1
	if err := ValidateCheckpointSignature(checkpoint, public); err == nil {
		t.Fatal("invalid checkpoint signature accepted")
	}
	if err := CanAcceptNewEvidence(IntegrityKnown, IntegrityPolicy{}); err != nil {
		t.Fatalf("cooperative known continuity blocked: %v", err)
	}
	if err := CanAcceptNewEvidence(RollbackNotDemonstrable, IntegrityPolicy{RequireIndependentFreshness: true}); err == nil {
		t.Fatal("independent freshness profile accepted unknown rollback")
	}
	for _, state := range []IntegrityState{RollbackKnown, IntegrityInvalid, KeyRevoked} {
		if err := CanAcceptNewEvidence(state, IntegrityPolicy{}); err == nil {
			t.Fatalf("blocking integrity state %s accepted", state)
		}
	}
}

func TestIndependentStateMachinesAndDeterministicErrors(t *testing.T) {
	if err := ValidateEvidenceTransition(EvidencePhysicalAttested, EvidenceObservationLost); err == nil {
		t.Fatal("physical attestation regressed to observation lost")
	}
	if err := ValidateAcceptanceTransition(AcceptanceValidationPending, AcceptanceProcessTerminationVerified); err != nil {
		t.Fatal(err)
	}
	if err := ValidateAcceptanceTransition(AcceptanceProcessTerminationVerified, AcceptanceValidationPending); err == nil {
		t.Fatal("acceptance state regressed")
	}
	if err := ValidateSemanticPreserved("UNKNOWN", "SUCCEEDED"); err == nil {
		t.Fatal("semantic UNKNOWN changed through physical lifecycle")
	}
	errA := ValidateIdentity("not-an-id", "test", "id")
	errB := ValidateIdentity("not-an-id", "test", "id")
	if errA.Error() != errB.Error() {
		t.Fatalf("non-deterministic errors: %q != %q", errA, errB)
	}
}
