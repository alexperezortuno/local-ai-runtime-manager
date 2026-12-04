package runtime

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"local-ai-runtime/internal/backend"
	"local-ai-runtime/internal/config"
	"local-ai-runtime/internal/corecontract"
	"local-ai-runtime/internal/supervisorcontract"
	"local-ai-runtime/internal/supervisoripc"
)

// supervisorLifecycle is the Runtime-side adapter. It owns no process handle;
// physical ownership and wait remain exclusively in the Supervisor.
type supervisorLifecycle struct {
	client       supervisoripc.Client
	owner        supervisorcontract.OwnerInstanceID
	run          supervisorcontract.LARMRunID
	session      supervisorcontract.RuntimeSessionID
	nonce        []byte
	epoch        supervisorcontract.AuthorityEpoch
	supervisorID supervisorcontract.SupervisorID
	instanceID   supervisorcontract.SupervisorInstanceID
	storeID      string
	trust        supervisorcontract.TrustManifest
	scope        supervisorcontract.ScopePolicy
	executableID string
	policy       string
	workdir      string
	environment  map[string]string
}

type supervisorProcess struct {
	instance     coreSupervisorProcess
	registration supervisorcontract.RegistrationID
	identity     supervisorcontract.ProcessIdentity
	evidenceID   string
	diagnostics  map[string]any
}

type coreSupervisorProcess struct {
	PID           int    `json:"pid"`
	PGID          int    `json:"pgid"`
	StartIdentity string `json:"start_identity"`
	WaitObserved  bool   `json:"wait_observed"`
	EvidenceCount int    `json:"evidence_count"`
	EvidenceID    string `json:"evidence_id"`
}

