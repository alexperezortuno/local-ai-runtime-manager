package supervisor

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
	"local-ai-runtime/internal/supervisorcontract"
	"local-ai-runtime/internal/supervisoripc"
)

const criticalHelperEnv = "LARM_CRITICAL_RECOVERY_HELPER"

type criticalClientInput struct {
	Action            string                               `json:"action"`
	Output            string                               `json:"output"`
	Socket            string                               `json:"socket"`
	Owner             supervisorcontract.OwnerInstanceID   `json:"owner"`
	Run               supervisorcontract.LARMRunID         `json:"run"`
	Session           supervisorcontract.RuntimeSessionID  `json:"session"`
	BackendPath       string                               `json:"backend_path"`
	BackendDigest     supervisorcontract.ExecutableDigest  `json:"backend_digest"`
	Epoch             supervisorcontract.AuthorityEpoch    `json:"epoch"`
	RegistrationID    supervisorcontract.RegistrationID    `json:"registration_id"`
	ProcessInstanceID supervisorcontract.ProcessInstanceID `json:"process_instance_id"`
	ProcessIdentity   supervisorcontract.ProcessIdentity   `json:"process_identity"`
}

type criticalClientOutput struct {
	Epoch          supervisorcontract.AuthorityEpoch    `json:"epoch"`
	NewEpoch       supervisorcontract.AuthorityEpoch    `json:"new_epoch"`
	RegistrationID supervisorcontract.RegistrationID    `json:"registration_id"`
	ProcessID      supervisorcontract.ProcessInstanceID `json:"process_instance_id"`
	Identity       supervisorcontract.ProcessIdentity   `json:"identity"`
	StaleRejected  bool                                 `json:"stale_rejected"`
	SignalAccepted bool                                 `json:"signal_accepted"`
	WaitObserved   bool                                 `json:"wait_observed"`
	EvidenceCount  int                                  `json:"evidence_count"`
	Error          string                               `json:"error,omitempty"`
}

type criticalProcessReply struct {
	PID           int64  `json:"pid"`
	PGID          int64  `json:"pgid"`
	StartIdentity string `json:"start_identity"`
	WaitObserved  bool   `json:"wait_observed"`
	EvidenceCount int    `json:"evidence_count"`
}

func TestMain(m *testing.M) {
	switch os.Getenv(criticalHelperEnv) {
	case "backend":
		select {}
	case "supervisor":
		os.Exit(runCriticalSupervisor())
	case "client":
		os.Exit(runCriticalClient())
	default:
		os.Exit(m.Run())
	}
}

