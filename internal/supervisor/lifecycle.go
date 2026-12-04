package supervisor

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"syscall"
	"time"

	"local-ai-runtime/internal/supervisorcontract"
	"local-ai-runtime/internal/supervisorstore"
)

type SessionRequest struct {
	OwnerInstanceID  supervisorcontract.OwnerInstanceID
	LARMRunID        supervisorcontract.LARMRunID
	RuntimeSessionID supervisorcontract.RuntimeSessionID
	SessionNonce     []byte
	ProtocolVersion  string
	ExpiresAt        time.Time
}

func (s *Supervisor) OpenSession(req SessionRequest) error {
	now := time.Now().UTC()
	if req.ProtocolVersion == "" {
		req.ProtocolVersion = "1"
	}
	session := supervisorcontract.RuntimeSession{SchemaVersion: supervisorcontract.ContractVersion,
		RuntimeSessionID: req.RuntimeSessionID, OwnerInstanceID: req.OwnerInstanceID, LARMRunID: req.LARMRunID,
		SessionNonce: append([]byte(nil), req.SessionNonce...), ProtocolVersion: req.ProtocolVersion,
		State: supervisorcontract.SessionActive, CreatedAt: now, ExpiresAt: req.ExpiresAt}
	if err := supervisorcontract.ValidateRuntimeSession(session, now); err != nil {
		return err
	}
	if req.OwnerInstanceID != s.cfg.OwnerInstanceID {
		return errors.New("owner instance is not authorized by supervisor configuration")
	}
	state, err := s.store.State()
	if err != nil {
		return err
	}
	if _, exists := state.Sessions[req.RuntimeSessionID]; exists {
		return errors.New("runtime session ID has already been used")
	}
	id, err := supervisorcontract.NewUUIDv4()
	if err != nil {
		return err
	}
	_, err = s.store.Commit(supervisorstore.RecordInput{RecordType: supervisorstore.RecordRuntimeSession, RecordID: id, Timestamp: now, Payload: session})
	return err
}

func (s *Supervisor) AcquireAuthority(owner supervisorcontract.OwnerInstanceID, run supervisorcontract.LARMRunID, session supervisorcontract.RuntimeSessionID, historical supervisorcontract.CheckpointDigest) (supervisorcontract.AuthorityEpoch, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.store.State()
	if err != nil {
		return 0, err
	}
	if owner != s.cfg.OwnerInstanceID {
		return 0, errors.New("owner instance is not authorized by supervisor configuration")
	}
	if state.Authority != nil && state.Authority.State == supervisorcontract.AuthorityActive {
		if state.Authority.ActiveLARMRunID == run && state.Authority.ActiveRuntimeSessionID == session {
			return state.Authority.AuthorityEpoch, nil
		}
		return 0, errors.New("runtime authority is already active")
	}
	if state.Authority != nil && state.Authority.State == supervisorcontract.AuthorityTransferPending {
		return 0, errors.New("authority transfer is pending and must be completed cooperatively")
	}
	currentEpoch := supervisorcontract.AuthorityEpoch(0)
	previous := supervisorcontract.LARMRunID("")
	if state.Authority != nil {
		currentEpoch, previous = state.Authority.AuthorityEpoch, state.Authority.ActiveLARMRunID
	}
	transferID, _ := supervisorcontract.NewUUIDv4()
	nonce := make([]byte, 32)
	if _, err := randRead(nonce); err != nil {
		return 0, err
	}
	t := supervisorcontract.AuthorityTransfer{SchemaVersion: supervisorcontract.ContractVersion, TransferID: supervisorcontract.TransferID(transferID),
		OwnerInstanceID: owner, NewLARMRunID: run, PreviousLARMRunID: previous, PreviousAuthorityEpoch: currentEpoch,
		NewAuthorityEpoch: currentEpoch + 1, RuntimeSessionID: session, TransferNonce: nonce, HistoricalRecordSetDigest: historical, State: supervisorcontract.AuthorityTransferPending}
	if err := s.commit(supervisorstore.RecordAuthorityTransfer, t); err != nil {
		return 0, err
	}
	t.State = supervisorcontract.AuthorityActive
	if err := s.commit(supervisorstore.RecordAuthorityTransfer, t); err != nil {
		return 0, err
	}
	return t.NewAuthorityEpoch, nil
}