func acquireRuntimeExclusion(path string) (*os.File, error) {
	if path == "" {
		return nil, errors.New("runtime exclusion path is required")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}

func releaseRuntimeExclusion(file *os.File) error {
	if file == nil {
		return nil
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_UN); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}

func newSupervisorLifecycle(cfg config.Config, owner string, historical bool) (*supervisorLifecycle, error) {
	session, err := supervisorcontract.NewUUIDv4()
	if err != nil {
		return nil, err
	}
	run, err := supervisorcontract.NewUUIDv4()
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, 32)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	trustData, err := os.ReadFile(cfg.Lifecycle.Supervisor.TrustManifestPath)
	if err != nil {
		return nil, fmt.Errorf("read supervisor trust manifest: %w", err)
	}
	var trust supervisorcontract.TrustManifest
	if err := json.Unmarshal(trustData, &trust); err != nil {
		return nil, fmt.Errorf("decode supervisor trust manifest: %w", err)
	}
	if err := supervisorcontract.ValidateTrustManifest(trust, time.Now().UTC()); err != nil {
		return nil, fmt.Errorf("validate supervisor trust manifest: %w", err)
	}
	connect, err := time.ParseDuration(cfg.Lifecycle.Supervisor.ConnectTimeout)
	if err != nil {
		return nil, err
	}
	request, err := time.ParseDuration(cfg.Lifecycle.Supervisor.RequestTimeout)
	if err != nil {
		return nil, err
	}
	adapter := &supervisorLifecycle{
		client: supervisoripc.Client{Path: cfg.Lifecycle.Supervisor.SocketPath, MaxFrame: 16 << 20, Timeout: request},
		owner:  supervisorcontract.OwnerInstanceID(owner), run: supervisorcontract.LARMRunID(run),
		session: supervisorcontract.RuntimeSessionID(session), nonce: nonce, trust: trust,
		scope: supervisorcontract.ScopePolicy{
			Mode: supervisorcontract.ScopeObserved, ExplicitOptIn: true,
			PolicyVersion: cfg.Lifecycle.Supervisor.PolicyVersion, RequireEnumeration: true,
		},
		executableID: cfg.Lifecycle.Supervisor.ExecutableID,
		policy:       cfg.Lifecycle.Supervisor.PolicyVersion,
		workdir:      cfg.Lifecycle.Supervisor.WorkingDirectory,
		environment:  cloneEnvironment(cfg.Lifecycle.Supervisor.Environment),
	}
	if cfg.Lifecycle.Supervisor.Scope == "leader_only" {
		adapter.scope.Mode = supervisorcontract.ScopeLeaderOnly
		adapter.scope.RequireEnumeration = false
	}
	if configured := cfg.Lifecycle.Supervisor.OwnerInstanceID; configured != "" && configured != owner {
		return nil, errors.New("runtime owner_instance_id does not match the durable journal owner")
	}
	ctx, cancel := context.WithTimeout(context.Background(), connect)
	defer cancel()
	hello, err := adapter.call(ctx, supervisoripc.Hello, "", nil, nonce)
	if err != nil {
		return nil, fmt.Errorf("supervisor handshake: %w", err)
	}
	var helloReply struct {
		SupervisorID         supervisorcontract.SupervisorID         `json:"supervisor_id"`
		SupervisorInstanceID supervisorcontract.SupervisorInstanceID `json:"supervisor_instance_id"`
		StoreID              string                                  `json:"store_id"`
		PolicyVersion        string                                  `json:"policy_version"`
		ScopePolicyVersion   string                                  `json:"scope_policy_version"`
	}
	if err := json.Unmarshal(hello, &helloReply); err != nil {
		return nil, fmt.Errorf("decode supervisor handshake: %w", err)
	}
	if helloReply.SupervisorID != trust.SupervisorID || helloReply.SupervisorID == "" || helloReply.StoreID == "" {
		return nil, errors.New("supervisor identity or StoreID is incompatible with trust manifest")
	}
	if configured := cfg.Lifecycle.Supervisor.SupervisorID; configured != "" && helloReply.SupervisorID != supervisorcontract.SupervisorID(configured) {
		return nil, errors.New("supervisor identity does not match runtime configuration")
	}
	if configured := cfg.Lifecycle.Supervisor.StoreID; configured != "" && helloReply.StoreID != configured {
		return nil, errors.New("StoreID does not match runtime configuration")
	}
	adapter.supervisorID, adapter.instanceID, adapter.storeID = helloReply.SupervisorID, helloReply.SupervisorInstanceID, helloReply.StoreID
	if helloReply.PolicyVersion == "" || helloReply.ScopePolicyVersion == "" {
		return nil, errors.New("supervisor did not negotiate policy capabilities")
	}
	adapter.policy, adapter.scope.PolicyVersion = helloReply.PolicyVersion, helloReply.ScopePolicyVersion
	history := supervisorcontract.CheckpointDigest(supervisorcontract.ComputeFingerprint("larm-runtime-history", owner))
	if historical {
		payload, err := adapter.call(context.Background(), supervisoripc.RequestMessage, "BEGIN_AUTHORITY_TRANSFER", map[string]any{
			"transfer": supervisorcontract.AuthorityTransfer{HistoricalRecordSetDigest: history},
		}, nil)
		if err != nil {
			return nil, fmt.Errorf("recover supervisor authority: %w", err)
		}
		var transfer supervisorcontract.AuthorityTransfer
		if err := json.Unmarshal(payload, &transfer); err != nil {
			return nil, err
		}
		if transfer.NewAuthorityEpoch == 0 {
			return nil, errors.New("supervisor returned an invalid authority epoch")
		}
		if _, err := adapter.call(context.Background(), supervisoripc.RequestMessage, "COMPLETE_AUTHORITY_TRANSFER", map[string]any{"transfer": transfer}, nil); err != nil {
			return nil, fmt.Errorf("complete supervisor authority transfer: %w", err)
		}
		adapter.epoch = transfer.NewAuthorityEpoch
	} else {
		payload, err := adapter.call(context.Background(), supervisoripc.RequestMessage, "ACQUIRE_AUTHORITY", map[string]any{"historical_record_set_digest": history}, nil)
		if err != nil {
			return nil, fmt.Errorf("acquire supervisor authority: %w", err)
		}
		var acquired struct {
			Epoch supervisorcontract.AuthorityEpoch `json:"authority_epoch"`
		}
		if err := json.Unmarshal(payload, &acquired); err != nil || acquired.Epoch == 0 {
			return nil, errors.New("supervisor returned an invalid authority epoch")
		}
		adapter.epoch = acquired.Epoch
	}
	return adapter, nil
}