func TestCriticalAuthorityRecoveryAfterClientSIGKILL(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("LARM-006.6.V2.3.5a is macOS-only; Linux validation is deferred")
	}

	cfg := testConfig(t)
	socketDir := filepath.Join("/tmp", "larm-critical-"+criticalUUID(t))
	if err := os.Mkdir(socketDir, 0700); err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(socketDir)
	cfg.SocketPath = filepath.Join(socketDir, "supervisor.sock")
	defer os.Remove(cfg.SocketPath)
	backendPath, err := filepath.Abs(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	backendDigest, err := executableDigest(backendPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ExecutableAllowlist = []ExecutableRule{{ID: "critical-backend", Path: backendPath, Digests: []supervisorcontract.ExecutableDigest{backendDigest}, Args: [][]string{{backendPath}}}}
	cfg.EnvironmentAllowlist = []string{criticalHelperEnv}
	cfg.WorkingDirectoryAllowlist = []string{"/tmp"}
	if err := Provision(cfg); err != nil {
		t.Fatal(err)
	}

	supervisorProc := startCriticalSupervisor(t, cfg)
	defer stopCriticalProcess(supervisorProc)

	oldRun := criticalUUID(t)
	oldSession := criticalUUID(t)
	initialOutput := filepath.Join(t.TempDir(), "initial.json")
	oldClient := startCriticalClient(t, criticalClientInput{
		Action: "initial", Output: initialOutput, Socket: cfg.SocketPath,
		Owner: cfg.OwnerInstanceID, Run: supervisorcontract.LARMRunID(oldRun),
		Session:     supervisorcontract.RuntimeSessionID(oldSession),
		BackendPath: backendPath, BackendDigest: backendDigest,
	})
	defer stopCriticalProcess(oldClient)
	initial := waitCriticalOutput(t, oldClient, initialOutput, 10*time.Second)
	if initial.Epoch == 0 || initial.ProcessID == "" || initial.Identity.PID <= 0 {
		t.Fatalf("initial client did not establish authority and backend: %+v", initial)
	}
	defer killCriticalPID(initial.Identity.PID)

	if err := oldClient.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	if err := oldClient.Wait(); err == nil {
		t.Fatal("client unexpectedly survived SIGKILL")
	}
	if err := syscall.Kill(int(initial.Identity.PID), 0); err != nil {
		t.Fatalf("backend did not survive client SIGKILL: %v", err)
	}
	status := criticalStatus(t, cfg.SocketPath, cfg.OwnerInstanceID)
	if status["active_processes"].(float64) != 1 {
		t.Fatalf("supervisor lost backend after client SIGKILL: %#v", status)
	}

	newRun := criticalUUID(t)
	newSession := criticalUUID(t)
	recoveryOutput := filepath.Join(t.TempDir(), "recovery.json")
	recoveryClient := startCriticalClient(t, criticalClientInput{
		Action: "recover", Output: recoveryOutput, Socket: cfg.SocketPath,
		Owner: cfg.OwnerInstanceID, Run: supervisorcontract.LARMRunID(newRun),
		Session: supervisorcontract.RuntimeSessionID(newSession),
		Epoch:   initial.Epoch, RegistrationID: initial.RegistrationID,
		ProcessInstanceID: initial.ProcessID, ProcessIdentity: initial.Identity,
	})
	defer stopCriticalProcess(recoveryClient)
	recovered := waitCriticalOutput(t, recoveryClient, recoveryOutput, 15*time.Second)
	if err := recoveryClient.Wait(); err != nil {
		t.Fatalf("recovery client failed: %v", err)
	}
	if recovered.NewEpoch != initial.Epoch+1 {
		t.Fatalf("authority epoch did not increment: old=%d new=%d", initial.Epoch, recovered.NewEpoch)
	}
	if !recovered.StaleRejected {
		t.Fatal("authorization from previous epoch was accepted")
	}
	if !recovered.SignalAccepted || !recovered.WaitObserved || recovered.EvidenceCount != 1 {
		t.Fatalf("new client did not complete physical termination: %+v", recovered)
	}

	stopCriticalProcess(supervisorProc)
	supervisorProc = nil

	first, err := Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	state, err := first.Store().State()
	if err != nil {
		_ = first.Close()
		t.Fatal(err)
	}
	if len(state.Signals) != 1 {
		_ = first.Close()
		t.Fatalf("stale authorization created a durable signal record: %d", len(state.Signals))
	}
	for _, record := range state.Signals {
		if record.Authorization.AuthorityEpoch != recovered.NewEpoch ||
			record.Authorization.Signal != supervisorcontract.SignalSIGTERM ||
			!record.Syscall.Attempted || !record.Syscall.Succeeded {
			_ = first.Close()
			t.Fatalf("physical SIGTERM record is incomplete: %+v", record)
		}
	}
	if len(state.Evidence) != 1 {
		_ = first.Close()
		t.Fatalf("physical evidence count = %d", len(state.Evidence))
	}
	var evidence supervisorcontract.PhysicalTerminationAttestation
	for _, value := range state.Evidence {
		evidence = value
	}
	if err := supervisorcontract.ValidatePhysicalTerminationAttestation(evidence, state.TrustManifest.ActiveKey.PublicKey); err != nil {
		_ = first.Close()
		t.Fatalf("original evidence is not valid: %v", err)
	}
	original := evidence
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	supervisorProc = startCriticalSupervisor(t, cfg)
	defer stopCriticalProcess(supervisorProc)
	response, err := (supervisoripc.Client{Path: cfg.SocketPath, MaxFrame: cfg.IPCLimits.MaxFrameBytes, Timeout: 5 * time.Second}).Call(context.Background(), supervisoripc.Envelope{
		ProtocolVersion: supervisoripc.ProtocolVersion, MessageType: supervisoripc.RequestMessage,
		IPCRequestID: supervisorcontract.IPCRequestID(criticalUUID(t)), Operation: "GET_EVIDENCE",
		Payload: mustCriticalJSON(map[string]string{"evidence_id": original.EvidenceID}),
	})
	if err != nil {
		t.Fatal(err)
	}
	var afterRestart supervisorcontract.PhysicalTerminationAttestation
	if err := json.Unmarshal(response.Payload, &afterRestart); err != nil {
		t.Fatal(err)
	}
	if afterRestart.EvidenceID != original.EvidenceID ||
		afterRestart.RecordDigest != original.RecordDigest ||
		string(afterRestart.Signature) != string(original.Signature) {
		t.Fatalf("evidence changed after supervisor restart: before=%+v after=%+v", original, afterRestart)
	}
}

func runCriticalSupervisor() int {
	cfgPath := os.Getenv("LARM_CRITICAL_CONFIG")
	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	s, err := Open(cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer s.Close()
	server, err := supervisoripc.NewServer(cfg.SocketPath, s, cfg.IPCLimits.MaxFrameBytes, cfg.IPCLimits.MaxConnections)
	if err != nil || server.Listen() != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer server.Close()
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM)
	<-signals
	return 0
}

func runCriticalClient() int {
	data, err := os.ReadFile(os.Getenv("LARM_CRITICAL_INPUT"))
	if err != nil {
		return 1
	}
	var input criticalClientInput
	if err := json.Unmarshal(data, &input); err != nil {
		return 1
	}
	var output criticalClientOutput
	if input.Action == "initial" {
		output, err = runCriticalInitialClient(input)
	} else {
		output, err = runCriticalRecoveryClient(input)
	}
	if err != nil {
		output.Error = err.Error()
	}
	_ = os.WriteFile(input.Output, mustCriticalJSON(output), 0600)
	if err != nil {
		return 1
	}
	if input.Action == "initial" {
		select {}
	}
	return 0
}

func runCriticalInitialClient(input criticalClientInput) (criticalClientOutput, error) {
	nonce := criticalNonce()
	helloPayload, err := criticalHello(input, nonce)
	if err != nil {
		return criticalClientOutput{}, fmt.Errorf("hello: %w", err)
	}
	payload, err := criticalCall(input, "ACQUIRE_AUTHORITY", map[string]any{
		"historical_record_set_digest": supervisorcontract.CheckpointDigest(supervisorcontract.ComputeFingerprint("critical-history", "1")),
	})
	if err != nil {
		return criticalClientOutput{}, fmt.Errorf("acquire authority: %w", err)
	}
	var acquired struct {
		Epoch supervisorcontract.AuthorityEpoch `json:"authority_epoch"`
	}
	if err := json.Unmarshal(payload, &acquired); err != nil {
		return criticalClientOutput{}, err
	}
	registrationID := supervisorcontract.RegistrationID(criticalUUIDValue())
	processID := supervisorcontract.ProcessInstanceID(criticalUUIDValue())
	scope := supervisorcontract.ScopePolicy{Mode: supervisorcontract.OBSERVED, ExplicitOptIn: true, PolicyVersion: "scope-v1", RequireEnumeration: true}
	spec := supervisorcontract.SpawnSpec{
		SchemaVersion: supervisorcontract.SpawnSpecVersion, ExecutableID: "critical-backend",
		ExecutablePath: input.BackendPath, ExecutableDigest: input.BackendDigest,
		ArgumentVector: []string{input.BackendPath}, Environment: map[string]string{criticalHelperEnv: "backend"},
		WorkingDirectory: "/tmp", ConfigFingerprint: supervisorcontract.ComputeConfigFingerprint("critical-recovery"),
		PolicyVersion: "test-policy", Scope: scope,
	}
	spec.SpawnSpecDigest = supervisorcontract.ComputeSpawnSpecDigest(spec)
	registration := supervisorcontract.SpawnRegistration{
		SchemaVersion: supervisorcontract.ContractVersion, RegistrationID: registrationID,
		OwnerInstanceID: input.Owner, LARMRunID: input.Run, SupervisorID: supervisorcontract.SupervisorID("00000000-0000-4000-8000-000000000001"),
		ProcessInstanceID: processID, SpawnSpecDigest: spec.SpawnSpecDigest,
	}
	// The supervisor instance is learned from HELLO so registration is bound to
	// the actual serving process, not to a fixture value.
	var hello struct {
		SupervisorInstanceID supervisorcontract.SupervisorInstanceID `json:"supervisor_instance_id"`
	}
	if err := json.Unmarshal(helloPayload, &hello); err != nil {
		return criticalClientOutput{}, err
	}
	registration.SupervisorInstanceID = hello.SupervisorInstanceID
	metadata := supervisorcontract.PersistableSpawnMetadata{
		SchemaVersion: supervisorcontract.SpawnSpecVersion, ExecutableID: spec.ExecutableID,
		ExecutableDigest: spec.ExecutableDigest, ConfigFingerprint: spec.ConfigFingerprint,
		PolicyVersion: spec.PolicyVersion, Scope: spec.Scope, ArgumentCount: len(spec.ArgumentVector),
	}
	if _, err := criticalCall(input, "REGISTER", map[string]any{"registration": registration, "metadata": metadata}); err != nil {
		return criticalClientOutput{}, fmt.Errorf("register: %w", err)
	}
	if _, err := criticalCall(input, "SPAWN", map[string]any{
		"registration_id": registrationID, "process_instance_id": processID, "spec": spec,
	}); err != nil {
		return criticalClientOutput{}, fmt.Errorf("spawn: %w", err)
	}
	processPayload, err := criticalCall(input, "GET_PROCESS", map[string]any{"process_instance_id": processID})
	if err != nil {
		return criticalClientOutput{}, fmt.Errorf("get process: %w", err)
	}
	var process criticalProcessReply
	if err := json.Unmarshal(processPayload, &process); err != nil {
		return criticalClientOutput{}, err
	}
	return criticalClientOutput{
		Epoch: acquired.Epoch, RegistrationID: registrationID, ProcessID: processID,
		Identity: supervisorcontract.ProcessIdentity{ProcessInstanceID: processID, PID: process.PID, PGID: process.PGID, StartIdentity: process.StartIdentity, Verified: true},
	}, nil
}

func runCriticalRecoveryClient(input criticalClientInput) (criticalClientOutput, error) {
	nonce := criticalNonce()
	if _, err := criticalHello(input, nonce); err != nil {
		return criticalClientOutput{}, fmt.Errorf("hello: %w", err)
	}
	payload, err := criticalCall(input, "BEGIN_AUTHORITY_TRANSFER", map[string]any{
		"transfer": map[string]any{
			"HistoricalRecordSetDigest": supervisorcontract.CheckpointDigest(supervisorcontract.ComputeFingerprint("critical-history", "1")),
		},
	})
	if err != nil {
		status, _ := criticalCall(input, "GET_STATUS", nil)
		return criticalClientOutput{}, fmt.Errorf("begin authority transfer: %w (status=%s)", err, status)
	}
	var transfer supervisorcontract.AuthorityTransfer
	if err := json.Unmarshal(payload, &transfer); err != nil {
		return criticalClientOutput{}, err
	}
	if _, err := criticalCall(input, "COMPLETE_AUTHORITY_TRANSFER", map[string]any{"transfer": transfer}); err != nil {
		return criticalClientOutput{}, fmt.Errorf("complete authority transfer: %w", err)
	}
	now := time.Now().UTC()
	stale := criticalAuthorization(input, input.Epoch, now, criticalUUIDValue())
	if _, err := criticalCall(input, "SIGNAL", map[string]any{"authorization": stale}); err == nil {
		return criticalClientOutput{}, errors.New("stale epoch authorization was accepted")
	}
	current := input.Epoch + 1
	fresh := criticalAuthorization(input, current, now, criticalUUIDValue())
	if _, err := criticalCall(input, "SIGNAL", map[string]any{"authorization": fresh}); err != nil {
		return criticalClientOutput{}, fmt.Errorf("signal: %w", err)
	}
	var process criticalProcessReply
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		payload, err = criticalCall(input, "GET_PROCESS", map[string]any{"process_instance_id": input.ProcessInstanceID})
		if err == nil && json.Unmarshal(payload, &process) == nil && process.WaitObserved && process.EvidenceCount == 1 {
			return criticalClientOutput{NewEpoch: current, StaleRejected: true, SignalAccepted: true, WaitObserved: true, EvidenceCount: process.EvidenceCount}, nil
		}
		time.Sleep(25 * time.Millisecond)
	}
	return criticalClientOutput{}, errors.New("supervisor did not publish wait and evidence")
}