func (s *Supervisor) BeginAuthorityTransfer(owner supervisorcontract.OwnerInstanceID, run supervisorcontract.LARMRunID, session supervisorcontract.RuntimeSessionID, historical supervisorcontract.CheckpointDigest) (supervisorcontract.AuthorityTransfer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.store.State()
	if err != nil {
		return supervisorcontract.AuthorityTransfer{}, err
	}
	if owner != s.cfg.OwnerInstanceID || state.Authority == nil || state.Authority.State != supervisorcontract.AuthorityActive {
		return supervisorcontract.AuthorityTransfer{}, errors.New("active cooperative authority is required")
	}
	if state.Authority.ActiveLARMRunID == run {
		return supervisorcontract.AuthorityTransfer{}, errors.New("new run must differ from active run")
	}
	id, _ := supervisorcontract.NewUUIDv4()
	nonce := make([]byte, 32)
	if _, err := randRead(nonce); err != nil {
		return supervisorcontract.AuthorityTransfer{}, err
	}
	t := supervisorcontract.AuthorityTransfer{SchemaVersion: supervisorcontract.ContractVersion, TransferID: supervisorcontract.TransferID(id),
		OwnerInstanceID: owner, NewLARMRunID: run, PreviousLARMRunID: state.Authority.ActiveLARMRunID,
		PreviousAuthorityEpoch: state.Authority.AuthorityEpoch, NewAuthorityEpoch: state.Authority.AuthorityEpoch + 1,
		RuntimeSessionID: session, TransferNonce: nonce, HistoricalRecordSetDigest: historical, State: supervisorcontract.AuthorityTransferPending}
	return t, s.commit(supervisorstore.RecordAuthorityTransfer, t)
}

func (s *Supervisor) CompleteAuthorityTransfer(t supervisorcontract.AuthorityTransfer) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t.State = supervisorcontract.AuthorityActive
	return s.commit(supervisorstore.RecordAuthorityTransfer, t)
}

func (s *Supervisor) commit(kind supervisorstore.RecordType, payload any) error {
	id, err := supervisorcontract.NewUUIDv4()
	if err != nil {
		return err
	}
	_, err = s.store.Commit(supervisorstore.RecordInput{RecordType: kind, RecordID: id, Timestamp: time.Now().UTC(), Payload: payload})
	return err
}

func (s *Supervisor) Register(owner supervisorcontract.OwnerInstanceID, run supervisorcontract.LARMRunID, session supervisorcontract.RuntimeSessionID, reg supervisorcontract.SpawnRegistration, metadata supervisorcontract.PersistableSpawnMetadata) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.authorizeLocked(owner, run, session); err != nil {
		return err
	}
	if reg.SupervisorID != s.cfg.SupervisorID || reg.SupervisorInstanceID != s.instanceID {
		return errors.New("registration is not for this supervisor instance")
	}
	reg.State = supervisorcontract.RegistrationRegistering
	if err := s.commit(supervisorstore.RecordSpawnRegistration, reg); err != nil {
		return err
	}
	reg.State = supervisorcontract.RegistrationRegistered
	if err := s.commit(supervisorstore.RecordSpawnRegistration, reg); err != nil {
		return err
	}
	metadata.SchemaVersion = supervisorcontract.SpawnSpecVersion
	return s.commit(supervisorstore.RecordSpawnMetadata, metadata)
}

func (s *Supervisor) authorizeLocked(owner supervisorcontract.OwnerInstanceID, run supervisorcontract.LARMRunID, session supervisorcontract.RuntimeSessionID) error {
	state, err := s.store.State()
	if err != nil {
		return err
	}
	if state.Authority == nil {
		return errors.New("runtime authority is not established")
	}
	if state.Authority.OwnerInstanceID != owner || state.Authority.ActiveLARMRunID != run || state.Authority.ActiveRuntimeSessionID != session || state.Authority.State != supervisorcontract.AuthorityActive {
		return errors.New("runtime session is not the active authority")
	}
	if owner != s.cfg.OwnerInstanceID {
		return errors.New("owner instance is not authorized")
	}
	return nil
}