func (s *supervisorLifecycle) call(ctx context.Context, typ supervisoripc.MessageType, operation string, payload any, nonce []byte) ([]byte, error) {
	id, err := supervisorcontract.NewUUIDv4()
	if err != nil {
		return nil, err
	}
	env := supervisoripc.Envelope{ProtocolVersion: supervisoripc.ProtocolVersion, MessageType: typ,
		IPCRequestID: supervisorcontract.IPCRequestID(id), RuntimeSessionID: s.session,
		OwnerInstanceID: s.owner, LARMRunID: s.run, SessionNonce: nonce, Operation: operation}
	if payload != nil {
		env.Payload, err = json.Marshal(payload)
		if err != nil {
			return nil, err
		}
	}
	response, err := s.client.Call(ctx, env)
	if err != nil {
		return nil, err
	}
	return response.Payload, nil
}

func (s *supervisorLifecycle) spawn(ctx context.Context, binary string, args []string, instanceID supervisorcontract.ProcessInstanceID, modelID string, fingerprint string) (supervisorProcess, error) {
	digest, err := executableDigest(binary)
	if err != nil {
		return supervisorProcess{}, err
	}
	regID, err := supervisorcontract.NewUUIDv4()
	if err != nil {
		return supervisorProcess{}, err
	}
	spec := supervisorcontract.SpawnSpec{
		SchemaVersion: supervisorcontract.SpawnSpecVersion, ExecutableID: s.executableID,
		ExecutablePath: binary, ExecutableDigest: digest, ArgumentVector: append([]string{binary}, args...),
		Environment: cloneEnvironment(s.environment), WorkingDirectory: s.workdir, ConfigFingerprint: supervisorcontract.ConfigFingerprint(fingerprint),
		PolicyVersion: s.policy, Scope: s.scope,
	}
	spec.SpawnSpecDigest = supervisorcontract.ComputeSpawnSpecDigest(spec)
	reg := supervisorcontract.SpawnRegistration{SchemaVersion: supervisorcontract.ContractVersion,
		RegistrationID: supervisorcontract.RegistrationID(regID), OwnerInstanceID: s.owner, LARMRunID: s.run,
		SupervisorID: s.supervisorID, SupervisorInstanceID: s.instanceID, ProcessInstanceID: instanceID,
		SpawnSpecDigest: spec.SpawnSpecDigest}
	metadata := supervisorcontract.PersistableSpawnMetadata{SchemaVersion: supervisorcontract.SpawnSpecVersion,
		ExecutableID: spec.ExecutableID, ExecutableDigest: spec.ExecutableDigest,
		ConfigFingerprint: spec.ConfigFingerprint, PolicyVersion: spec.PolicyVersion, Scope: spec.Scope,
		ArgumentCount: len(spec.ArgumentVector), EnvironmentKeyCount: len(spec.Environment)}
	if _, err := s.call(ctx, supervisoripc.RequestMessage, "REGISTER", map[string]any{"registration": reg, "metadata": metadata}, nil); err != nil {
		return supervisorProcess{}, err
	}
	if _, err := s.call(ctx, supervisoripc.RequestMessage, "SPAWN", map[string]any{
		"registration_id": reg.RegistrationID, "process_instance_id": instanceID, "spec": spec,
	}, nil); err != nil {
		return supervisorProcess{}, err
	}
	var physical coreSupervisorProcess
	payload, err := s.call(ctx, supervisoripc.RequestMessage, "GET_PROCESS", map[string]any{"process_instance_id": instanceID}, nil)
	if err != nil {
		return supervisorProcess{}, err
	}
	if err := json.Unmarshal(payload, &physical); err != nil || physical.PID <= 0 || physical.PGID <= 0 || physical.StartIdentity == "" {
		return supervisorProcess{}, errors.New("supervisor returned incomplete physical identity")
	}
	return supervisorProcess{instance: physical, registration: reg.RegistrationID,
		identity: supervisorcontract.ProcessIdentity{ProcessInstanceID: instanceID, PID: int64(physical.PID), PGID: int64(physical.PGID), StartIdentity: physical.StartIdentity, Verified: true}}, nil
}

func cloneEnvironment(values map[string]string) map[string]string {
	if len(values) == 0 {
		return map[string]string{}
	}
	result := make(map[string]string, len(values))
	for key, value := range values {
		result[key] = value
	}
	return result
}

