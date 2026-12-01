package supervisorstore

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"local-ai-runtime/internal/supervisorcontract"
)

const testTime = "2026-12-01T12:00:00Z"

func testID(n string) string {
	return "00000000-0000-4000-8000-" + strings.Repeat("0", 12-len(n)) + n
}

func testStore(t *testing.T, faults *TestFaults) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "store")
	store, err := Initialize(path, supervisorcontract.SupervisorID(testID("1")), Options{Faults: faults})
	if err != nil {
		t.Fatalf("initialize store: %v", err)
	}
	return store, path
}

func identityInput(id, stable string) RecordInput {
	return RecordInput{
		RecordType: RecordSupervisorIdentity,
		RecordID:   testID(id),
		Timestamp:  time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC),
		Payload: SupervisorIdentity{
			SchemaVersion:         supervisorcontract.ContractVersion,
			SupervisorID:          supervisorcontract.SupervisorID(testID("1")),
			StableIdentityVersion: stable,
		},
	}
}

func TestStoreExplicitInitializationAndReplay(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "store")
	if _, err := Open(path, Options{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing store error = %v", err)
	}
	store, err := Initialize(path, supervisorcontract.SupervisorID(testID("1")), Options{})
	if err != nil {
		t.Fatal(err)
	}
	result, err := store.Commit(identityInput("2", "stable-v1"))
	if err != nil {
		t.Fatal(err)
	}
	if result.Envelope.Sequence != 1 || result.Envelope.PreviousDigest != "" {
		t.Fatalf("unexpected first envelope: %+v", result.Envelope)
	}
	duplicate, err := store.Commit(identityInput("2", "stable-v1"))
	if err != nil || !duplicate.Replayed || duplicate.Envelope.RecordDigest != result.Envelope.RecordDigest {
		t.Fatalf("idempotent commit = %+v, %v", duplicate, err)
	}
	conflict := identityInput("2", "different")
	if _, err := store.Commit(conflict); !errors.Is(err, ErrRecordConflict) {
		t.Fatalf("conflicting duplicate error = %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	state, err := reopened.Replay()
	if err != nil {
		t.Fatal(err)
	}
	if state.Sequence != 1 || len(state.Records) != 1 {
		t.Fatalf("replayed state = %+v", state)
	}
	current, err := reopened.State()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(current, state) {
		t.Fatalf("replay was not deterministic:\ncurrent=%+v\nreplayed=%+v", current, state)
	}
}

func TestStoreRejectsExistingPathAndUnknownRecord(t *testing.T) {
	store, path := testStore(t, nil)
	defer store.Close()
	if _, err := Initialize(path, supervisorcontract.SupervisorID(testID("1")), Options{}); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("existing initialization error = %v", err)
	}
	input := identityInput("2", "stable")
	input.RecordType = RecordType("UNKNOWN")
	if _, err := store.Commit(input); !errors.Is(err, ErrIncompatible) {
		t.Fatalf("unknown record error = %v", err)
	}
	if store.Status() != StatusValid {
		t.Fatalf("rejected pre-write operation changed status: %s", store.Status())
	}
}

func TestStoreLockAndUnexpectedProcessTermination(t *testing.T) {
	if os.Getenv("LARM_STORE_LOCK_HELPER") == "1" {
		path := os.Getenv("LARM_STORE_LOCK_PATH")
		opened, err := Open(path, Options{})
		if err == nil {
			_ = opened.Close()
			os.Exit(2)
		}
		if !errors.Is(err, ErrLocked) {
			os.Exit(3)
		}
		os.Exit(0)
	}
	store, path := testStore(t, nil)
	defer store.Close()
	cmd := exec.Command(os.Args[0], "-test.run=TestStoreLockAndUnexpectedProcessTermination")
	cmd.Env = append(os.Environ(), "LARM_STORE_LOCK_HELPER=1", "LARM_STORE_LOCK_PATH="+path)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("independent lock process: %v (%s)", err, output)
	}
}

func TestStoreConcurrentCommitsAndReads(t *testing.T) {
	store, _ := testStore(t, nil)
	defer store.Close()
	var group sync.WaitGroup
	errs := make(chan error, 16)
	for i := 0; i < 8; i++ {
		group.Add(1)
		go func(index int) {
			defer group.Done()
			input := identityInput(fmt.Sprintf("%d", index+30), fmt.Sprintf("stable-%d", index))
			if _, err := store.Commit(input); err != nil {
				errs <- err
			}
		}(i)
	}
	for i := 0; i < 8; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			if _, err := store.Records(RecordQuery{}); err != nil {
				errs <- err
			}
		}()
	}
	group.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	state, err := store.State()
	if err != nil {
		t.Fatal(err)
	}
	if state.Sequence != 8 || len(state.Records) != 8 {
		t.Fatalf("concurrent state = sequence %d records %d", state.Sequence, len(state.Records))
	}
}

