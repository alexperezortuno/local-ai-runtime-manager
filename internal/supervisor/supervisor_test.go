package supervisor

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"local-ai-runtime/internal/supervisorcontract"
	"local-ai-runtime/internal/supervisorstore"
)

func testConfig(t *testing.T) Config {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return Config{
		SupervisorID:      supervisorcontract.SupervisorID("00000000-0000-4000-8000-000000000001"),
		OwnerInstanceID:   supervisorcontract.OwnerInstanceID("00000000-0000-4000-8000-000000000002"),
		SocketPath:        filepath.Join(dir, "supervisor.sock"),
		StorePath:         filepath.Join(dir, "store"),
		TrustManifestPath: filepath.Join(dir, "trust.json"),
		SigningKeyPath:    filepath.Join(dir, "key.json"),
		PolicyVersion:     "test-policy",
		Scope:             ScopeConfig{Mode: supervisorcontract.OBSERVED, ExplicitOptIn: true, PolicyVersion: "scope-v1", RequireEnumeration: true},
		IPCLimits:         IPCLimits{MaxConnections: 2, MaxFrameBytes: 1 << 20, MaxInFlight: 2},
		OutputCapture:     OutputLimits{MaxBytes: 1024},
	}
}

func TestProvisionIsExplicitAndIdentityIsStable(t *testing.T) {
	cfg := testConfig(t)
	if err := Provision(cfg); err != nil {
		t.Fatal(err)
	}
	if err := Provision(cfg); err == nil {
		t.Fatal("duplicate provisioning was accepted")
	}
	first, err := Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	firstID := first.InstanceID()
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	second, err := Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if second.ID() != cfg.SupervisorID || second.InstanceID() == firstID {
		t.Fatal("stable or per-run identity invariant failed")
	}
	state, err := second.Store().State()
	if err != nil {
		t.Fatal(err)
	}
	if state.TrustManifest == nil || state.SupervisorID != cfg.SupervisorID {
		t.Fatal("trust identity was not durable")
	}
}

func TestServeDoesNotCreateMissingStore(t *testing.T) {
	cfg := testConfig(t)
	if _, err := Open(cfg); !errors.Is(err, supervisorstore.ErrNotFound) {
		t.Fatalf("missing Store error = %v", err)
	}
}

func TestActiveProcessesExcludesCompletedChildren(t *testing.T) {
	completed := make(chan struct{})
	close(completed)
	live := make(chan struct{})
	s := &Supervisor{
		mu: newSyncMutex(),
		processes: map[supervisorcontract.ProcessInstanceID]*processRecord{
			"completed": {waitDone: completed},
			"live":      {waitDone: live},
		},
	}
	if got := s.ActiveProcesses(); got != 1 {
		t.Fatalf("active processes = %d, want 1", got)
	}
}

func TestOwnedSubprocessWaitAndAttestation(t *testing.T) {
	cfg := testConfig(t)
	executable := "/usr/bin/true"
	if _, err := os.Stat(executable); err != nil {
		t.Skip("controlled subprocess helper is unavailable")
	}
	digest, err := executableDigest(executable)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ExecutableAllowlist = []ExecutableRule{{ID: "true", Path: executable, Digests: []supervisorcontract.ExecutableDigest{digest}, Args: [][]string{{executable}}}}
	cfg.WorkingDirectoryAllowlist = []string{"/tmp"}
	if err := Provision(cfg); err != nil {
		t.Fatal(err)
	}
	s, err := Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if s != nil {
			_ = s.Close()
		}
	}()
	owner, run, session, registration, process := cfg.OwnerInstanceID,
		supervisorcontract.OwnerInstanceID("00000000-0000-4000-8000-000000000003"),
		supervisorcontract.RuntimeSessionID("00000000-0000-4000-8000-000000000004"),
		supervisorcontract.RegistrationID("00000000-0000-4000-8000-000000000005"),
		supervisorcontract.ProcessInstanceID("00000000-0000-4000-8000-000000000006")
	_ = owner
	nonce := make([]byte, 32)
	if err := s.OpenSession(SessionRequest{OwnerInstanceID: cfg.OwnerInstanceID, LARMRunID: supervisorcontract.LARMRunID(run), RuntimeSessionID: session, SessionNonce: nonce, ExpiresAt: time.Now().UTC().Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AcquireAuthority(cfg.OwnerInstanceID, supervisorcontract.LARMRunID(run), session, supervisorcontract.CheckpointDigest(supervisorcontract.ComputeFingerprint("history", "1"))); err != nil {
		t.Fatal(err)
	}
	scope := supervisorcontract.ScopePolicy{Mode: supervisorcontract.OBSERVED, ExplicitOptIn: true, PolicyVersion: "scope-v1", RequireEnumeration: true}
	spec := supervisorcontract.SpawnSpec{SchemaVersion: supervisorcontract.SpawnSpecVersion, ExecutableID: "true", ExecutablePath: executable, ExecutableDigest: digest, ArgumentVector: []string{executable}, WorkingDirectory: "/tmp", ConfigFingerprint: supervisorcontract.ComputeConfigFingerprint("test"), PolicyVersion: cfg.PolicyVersion, Scope: scope}
	spec.SpawnSpecDigest = supervisorcontract.ComputeSpawnSpecDigest(spec)
	reg := supervisorcontract.SpawnRegistration{SchemaVersion: supervisorcontract.ContractVersion, RegistrationID: registration, OwnerInstanceID: cfg.OwnerInstanceID, LARMRunID: supervisorcontract.LARMRunID(run), SupervisorID: cfg.SupervisorID, SupervisorInstanceID: s.InstanceID(), ProcessInstanceID: process, SpawnSpecDigest: spec.SpawnSpecDigest}
	meta := supervisorcontract.PersistableSpawnMetadata{SchemaVersion: supervisorcontract.SpawnSpecVersion, ExecutableID: spec.ExecutableID, ExecutableDigest: spec.ExecutableDigest, ConfigFingerprint: spec.ConfigFingerprint, PolicyVersion: spec.PolicyVersion, Scope: spec.Scope, ArgumentCount: len(spec.ArgumentVector)}
	if err := s.Register(cfg.OwnerInstanceID, supervisorcontract.LARMRunID(run), session, reg, meta); err != nil {
		t.Fatal(err)
	}
	if err := s.Spawn(cfg.OwnerInstanceID, supervisorcontract.LARMRunID(run), session, registration, process, spec); err != nil {
		t.Fatal(err)
	}
	if !s.WaitFor(process, 5*time.Second) {
		t.Fatal("owned child was not waited")
	}
	state, err := s.Store().State()
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Evidence) != 1 {
		t.Fatalf("durable physical evidence count = %d", len(state.Evidence))
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = nil
	restarted, err := Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	recovered, err := restarted.GetProcess(process)
	if err != nil {
		t.Fatal(err)
	}
	if recovered["wait_observed"] != true || recovered["evidence_id"] == "" {
		t.Fatalf("durable process evidence was not exposed after restart: %+v", recovered)
	}
}