func (s *supervisorLifecycle) signalAndWait(ctx context.Context, p supervisorProcess, instance coreSupervisorProcess) (supervisorcontract.PhysicalTerminationAttestation, error) {
	now := time.Now().UTC()
	auth := supervisorcontract.SignalAuthorization{SchemaVersion: supervisorcontract.ContractVersion}
	authID, err := supervisorcontract.NewUUIDv4()
	if err != nil {
		return supervisorcontract.PhysicalTerminationAttestation{}, err
	}
	auth.AuthorizationID = supervisorcontract.AuthorizationID(authID)
	auth.OwnerInstanceID, auth.LARMRunID, auth.AuthorityEpoch, auth.RuntimeSessionID = s.owner, s.run, s.epoch, s.session
	auth.RegistrationID, auth.ProcessInstanceID = p.registration, p.identity.ProcessInstanceID
	auth.PID, auth.PGID, auth.ProcessStartIdentity = p.identity.PID, p.identity.PGID, p.identity.StartIdentity
	auth.Signal, auth.Scope, auth.IssuedAt, auth.ExpiresAt = supervisorcontract.SignalSIGTERM, supervisorcontract.SignalGroup, now, now.Add(2*time.Minute)
	auth.Nonce = make([]byte, 32)
	if _, err := rand.Read(auth.Nonce); err != nil {
		return supervisorcontract.PhysicalTerminationAttestation{}, err
	}
	auth.AuthorizationDigest = supervisorcontract.ComputeAuthorizationDigest(auth)
	if _, err := s.call(ctx, supervisoripc.RequestMessage, "SIGNAL", map[string]any{"authorization": auth}, nil); err != nil {
		return supervisorcontract.PhysicalTerminationAttestation{}, fmt.Errorf("supervisor signal: %w", err)
	}
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		payload, callErr := s.call(ctx, supervisoripc.RequestMessage, "GET_PROCESS", map[string]any{"process_instance_id": p.identity.ProcessInstanceID}, nil)
		if callErr == nil {
			var state coreSupervisorProcess
			if json.Unmarshal(payload, &state) == nil && state.WaitObserved {
				evidencePayload := map[string]any{"process_instance_id": p.identity.ProcessInstanceID}
				raw, evidenceErr := s.call(ctx, supervisoripc.RequestMessage, "GET_EVIDENCE", evidencePayload, nil)
				if evidenceErr == nil {
					var att supervisorcontract.PhysicalTerminationAttestation
					if json.Unmarshal(raw, &att) == nil {
						return att, nil
					}
				}
			}
		}
		select {
		case <-ctx.Done():
			return supervisorcontract.PhysicalTerminationAttestation{}, ctx.Err()
		case <-ticker.C:
		}
	}
}

func (s *supervisorLifecycle) process(ctx context.Context, id supervisorcontract.ProcessInstanceID) (coreSupervisorProcess, error) {
	raw, err := s.call(ctx, supervisoripc.RequestMessage, "GET_PROCESS", map[string]any{"process_instance_id": id}, nil)
	if err != nil {
		return coreSupervisorProcess{}, err
	}
	var result coreSupervisorProcess
	if err := json.Unmarshal(raw, &result); err != nil {
		return coreSupervisorProcess{}, err
	}
	return result, nil
}

func executableDigest(path string) (supervisorcontract.ExecutableDigest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return supervisorcontract.ExecutableDigest("sha256:" + hex.EncodeToString(sum[:])), nil
}

func (s *supervisorLifecycle) verifyEvidence(att supervisorcontract.PhysicalTerminationAttestation) error {
	if att.WitnessID != s.supervisorID || att.OwnerInstanceID != s.owner || att.LARMRunID == "" || att.RegistrationID == "" || att.ProcessInstanceID == "" {
		return errors.New("physical evidence identity does not match the active Supervisor")
	}
	if err := supervisorcontract.CanAcceptNewEvidence(s.trust.Integrity, supervisorcontract.IntegrityPolicy{}); err != nil {
		return err
	}
	key, ok := trustedEvidenceKey(s.trust, att.WitnessKeyID)
	if !ok {
		return errors.New("physical evidence key is not present in the trusted manifest")
	}
	if key.RevokedAt != nil {
		return errors.New("physical evidence key is revoked")
	}
	if err := supervisorcontract.ValidatePhysicalTerminationAttestation(att, ed25519.PublicKey(key.PublicKey)); err != nil {
		return err
	}
	return nil
}