func TestStoreFaultsBlockUncertainCommit(t *testing.T) {
	faults := &TestFaults{PartialWrite: 1}
	store, path := testStore(t, faults)
	_, err := store.Commit(identityInput("2", "stable"))
	if !errors.Is(err, ErrCommitUncertain) || store.Status() != StatusUncertain {
		t.Fatalf("partial write result = %v status=%s", err, store.Status())
	}
	if _, err := store.Commit(identityInput("3", "second")); !errors.Is(err, ErrCommitUncertain) {
		t.Fatalf("mutation after uncertain commit = %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path, Options{}); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("incomplete tail reopen = %v", err)
	}
}

func TestStoreSyncFailureDoesNotPublishInMemory(t *testing.T) {
	faults := &TestFaults{BeforeSync: func() error { return errors.New("test sync failure") }}
	store, path := testStore(t, faults)
	_, err := store.Commit(identityInput("2", "stable"))
	if !errors.Is(err, ErrCommitUncertain) {
		t.Fatalf("sync failure = %v", err)
	}
	state, stateErr := store.State()
	if stateErr != nil {
		t.Fatal(stateErr)
	}
	if state.Sequence != 0 {
		t.Fatalf("state published before sync: %+v", state)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path, Options{})
	if err != nil {
		t.Fatalf("durable bytes should be diagnostically replayable: %v", err)
	}
	defer reopened.Close()
	state, err = reopened.State()
	if err != nil || state.Sequence != 1 {
		t.Fatalf("reopened state = %+v, %v", state, err)
	}
}

func TestStoreDetectsDigestTampering(t *testing.T) {
	store, path := testStore(t, nil)
	if _, err := store.Commit(identityInput("2", "stable")); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	journal := filepath.Join(path, "records.log")
	data, err := os.ReadFile(journal)
	if err != nil {
		t.Fatal(err)
	}
	data[len(data)-1] ^= 0x01
	if err := os.WriteFile(journal, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path, Options{}); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("tampered journal error = %v", err)
	}
}

func TestStoreAuthorityAndSignalFencing(t *testing.T) {
	store, _ := testStore(t, nil)
	defer store.Close()
	owner := supervisorcontract.OwnerInstanceID(testID("10"))
	run := supervisorcontract.LARMRunID(testID("11"))
	sessionID := supervisorcontract.RuntimeSessionID(testID("12"))
	authority := supervisorcontract.RuntimeAuthorityRecord{
		SchemaVersion: supervisorcontract.ContractVersion, OwnerInstanceID: owner,
		ActiveLARMRunID: run, ActiveRuntimeSessionID: sessionID, AuthorityEpoch: 1,
		State: supervisorcontract.AuthorityActive,
	}
	if _, err := store.Commit(RecordInput{
		RecordType: RecordRuntimeAuthority, RecordID: testID("13"),
		Timestamp: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), Payload: authority,
	}); err != nil {
		t.Fatal(err)
	}
	session := supervisorcontract.RuntimeSession{
		SchemaVersion: supervisorcontract.ContractVersion, RuntimeSessionID: sessionID,
		OwnerInstanceID: owner, LARMRunID: run,
		SessionNonce:    []byte("01234567890123456789012345678901"),
		ProtocolVersion: supervisorcontract.ContractVersion, State: supervisorcontract.SessionActive,
		CreatedAt: time.Date(2026, 12, 1, 11, 0, 0, 0, time.UTC),
		ExpiresAt: time.Date(2026, 12, 1, 13, 0, 0, 0, time.UTC),
	}
	if _, err := store.Commit(RecordInput{
		RecordType: RecordRuntimeSession, RecordID: testID("14"),
		Timestamp: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), Payload: session,
	}); err != nil {
		t.Fatal(err)
	}
	auth := supervisorcontract.SignalAuthorization{
		SchemaVersion: supervisorcontract.ContractVersion, AuthorizationID: supervisorcontract.AuthorizationID(testID("15")),
		OwnerInstanceID: owner, LARMRunID: run, AuthorityEpoch: 1, RuntimeSessionID: sessionID,
		RegistrationID:    supervisorcontract.RegistrationID(testID("16")),
		ProcessInstanceID: supervisorcontract.ProcessInstanceID(testID("17")),
		PID:               41, PGID: 41, ProcessStartIdentity: "test-start", Signal: supervisorcontract.SignalSIGTERM,
		Scope:     supervisorcontract.SignalLeader,
		IssuedAt:  time.Date(2026, 12, 1, 11, 59, 0, 0, time.UTC),
		ExpiresAt: time.Date(2026, 12, 1, 12, 30, 0, 0, time.UTC),
		Nonce:     []byte("01234567890123456789012345678901"),
	}
	auth.AuthorizationDigest = supervisorcontract.ComputeAuthorizationDigest(auth)
	timestamp := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	authorized := supervisorcontract.SignalRecord{SchemaVersion: supervisorcontract.ContractVersion, Authorization: auth, State: supervisorcontract.SignalAuthorized}
	if _, err := store.Commit(RecordInput{
		RecordType: RecordSignalAuthorization, RecordID: testID("18"),
		Timestamp: timestamp, Payload: authorized,
	}); err != nil {
		t.Fatal(err)
	}
	transfer := supervisorcontract.AuthorityTransfer{
		SchemaVersion: supervisorcontract.ContractVersion, TransferID: supervisorcontract.TransferID(testID("19")),
		OwnerInstanceID: owner, PreviousLARMRunID: run, NewLARMRunID: supervisorcontract.LARMRunID(testID("20")),
		PreviousAuthorityEpoch: 1, NewAuthorityEpoch: 2,
		RuntimeSessionID:          supervisorcontract.RuntimeSessionID(testID("21")),
		TransferNonce:             []byte("11234567890123456789012345678901"),
		HistoricalRecordSetDigest: supervisorcontract.CheckpointDigest(supervisorcontract.ComputeFingerprint("test/history", "one")),
		State:                     supervisorcontract.AuthorityTransferPending,
	}
	if _, err := store.Commit(RecordInput{
		RecordType: RecordAuthorityTransfer, RecordID: testID("22"),
		Timestamp: timestamp, Payload: transfer,
	}); err != nil {
		t.Fatal(err)
	}
	attempted := authorized
	attempted.State = supervisorcontract.SignalAttempted
	attempted.AttemptedAt = timestamp
	if _, err := store.Commit(RecordInput{
		RecordType: RecordSignal, RecordID: testID("23"),
		Timestamp: timestamp, Payload: attempted,
	}); !hasContractCode(err, supervisorcontract.ErrTransferPending) {
		t.Fatalf("signal during pending transfer = %v", err)
	}
}