func criticalAuthorization(input criticalClientInput, epoch supervisorcontract.AuthorityEpoch, now time.Time, id string) supervisorcontract.SignalAuthorization {
	auth := supervisorcontract.SignalAuthorization{
		SchemaVersion: supervisorcontract.ContractVersion, AuthorizationID: supervisorcontract.AuthorizationID(id),
		OwnerInstanceID: input.Owner, LARMRunID: input.Run, AuthorityEpoch: epoch, RuntimeSessionID: input.Session,
		RegistrationID: input.RegistrationID, ProcessInstanceID: input.ProcessInstanceID,
		PID: input.ProcessIdentity.PID, PGID: input.ProcessIdentity.PGID, ProcessStartIdentity: input.ProcessIdentity.StartIdentity,
		Signal: supervisorcontract.SignalSIGTERM, Scope: supervisorcontract.SignalLeader,
		IssuedAt: now, ExpiresAt: now.Add(time.Minute), Nonce: criticalNonce(),
	}
	auth.AuthorizationDigest = supervisorcontract.ComputeAuthorizationDigest(auth)
	return auth
}

func criticalHello(input criticalClientInput, nonce []byte) ([]byte, error) {
	return criticalCallWithNonce(input, supervisoripc.Hello, "", nil, nonce)
}