func trustedEvidenceKey(manifest supervisorcontract.TrustManifest, id supervisorcontract.SupervisorKeyID) (supervisorcontract.KeyReference, bool) {
	if manifest.ActiveKey.KeyID == id {
		return manifest.ActiveKey, true
	}
	for _, key := range manifest.RetainedKeys {
		if key.KeyID == id {
			return key, true
		}
	}
	return supervisorcontract.KeyReference{}, false
}

func (m *Manager) configLifecycleSupervisor() bool { return m.lifecycleMode == "supervisor" }

func (m *Manager) startSupervisor(ctx context.Context, id string, model config.ModelConfig) error {
	m.mu.Lock()
	if m.recovery {
		m.mu.Unlock()
		return ErrRecoveryRequired
	}
	if m.modelStates[id] == Ready && m.supervised[id] != nil {
		m.mu.Unlock()
		return nil
	}
	if m.supervised[id] != nil || m.modelStates[id] == Starting || m.modelStates[id] == Stopping {
		m.mu.Unlock()
		return ErrConflict
	}
	if m.residentCountLocked() >= m.capacity {
		m.mu.Unlock()
		return fmt.Errorf("%w: %w", ErrCapacity, ErrConflict)
	}
	processID, err := corecontract.NewID()
	if err != nil {
		m.mu.Unlock()
		return err
	}
	now := time.Now().UTC()
	instance := corecontract.ProcessInstance{
		SchemaVersion: corecontract.ContractVersion, ProcessInstanceID: processID,
		OwnerInstanceID: m.ownerID, LARMInstanceID: m.ownerID, ModelID: id,
		Executable: m.config.Binary, ConfigFingerprint: configFingerprint(m.config.Binary, backend.Args(model)),
		State: corecontract.ProcessPreparing, ProcessIdentityStatus: "UNVERIFIED",
		OwnershipStatus: "OWNED_VERIFIED", TerminationStatus: "NOT_REQUESTED",
		DescendantStatus: "SUPERVISED_GROUP", RecoveryState: corecontract.RecoveryNormal, UpdatedAt: now,
		SupervisorID: string(m.supervisor.supervisorID), SupervisorInstanceID: string(m.supervisor.instanceID),
		AuthorityEpoch: uint64(m.supervisor.epoch),
	}
	if err := m.persistProcessLocked(instance); err != nil {
		m.recovery, m.recoveryReason, m.state = true, "process spawn intent could not be durably recorded", RecoveryRequired
		m.mu.Unlock()
		return fmt.Errorf("%w: persist spawn intent: %v", ErrUnavailable, err)
	}
	m.processes[processID] = instance
	m.modelStates[id], m.state, m.active = Starting, Starting, id
	m.startedModels[id] = now
	m.mu.Unlock()

	spawnCtx, cancel := context.WithTimeout(ctx, m.config.StartupDuration())
	defer cancel()
	sp, err := m.supervisor.spawn(spawnCtx, m.config.Binary, backend.Args(model), supervisorcontract.ProcessInstanceID(processID), id, instance.ConfigFingerprint)
	if err != nil {
		m.markStartFailure(id, instance, nil, corecontract.StartupDiagnosticSpawnError, "", err, false)
		return fmt.Errorf("%w: supervisor spawn: %v", ErrUnavailable, err)
	}
	instance.PID, instance.PGID = int(sp.identity.PID), int(sp.identity.PGID)
	instance.StartIdentity, instance.OSProcessStartIdentity = sp.identity.StartIdentity, sp.identity.StartIdentity
	instance.ProcessIdentityStatus, instance.OwnershipStatus = "VERIFIED", "OWNED_VERIFIED"
	instance.RegistrationID = string(sp.registration)
	instance.StartedAt, instance.UpdatedAt = now, time.Now().UTC()
	instance.State = corecontract.ProcessStarting
	if err := m.publishProcess(instance); err != nil {
		m.mu.Lock()
		m.recovery, m.recoveryReason, m.state = true, "Supervisor spawn crossed a Runtime persistence boundary", RecoveryRequired
		m.mu.Unlock()
		return fmt.Errorf("%w: persist process identity: %v", ErrUnavailable, err)
	}
	m.mu.Lock()
	m.supervised[id] = &sp
	m.mu.Unlock()
	go m.watchSupervisor(id, processID)

	if err := m.publishProcessState(processID, corecontract.ProcessWaitingReadiness, func(p *corecontract.ProcessInstance) {}); err != nil {
		return fmt.Errorf("%w: persist readiness state: %v", ErrUnavailable, err)
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		host := model.Host
		if host == "" {
			host = "127.0.0.1"
		}
		if backend.HealthyAt(spawnCtx, host, model.Port) {
			ready := instanceForReady(m, processID)
			ready.State, ready.ReadinessEvidenceID, ready.UpdatedAt = corecontract.ProcessReady, "", time.Now().UTC()
			ready.ReadinessEvidenceID, _ = corecontract.NewID()
			ready.Evidence = append(ready.Evidence, readyEvidence(ready, ready.ReadinessEvidenceID))
			if err := m.publishProcess(ready); err != nil {
				return fmt.Errorf("%w: persist READY: %v", ErrUnavailable, err)
			}
			m.mu.Lock()
			m.state, m.modelStates[id] = Ready, Ready
			m.mu.Unlock()
			return nil
		}
		select {
		case <-spawnCtx.Done():
			cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), m.config.ShutdownDuration())
			cleanupErr := m.stopSupervisor(cleanupCtx, id)
			cleanupCancel()
			m.mu.Lock()
			if cleanupErr != nil {
				m.recovery, m.recoveryReason, m.state = true, "Supervisor backend readiness timed out; physical outcome requires reconciliation", RecoveryRequired
			} else {
				m.modelStates[id], m.state, m.active = Failed, Failed, ""
			}
			m.mu.Unlock()
			return fmt.Errorf("%w: supervisor readiness timeout", ErrUnavailable)
		case <-ticker.C:
		}
	}
}