func TestStorePhysicalEvidenceIsHistoricalAndSigned(t *testing.T) {
	store, path := testStore(t, nil)
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	publicKey := privateKey.Public().(ed25519.PublicKey)
	key := supervisorcontract.KeyReference{
		KeyID: "fixture-key", Generation: 1, PublicKey: publicKey,
		NotBefore: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		NotAfter:  time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	manifest := supervisorcontract.TrustManifest{
		SchemaVersion: supervisorcontract.ContractVersion,
		SupervisorID:  supervisorcontract.SupervisorID(testID("1")),
		PolicyVersion: "fixture-policy", ActiveKey: key, StoreGeneration: 1,
		InitialSequence: 1, Integrity: supervisorcontract.IntegrityKnown,
	}
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	if _, err := store.Commit(RecordInput{RecordType: RecordTrustManifest, RecordID: testID("30"), Timestamp: now, Payload: manifest}); err != nil {
		t.Fatal(err)
	}
	processID := supervisorcontract.ProcessInstanceID(testID("31"))
	registrationID := supervisorcontract.RegistrationID(testID("32"))
	attestation := supervisorcontract.PhysicalTerminationAttestation{
		SchemaVersion: supervisorcontract.ContractVersion, EvidenceID: testID("33"),
		Type: supervisorcontract.EvidencePhysicalAttested, Result: supervisorcontract.AttestationSuccess,
		Guarantee: supervisorcontract.LeaderWaitVerified, WitnessID: manifest.SupervisorID,
		WitnessKeyID: key.KeyID, WitnessSequence: 2, RegistrationID: registrationID,
		OwnerInstanceID: supervisorcontract.OwnerInstanceID(testID("34")),
		LARMRunID:       supervisorcontract.LARMRunID(testID("35")), ProcessInstanceID: processID,
		ObservedAt: now, ProcessIdentity: supervisorcontract.ProcessIdentity{
			ProcessInstanceID: processID, PID: 41, PGID: 41, StartIdentity: "test-start",
			Executable: "/test/backend", Verified: true,
		},
		Wait: supervisorcontract.WaitResult{
			Observed: true, Classifiable: true, WaitOwner: manifest.SupervisorID,
			WaitMethod: "fixture-wait", WaitedPID: 41, ProcessAbsent: true, Exited: true,
			ExitCode: intPointer(0), ObservedAt: now,
		},
		ScopeObservation: supervisorcontract.ScopeObservation{
			Mode: supervisorcontract.ScopeLeaderOnly, LeaderWaitVerified: true,
			WaitResultClassifiable: true, Closure: supervisorcontract.LeaderWaitVerified,
		},
		Correlation: supervisorcontract.CorrelationBinding{
			RegistrationID: registrationID, ProcessInstanceID: processID, Version: 1,
			State: supervisorcontract.CorrelationNotBound,
		},
	}
	attestation.RecordDigest = supervisorcontract.ComputeAttestationDigest(attestation)
	attestation.Signature = ed25519.Sign(privateKey, supervisorcontract.AttestationSigningBytes(attestation))
	if _, err := store.Commit(RecordInput{
		RecordType: RecordPhysicalTermination, RecordID: testID("36"), Timestamp: now, Payload: attestation,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	got, err := reopened.Evidence(attestation.EvidenceID)
	if err != nil || got.RecordDigest != attestation.RecordDigest {
		t.Fatalf("historical evidence = %+v, %v", got, err)
	}
}

func hasContractCode(err error, code supervisorcontract.ErrorCode) bool {
	var storeErr *Error
	return errors.As(err, &storeErr) && storeErr.Code == code
}

func intPointer(value int) *int { return &value }