func executableDigest(path string) (supervisorcontract.ExecutableDigest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return supervisorcontract.ExecutableDigest("sha256:" + hex.EncodeToString(sum[:])), nil
}

func (s *Supervisor) Spawn(owner supervisorcontract.OwnerInstanceID, run supervisorcontract.LARMRunID, session supervisorcontract.RuntimeSessionID, regID supervisorcontract.RegistrationID, processID supervisorcontract.ProcessInstanceID, spec supervisorcontract.SpawnSpec) error {
	s.mu.Lock()
	if err := s.authorizeLocked(owner, run, session); err != nil {
		s.mu.Unlock()
		return err
	}
	capabilities := supervisorcontract.PlatformCapabilities{OS: runtimeOS(), LeaderWait: true, DescendantEnumeration: true}
	if err := supervisorcontract.ValidateSpawnSpec(spec, s.policy, capabilities); err != nil {
		s.mu.Unlock()
		return err
	}
	if spec.PolicyVersion != s.cfg.PolicyVersion || spec.Scope.Mode != s.cfg.Scope.Mode ||
		spec.Scope.PolicyVersion != s.cfg.Scope.PolicyVersion ||
		(s.cfg.Scope.RequireEnumeration && !spec.Scope.RequireEnumeration) ||
		(s.cfg.Scope.RequireCgroupV2 && !spec.Scope.RequireCgroupV2) {
		s.mu.Unlock()
		return errors.New("spawn scope or policy is weaker than supervisor configuration")
	}
	rulePath, ok := s.paths[spec.ExecutableID]
	if !ok || rulePath != spec.ExecutablePath {
		s.mu.Unlock()
		return errors.New("executable path is not the configured path")
	}
	info, err := os.Lstat(spec.ExecutablePath)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Mode()&0111 == 0 || !executableOwnedByCurrentUser(info) {
		s.mu.Unlock()
		return errors.New("executable is not a regular executable file")
	}
	digest, err := executableDigest(spec.ExecutablePath)
	if err != nil || digest != spec.ExecutableDigest {
		s.mu.Unlock()
		return errors.New("executable digest does not match the authorized identity")
	}
	state, err := s.store.State()
	if err != nil {
		s.mu.Unlock()
		return err
	}
	reg, ok := state.Registrations[regID]
	if !ok || reg.State != supervisorcontract.RegistrationRegistered || reg.ProcessInstanceID != processID {
		s.mu.Unlock()
		return errors.New("registration is not pending spawn")
	}
	reg.State = supervisorcontract.RegistrationSpawnAttempted
	if err := s.commit(supervisorstore.RecordSpawnRegistration, reg); err != nil {
		s.mu.Unlock()
		return err
	}
	args := append([]string(nil), spec.ArgumentVector...)
	if len(args) == 0 || args[0] != spec.ExecutablePath {
		s.markSpawnUnknown(reg)
		s.mu.Unlock()
		return errors.New("argument vector must preserve the authorized executable argv[0]")
	}
	if len(args) > 0 && args[0] == spec.ExecutablePath {
		args = args[1:]
	}
	cmd := exec.Command(spec.ExecutablePath, args...)
	cmd.Args = append([]string{spec.ExecutablePath}, args...)
	cmd.Dir = spec.WorkingDirectory
	cmd.Env = make([]string, 0, len(spec.Environment))
	keys := make([]string, 0, len(spec.Environment))
	for key := range spec.Environment {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		cmd.Env = append(cmd.Env, key+"="+spec.Environment[key])
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	out, err := cmd.StdoutPipe()
	if err != nil {
		s.markSpawnUnknown(reg)
		s.mu.Unlock()
		return err
	}
	errOut, err := cmd.StderrPipe()
	if err != nil {
		s.markSpawnUnknown(reg)
		s.mu.Unlock()
		return err
	}
	if err := cmd.Start(); err != nil {
		s.markSpawnUnknown(reg)
		s.mu.Unlock()
		return err
	}
	id, err := physicalIdentity(cmd.Process.Pid, spec.ExecutablePath)
	if err != nil {
		s.markSpawnUnknown(reg)
		s.mu.Unlock()
		go func() { _ = cmd.Wait(); _ = out.Close(); _ = errOut.Close() }()
		return errors.New("spawn identity is unavailable; physical outcome is ambiguous")
	}
	id.ProcessInstanceID = processID
	id.ExecutableDigest = spec.ExecutableDigest
	if err := supervisorcontract.ValidateProcessIdentity(id, processID); err != nil {
		s.markSpawnUnknown(reg)
		s.mu.Unlock()
		go func() { _ = cmd.Wait(); _ = out.Close(); _ = errOut.Close() }()
		return errors.New("spawn identity failed validation")
	}
	if err := s.commit(supervisorstore.RecordProcessIdentity, id); err != nil {
		s.markSpawnUnknown(reg)
		s.mu.Unlock()
		go func() { _ = cmd.Wait(); _ = out.Close(); _ = errOut.Close() }()
		return err
	}
	reg.State = supervisorcontract.RegistrationSpawned
	if err := s.commit(supervisorstore.RecordSpawnRegistration, reg); err != nil {
		s.mu.Unlock()
		go func() { _ = cmd.Wait(); _ = out.Close(); _ = errOut.Close() }()
		return err
	}
	rec := &processRecord{reg: reg, spec: spec, cmd: cmd.Process, identity: id, waitDone: make(chan struct{})}
	s.processes[processID] = rec
	s.mu.Unlock()
	go rec.stdout.read(out, s.cfg.OutputCapture.MaxBytes)
	go rec.stderr.read(errOut, s.cfg.OutputCapture.MaxBytes)
	go s.waitFor(rec)
	return nil
}

func (s *Supervisor) markSpawnUnknown(reg supervisorcontract.SpawnRegistration) {
	reg.State = supervisorcontract.RegistrationCommitUnknown
	_ = s.commit(supervisorstore.RecordSpawnRegistration, reg)
}

func (s *Supervisor) waitFor(rec *processRecord) {
	status, err := rec.cmd.Wait()
	wait := supervisorcontract.WaitResult{Observed: err == nil || status != nil, Classifiable: status != nil, WaitOwner: s.cfg.SupervisorID,
		WaitMethod: "os.Process.Wait", WaitedPID: int64(rec.identity.PID), ProcessAbsent: status != nil, ObservedAt: time.Now().UTC()}
	if status != nil {
		if code := status.ExitCode(); code >= 0 {
			wait.Exited = true
			wait.ExitCode = &code
		} else if ws, ok := status.Sys().(syscall.WaitStatus); ok {
			wait.Signaled = ws.Signaled()
			wait.Signal = ws.Signal().String()
		}
	}
	s.mu.Lock()
	rec.wait = wait
	s.mu.Unlock()
	_ = s.commit(supervisorstore.RecordWaitResult, wait)
	defer close(rec.waitDone)
	if err != nil || !wait.Observed || !wait.Classifiable {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	members, enumErr := processGroupMembers(rec.identity.PGID)
	observation := supervisorcontract.ScopeObservation{Mode: rec.spec.Scope.Mode, LeaderWaitVerified: true, WaitResultClassifiable: true, EnumerationComplete: enumErr == nil && len(members) <= 1}
	closure, scopeErr := supervisorcontract.EvaluateScope(rec.spec.Scope, observation, supervisorcontract.PlatformCapabilities{OS: runtimeOS(), LeaderWait: true, DescendantEnumeration: true})
	if scopeErr != nil {
		return
	}
	state, err := s.store.State()
	if err != nil {
		return
	}
	evidenceID, _ := supervisorcontract.NewUUIDv4()
	binding := supervisorcontract.CorrelationBinding{RegistrationID: rec.reg.RegistrationID, ProcessInstanceID: rec.reg.ProcessInstanceID, Version: 1, State: supervisorcontract.CorrelationNotBound, OwnerInstanceID: rec.reg.OwnerInstanceID}
	att := supervisorcontract.PhysicalTerminationAttestation{SchemaVersion: supervisorcontract.ContractVersion, EvidenceID: evidenceID, Type: supervisorcontract.EvidencePhysicalAttested,
		Result: supervisorcontract.AttestationSuccess, Guarantee: closure, WitnessID: s.cfg.SupervisorID, WitnessKeyID: s.keyID,
		WitnessSequence: state.Sequence + 1, RegistrationID: rec.reg.RegistrationID, OwnerInstanceID: rec.reg.OwnerInstanceID, LARMRunID: rec.reg.LARMRunID,
		ProcessInstanceID: rec.reg.ProcessInstanceID, ObservedAt: wait.ObservedAt, ProcessIdentity: rec.identity, Wait: wait,
		ScopeObservation: supervisorcontract.ScopeObservation{Mode: rec.spec.Scope.Mode, LeaderWaitVerified: true, WaitResultClassifiable: true, EnumerationComplete: observation.EnumerationComplete, Closure: closure}, Correlation: binding}
	att.DescendantScopeDigest = supervisorcontract.CheckpointDigest(supervisorcontract.ComputeFingerprint("larm/scope/v1", fmt.Sprint(len(members)), string(rec.identity.StartIdentity)))
	att.RecordDigest = supervisorcontract.ComputeAttestationDigest(att)
	att.Signature = ed25519Sign(s.privateKey, supervisorcontract.AttestationSigningBytes(att))
	_ = s.commit(supervisorstore.RecordPhysicalTermination, att)
}

func (s *Supervisor) Signal(owner supervisorcontract.OwnerInstanceID, run supervisorcontract.LARMRunID, session supervisorcontract.RuntimeSessionID, auth supervisorcontract.SignalAuthorization) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.authorizeLocked(owner, run, session); err != nil {
		return err
	}
	now := time.Now().UTC()
	state, err := s.store.State()
	if err != nil {
		return err
	}
	if err := supervisorcontract.ValidateSignalAuthorization(auth, *state.Authority, state.Sessions[auth.RuntimeSessionID], now); err != nil {
		return err
	}
	if _, ok := state.Signals[auth.AuthorizationID]; ok {
		return errors.New("signal authorization has already been consumed")
	}
	record := supervisorcontract.SignalRecord{SchemaVersion: supervisorcontract.ContractVersion, Authorization: auth, State: supervisorcontract.SignalAuthorized}
	if err := s.commit(supervisorstore.RecordSignalAuthorization, record); err != nil {
		return err
	}
	rec, ok := s.processes[auth.ProcessInstanceID]
	if !ok {
		return errors.New("process is not owned by this supervisor instance")
	}
	actual, err := verifyPhysicalIdentity(rec.identity)
	if err != nil {
		return err
	}
	if actual.PID != auth.PID || actual.PGID != auth.PGID || actual.StartIdentity != auth.ProcessStartIdentity {
		return errors.New("signal target physical identity mismatch")
	}
	record.State, record.AttemptedAt = supervisorcontract.SignalAttempted, now
	if err := s.commit(supervisorstore.RecordSignal, record); err != nil {
		return err
	}
	sig := syscall.SIGTERM
	if auth.Signal == supervisorcontract.SignalSIGKILL {
		sig = syscall.SIGKILL
	}
	target := int(auth.PID)
	if auth.Scope == supervisorcontract.SignalGroup {
		target = -int(auth.PGID)
	}
	callErr := syscall.Kill(target, sig)
	record.State, record.ResultAt, record.Syscall = supervisorcontract.SignalResult, time.Now().UTC(), supervisorcontract.SyscallResult{Attempted: true, Succeeded: callErr == nil}
	if callErr != nil {
		if errno, ok := callErr.(syscall.Errno); ok {
			record.Syscall.Errno = int(errno)
		} else {
			record.Syscall.Errno = 1
		}
	}
	return s.commit(supervisorstore.RecordSignal, record)
}

func (s *Supervisor) GetProcess(id supervisorcontract.ProcessInstanceID) (map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.processes[id]
	if !ok {
		state, err := s.store.State()
		if err != nil {
			return nil, err
		}
		identity, exists := state.ProcessIdentities[id]
		if !exists {
			return nil, supervisorstore.ErrNotFound
		}
		evidenceID := ""
		waitObserved := false
		for candidateID, evidence := range state.Evidence {
			if evidence.ProcessInstanceID == id {
				evidenceID = candidateID
				waitObserved = evidence.Wait.Observed
				break
			}
		}
		if evidenceID == "" {
			return nil, supervisorstore.ErrNotFound
		}
		return map[string]any{"process_instance_id": id, "pid": identity.PID, "pgid": identity.PGID, "start_identity": identity.StartIdentity, "wait_observed": waitObserved, "evidence_count": 1, "evidence_id": evidenceID}, nil
	}
	state, _ := s.store.State()
	evidenceID := ""
	for id, evidence := range state.Evidence {
		if evidence.ProcessInstanceID == rec.identity.ProcessInstanceID {
			evidenceID = id
			break
		}
	}
	return map[string]any{"process_instance_id": id, "pid": rec.identity.PID, "pgid": rec.identity.PGID, "start_identity": rec.identity.StartIdentity, "wait_observed": rec.wait.Observed, "evidence_count": len(state.Evidence), "evidence_id": evidenceID}, nil
}

func (s *Supervisor) Diagnostics() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := map[string]any{"supervisor_id": s.cfg.SupervisorID, "supervisor_instance_id": s.instanceID, "processes": len(s.processes), "store_status": s.store.Status()}
	for id, rec := range s.processes {
		outState, outSize, outTrunc, outErr := rec.stdout.snapshot()
		errState, errSize, errTrunc, errErr := rec.stderr.snapshot()
		result[string(id)] = map[string]any{"stdout": map[string]any{"state": outState, "bytes": outSize, "truncated": outTrunc, "error": redact(outErr)}, "stderr": map[string]any{"state": errState, "bytes": errSize, "truncated": errTrunc, "error": redact(errErr)}}
	}
	return result
}