func (m *Manager) stopSupervisor(ctx context.Context, id string) error {
	return m.stopSupervisorInternal(ctx, id, false)
}

// RequestProcessTermination is the narrow Recovery-to-Runtime command. Recovery
// still does not signal a process; Runtime evaluates and authorizes it.
func (m *Manager) RequestProcessTermination(ctx context.Context, processID string) error {
	if !m.configLifecycleSupervisor() || m.supervisor == nil {
		return ErrUnavailable
	}
	m.mu.Lock()
	instance, ok := m.processes[processID]
	m.mu.Unlock()
	if !ok {
		return errors.New("process instance not found")
	}
	return m.stopSupervisorInternal(ctx, instance.ModelID, true)
}

func (m *Manager) stopSupervisorInternal(ctx context.Context, id string, allowRecovery bool) error {
	m.mu.Lock()
	if m.recovery && !allowRecovery {
		m.mu.Unlock()
		return ErrRecoveryRequired
	}
	sp := m.supervised[id]
	instance, found := m.modelProcessLocked(id)
	if !found {
		m.mu.Unlock()
		if m.modelStates[id] == Stopped || m.modelStates[id] == Failed {
			return nil
		}
		return ErrConflict
	}
	if sp == nil {
		m.mu.Unlock()
		return ErrRecoveryRequired
	}
	instance.State, instance.TerminationStatus, instance.UpdatedAt = corecontract.ProcessTerminating, "TERMINATING", time.Now().UTC()
	if err := m.persistProcessLocked(instance); err != nil {
		m.recovery, m.recoveryReason, m.state = true, "termination intent could not be durably recorded", RecoveryRequired
		m.mu.Unlock()
		return err
	}
	m.processes[instance.ProcessInstanceID] = instance
	m.modelStates[id], m.state = Stopping, Stopping
	m.mu.Unlock()

	stopCtx, cancel := context.WithTimeout(ctx, m.config.ShutdownDuration())
	defer cancel()
	att, err := m.supervisor.signalAndWait(stopCtx, *sp, sp.instance)
	if err != nil {
		m.mu.Lock()
		instance.State, instance.TerminationStatus, instance.RecoveryState = corecontract.ProcessTerminationUnknown, "UNKNOWN", corecontract.RecoveryRequired
		_ = m.persistProcessLocked(instance)
		m.processes[instance.ProcessInstanceID] = instance
		m.recovery, m.recoveryReason, m.state, m.modelStates[id] = true, "Supervisor termination evidence unavailable", RecoveryRequired, RecoveryRequired
		m.mu.Unlock()
		return fmt.Errorf("%w: supervisor termination: %v", ErrUnavailable, err)
	}
	if err := m.acceptSupervisorEvidence(instance, att, true); err != nil {
		m.mu.Lock()
		m.recovery, m.recoveryReason, m.state = true, "Supervisor termination evidence rejected", RecoveryRequired
		m.mu.Unlock()
		return err
	}
	m.mu.Lock()
	delete(m.supervised, id)
	delete(m.startedModels, id)
	m.modelStates[id] = Stopped
	if m.active == id {
		m.active, m.proc, m.state = "", nil, Stopped
	}
	m.refreshLegacyStateLocked()
	m.mu.Unlock()
	return nil
}