func criticalCall(input criticalClientInput, operation string, payload any) ([]byte, error) {
	return criticalCallWithNonce(input, supervisoripc.RequestMessage, operation, payload, nil)
}

func criticalCallWithNonce(input criticalClientInput, typ supervisoripc.MessageType, operation string, payload any, nonce []byte) ([]byte, error) {
	id := criticalUUIDValue()
	env := supervisoripc.Envelope{
		ProtocolVersion: supervisoripc.ProtocolVersion, MessageType: typ, IPCRequestID: supervisorcontract.IPCRequestID(id),
		RuntimeSessionID: input.Session, OwnerInstanceID: input.Owner, LARMRunID: input.Run, SessionNonce: nonce,
		Operation: operation,
	}
	if payload != nil {
		env.Payload = mustCriticalJSON(payload)
	}
	response, err := (supervisoripc.Client{Path: input.Socket, MaxFrame: 1 << 20, Timeout: 5 * time.Second}).Call(context.Background(), env)
	if err != nil {
		return nil, err
	}
	return response.Payload, nil
}

func startCriticalSupervisor(t *testing.T, cfg Config) *exec.Cmd {
	t.Helper()
	configPath := filepath.Join(filepath.Dir(cfg.SocketPath), "critical-supervisor.json")
	data, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(configPath); err != nil {
		t.Fatalf("critical supervisor config cannot be reloaded: %v", err)
	}
	cmd := exec.Command(os.Args[0])
	var log bytes.Buffer
	cmd.Stdout, cmd.Stderr = &log, &log
	cmd.Env = append(os.Environ(), criticalHelperEnv+"=supervisor", "LARM_CRITICAL_CONFIG="+configPath)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		if _, err := os.Stat(cfg.SocketPath); err == nil {
			if _, err := criticalStatusCall(cfg.SocketPath, cfg.OwnerInstanceID); err == nil {
				return cmd
			} else {
				lastErr = err
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	t.Fatalf("supervisor helper did not become ready: %v; log=%s", lastErr, log.String())
	return nil
}

func startCriticalClient(t *testing.T, input criticalClientInput) *exec.Cmd {
	t.Helper()
	inputPath := filepath.Join(filepath.Dir(input.Output), "input.json")
	if err := os.WriteFile(inputPath, mustCriticalJSON(input), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), criticalHelperEnv+"=client", "LARM_CRITICAL_INPUT="+inputPath)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	return cmd
}

func waitCriticalOutput(t *testing.T, cmd *exec.Cmd, output string, timeout time.Duration) criticalClientOutput {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(output)
		if err == nil {
			var result criticalClientOutput
			if err := json.Unmarshal(data, &result); err != nil {
				time.Sleep(10 * time.Millisecond)
				continue
			}
			if result.Error != "" {
				t.Fatalf("client helper failed: %s", result.Error)
			}
			return result
		}
		if cmd.ProcessState != nil {
			t.Fatalf("client helper exited before writing output")
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("client helper did not write output")
	return criticalClientOutput{}
}

func stopCriticalProcess(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil || cmd.ProcessState != nil {
		return
	}
	_ = cmd.Process.Signal(syscall.SIGTERM)
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		<-done
	}
}

func killCriticalPID(pid int64) {
	if pid <= 0 {
		return
	}
	if err := syscall.Kill(int(pid), 0); err == nil {
		_ = syscall.Kill(int(pid), syscall.SIGKILL)
	}
}

func criticalStatus(t *testing.T, socket string, owner supervisorcontract.OwnerInstanceID) map[string]any {
	t.Helper()
	status, err := criticalStatusCall(socket, owner)
	if err != nil {
		t.Fatal(err)
	}
	return status
}

func criticalStatusCall(socket string, owner supervisorcontract.OwnerInstanceID) (map[string]any, error) {
	response, err := (supervisoripc.Client{Path: socket, MaxFrame: 1 << 20, Timeout: 5 * time.Second}).Call(context.Background(), supervisoripc.Envelope{
		ProtocolVersion: supervisoripc.ProtocolVersion, MessageType: supervisoripc.RequestMessage,
		IPCRequestID: supervisorcontract.IPCRequestID(criticalUUIDValue()), Operation: "GET_STATUS",
		OwnerInstanceID: owner,
	})
	if err != nil {
		return nil, err
	}
	var status map[string]any
	return status, json.Unmarshal(response.Payload, &status)
}

func criticalNonce() []byte {
	nonce := make([]byte, 32)
	_, _ = rand.Read(nonce)
	return nonce
}

func criticalUUID(t *testing.T) string {
	t.Helper()
	id, err := supervisorcontract.NewUUIDv4()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func criticalUUIDValue() string {
	id, _ := supervisorcontract.NewUUIDv4()
	return id
}

func mustCriticalJSON(value any) []byte {
	data, _ := json.Marshal(value)
	return data
}