func redact(value string) string {
	if value == "" {
		return ""
	}
	return "capture read failure"
}
func runtimeOS() string                                      { return runtime.GOOS }
func randRead(b []byte) (int, error)                         { return rand.Read(b) }
func ed25519Sign(key ed25519.PrivateKey, data []byte) []byte { return ed25519.Sign(key, data) }
func (s *Supervisor) Evidence(id string) (supervisorcontract.PhysicalTerminationAttestation, error) {
	return s.store.Evidence(id)
}
func (s *Supervisor) EvidenceForProcess(id supervisorcontract.ProcessInstanceID) (supervisorcontract.PhysicalTerminationAttestation, error) {
	state, err := s.store.State()
	if err != nil {
		return supervisorcontract.PhysicalTerminationAttestation{}, err
	}
	for _, evidence := range state.Evidence {
		if evidence.ProcessInstanceID == id {
			return evidence, nil
		}
	}
	return supervisorcontract.PhysicalTerminationAttestation{}, supervisorstore.ErrNotFound
}
func (s *Supervisor) Checkpoints() (supervisorstore.Checkpoints, error) { return s.store.Checkpoints() }
func (s *Supervisor) Acknowledge(id, digest, consumer string) error {
	ackID, err := supervisorcontract.NewUUIDv4()
	if err != nil {
		return err
	}
	return s.commit(supervisorstore.RecordAcknowledgement, supervisorstore.Acknowledgement{SchemaVersion: supervisorcontract.ContractVersion, AcknowledgementID: ackID, ReferencedRecordID: id, ReferencedDigest: digest, Consumer: consumer, State: "ACKNOWLEDGED"})
}
func (s *Supervisor) BindCorrelation(owner supervisorcontract.OwnerInstanceID, run supervisorcontract.LARMRunID, session supervisorcontract.RuntimeSessionID, binding supervisorcontract.CorrelationBinding) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.authorizeLocked(owner, run, session); err != nil {
		return err
	}
	if binding.OwnerInstanceID != owner {
		return errors.New("correlation owner does not match the active authority")
	}
	return s.commit(supervisorstore.RecordCorrelationBinding, binding)
}
func (s *Supervisor) ActiveProcesses() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	active := 0
	for _, rec := range s.processes {
		if rec == nil || rec.waitDone == nil {
			active++
			continue
		}
		select {
		case <-rec.waitDone:
		default:
			active++
		}
	}
	return active
}
func (s *Supervisor) WaitFor(id supervisorcontract.ProcessInstanceID, timeout time.Duration) bool {
	s.mu.Lock()
	rec := s.processes[id]
	s.mu.Unlock()
	if rec == nil {
		return false
	}
	select {
	case <-rec.waitDone:
		return true
	case <-time.After(timeout):
		return false
	}
}