func (m *Manager) acceptSupervisorEvidence(instance corecontract.ProcessInstance, att supervisorcontract.PhysicalTerminationAttestation, requested bool) error {
	if err := m.supervisor.verifyEvidence(att); err != nil {
		return err
	}
	if att.RegistrationID != supervisorcontract.RegistrationID(instance.RegistrationID) ||
		att.ProcessInstanceID != supervisorcontract.ProcessInstanceID(instance.ProcessInstanceID) ||
		att.ProcessIdentity.ProcessInstanceID != att.ProcessInstanceID ||
		att.ProcessIdentity.PID != int64(instance.PID) ||
		att.ProcessIdentity.PGID != int64(instance.PGID) ||
		att.ProcessIdentity.StartIdentity != instance.StartIdentity ||
		att.Wait.WaitedPID != att.ProcessIdentity.PID ||
		att.Wait.WaitOwner != att.WitnessID ||
		att.Correlation.RegistrationID != att.RegistrationID ||
		att.Correlation.ProcessInstanceID != att.ProcessInstanceID ||
		att.ScopeObservation.Mode != m.supervisor.scope.Mode {
		return errors.New("physical evidence process correlation mismatch")
	}
	now := time.Now().UTC()
	evidenceID, err := corecontract.NewID()
	if err != nil {
		return err
	}
	terminal := corecontract.TerminalEvidence{SchemaVersion: corecontract.ContractVersion, EvidenceID: evidenceID,
		SubjectKind: corecontract.SubjectProcess, SubjectID: instance.ProcessInstanceID, ProcessInstanceID: instance.ProcessInstanceID,
		Source: "larm-process-supervisor", Type: corecontract.EvidenceProcessTerminationVerified, ObservedAt: att.ObservedAt,
		Result: corecontract.EvidenceSuccess, CorrelationID: instance.ProcessInstanceID, Guarantee: corecontract.GuaranteeProcess,
		ProcessAbsent: true, ProcessIdentityVerified: true, TransportTerminated: true}
	instance.State, instance.TerminationStatus, instance.TerminatedAt = corecontract.ProcessTerminatedVerified, "TERMINATED_VERIFIED", now
	instance.ProcessIdentityStatus, instance.OwnershipStatus = "VERIFIED", "OWNED_VERIFIED"
	instance.TerminationEvidenceID, instance.Evidence = evidenceID, append(instance.Evidence, terminal)
	if requested {
		instance.TerminationSignals = []string{string(supervisorcontract.SignalSIGTERM)}
		instance.SignalRequestedByLARM, instance.SignalRequestResult = true, "ACCEPTED"
	} else {
		instance.TerminationSignals = nil
		instance.SignalRequestedByLARM, instance.SignalRequestResult = false, "OBSERVED"
	}
	instance.PhysicalEvidenceState, instance.AcceptanceState, instance.IntegrityState = string(att.Type), "PROCESS_TERMINATION_VERIFIED", string(m.supervisor.trust.Integrity)
	instance.DescendantStatus = string(att.ScopeObservation.Closure)
	instance.WaitError = "signaled_exit"
	if att.Wait.Exited && att.Wait.ExitCode != nil {
		instance.WaitError = "exited_zero"
		if *att.Wait.ExitCode != 0 {
			instance.WaitError = "nonzero_exit"
		}
		instance.ExitCode = att.Wait.ExitCode
	}
	if att.Wait.Signaled {
		instance.TerminationSignal = att.Wait.Signal
	}
	if err := m.persistProcess(instance); err != nil {
		return err
	}
	m.mu.Lock()
	m.processes[instance.ProcessInstanceID] = instance
	m.mu.Unlock()
	_, _ = m.supervisor.call(context.Background(), supervisoripc.RequestMessage, "ACKNOWLEDGE", map[string]any{
		"record_id": att.EvidenceID, "digest": att.RecordDigest, "consumer": "Runtime",
	}, nil)
	return nil
}

func (m *Manager) persistProcess(instance corecontract.ProcessInstance) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.persistProcessLocked(instance)
}

func (m *Manager) watchSupervisor(modelID, processID string) {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-ticker.C:
			m.mu.Lock()
			sp := m.supervised[modelID]
			known, ok := m.processes[processID]
			m.mu.Unlock()
			if !ok || sp == nil {
				return
			}
			payload, err := m.supervisor.call(context.Background(), supervisoripc.RequestMessage, "GET_PROCESS", map[string]any{"process_instance_id": processID}, nil)
			if err != nil {
				continue
			}
			var state coreSupervisorProcess
			if json.Unmarshal(payload, &state) != nil || !state.WaitObserved {
				continue
			}
			raw, err := m.supervisor.call(context.Background(), supervisoripc.RequestMessage, "GET_EVIDENCE", map[string]any{"process_instance_id": processID}, nil)
			if err != nil {
				continue
			}
			var att supervisorcontract.PhysicalTerminationAttestation
			if json.Unmarshal(raw, &att) != nil || m.supervisor.verifyEvidence(att) != nil {
				continue
			}
			if m.acceptSupervisorEvidence(known, att, false) == nil {
				m.mu.Lock()
				delete(m.supervised, modelID)
				m.modelStates[modelID] = Failed
				if m.active == modelID {
					m.active, m.proc, m.state = "", nil, Failed
				}
				m.mu.Unlock()
			}
			return
		}
	}
}

// recoverSupervisorHistory only queries durable/observed state. It never
// attaches a local process handle or treats a historical PID as ownership.
func (m *Manager) recoverSupervisorHistory() {
	for _, instance := range m.ProcessInstances() {
		if instance.RegistrationID == "" || instance.ProcessInstanceID == "" {
			continue
		}
		sp := supervisorProcess{registration: supervisorcontract.RegistrationID(instance.RegistrationID),
			identity: supervisorcontract.ProcessIdentity{ProcessInstanceID: supervisorcontract.ProcessInstanceID(instance.ProcessInstanceID),
				PID: int64(instance.PID), PGID: int64(instance.PGID), StartIdentity: instance.StartIdentity, Verified: true}}
		m.mu.Lock()
		m.supervised[instance.ModelID] = &sp
		m.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), m.supervisor.client.Timeout)
		physical, err := m.supervisor.process(ctx, supervisorcontract.ProcessInstanceID(instance.ProcessInstanceID))
		cancel()
		if err != nil {
			continue
		}
		sp.instance = physical
		sp.identity.PID, sp.identity.PGID, sp.identity.StartIdentity = int64(physical.PID), int64(physical.PGID), physical.StartIdentity
		m.mu.Lock()
		m.supervised[instance.ModelID] = &sp
		m.mu.Unlock()
		if !physical.WaitObserved {
			continue
		}
		raw, err := m.supervisor.call(context.Background(), supervisoripc.RequestMessage, "GET_EVIDENCE", map[string]any{"process_instance_id": instance.ProcessInstanceID}, nil)
		if err != nil {
			continue
		}
		var att supervisorcontract.PhysicalTerminationAttestation
		if json.Unmarshal(raw, &att) == nil {
			if m.acceptSupervisorEvidence(instance, att, false) == nil {
				_ = m.ReconcileProcess(context.Background(), corecontract.ProcessReconciliationRequest{
					OperationKey:      "startup-supervisor-evidence",
					ProcessInstanceID: instance.ProcessInstanceID,
					OwnerInstanceID:   m.ownerID,
				})
			}
		}
	}
}
