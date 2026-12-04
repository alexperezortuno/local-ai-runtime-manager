package supervisor

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"local-ai-runtime/internal/supervisorcontract"
	"local-ai-runtime/internal/supervisoripc"
)

type authorityPayload struct {
	HistoricalRecordSetDigest supervisorcontract.CheckpointDigest `json:"historical_record_set_digest"`
}
type registerPayload struct {
	Registration supervisorcontract.SpawnRegistration        `json:"registration"`
	Metadata     supervisorcontract.PersistableSpawnMetadata `json:"metadata"`
}
type spawnPayload struct {
	RegistrationID    supervisorcontract.RegistrationID    `json:"registration_id"`
	ProcessInstanceID supervisorcontract.ProcessInstanceID `json:"process_instance_id"`
	Spec              supervisorcontract.SpawnSpec         `json:"spec"`
}
type signalPayload struct {
	Authorization supervisorcontract.SignalAuthorization `json:"authorization"`
}
type evidencePayload struct {
	EvidenceID        string                               `json:"evidence_id"`
	ProcessInstanceID supervisorcontract.ProcessInstanceID `json:"process_instance_id"`
}
type ackPayload struct {
	RecordID string `json:"record_id"`
	Digest   string `json:"digest"`
	Consumer string `json:"consumer"`
}
type transferPayload struct {
	Transfer supervisorcontract.AuthorityTransfer `json:"transfer"`
}

func (s *Supervisor) Handle(_ context.Context, req supervisoripc.Request) (supervisoripc.Envelope, error) {
	if req.PeerUID < 0 {
		return supervisoripc.Envelope{}, errors.New("peer credentials unavailable")
	}
	if req.MessageType == supervisoripc.Hello {
		if req.OwnerInstanceID != s.cfg.OwnerInstanceID {
			return supervisoripc.Envelope{}, errors.New("owner is not authorized")
		}
		if err := s.OpenSession(SessionRequest{OwnerInstanceID: req.OwnerInstanceID, LARMRunID: req.LARMRunID, RuntimeSessionID: req.RuntimeSessionID, SessionNonce: req.SessionNonce, ProtocolVersion: req.ProtocolVersion, ExpiresAt: time.Now().UTC().Add(10 * time.Minute)}); err != nil {
			return supervisoripc.Envelope{}, err
		}
		return s.reply(req, map[string]any{"supervisor_id": s.cfg.SupervisorID, "supervisor_instance_id": s.instanceID, "store_id": s.store.Manifest().StoreID, "policy_version": s.cfg.PolicyVersion, "scope_policy_version": s.cfg.Scope.PolicyVersion, "capabilities": []string{"authority", "register", "spawn", "signal", "wait", "evidence"}, "scope": s.cfg.Scope.Mode})
	}
	if req.MessageType != supervisoripc.RequestMessage {
		return supervisoripc.Envelope{}, errors.New("unknown message type")
	}
	switch req.Operation {
	case "GET_CAPABILITIES":
		return s.reply(req, map[string]any{"protocol_version": supervisoripc.ProtocolVersion, "scope": s.cfg.Scope.Mode, "signals": []string{"SIGTERM", "SIGKILL"}})
	case "GET_STATUS":
		state, err := s.store.State()
		if err != nil {
			return supervisoripc.Envelope{}, err
		}
		return s.reply(req, map[string]any{"supervisor_id": s.cfg.SupervisorID, "supervisor_instance_id": s.instanceID, "store_status": s.store.Status(), "authority": state.Authority, "active_processes": s.ActiveProcesses()})
	case "ACQUIRE_AUTHORITY":
		var p authorityPayload
		if err := decode(req.Payload, &p); err != nil {
			return supervisoripc.Envelope{}, err
		}
		epoch, err := s.AcquireAuthority(req.OwnerInstanceID, req.LARMRunID, req.RuntimeSessionID, p.HistoricalRecordSetDigest)
		if err != nil {
			return supervisoripc.Envelope{}, err
		}
		return s.reply(req, map[string]any{"authority_epoch": epoch})
	case "REGISTER":
		var p registerPayload
		if err := decode(req.Payload, &p); err != nil {
			return supervisoripc.Envelope{}, err
		}
		if err := s.Register(req.OwnerInstanceID, req.LARMRunID, req.RuntimeSessionID, p.Registration, p.Metadata); err != nil {
			return supervisoripc.Envelope{}, err
		}
		return s.reply(req, map[string]any{"registered": true})
	case "SPAWN":
		var p spawnPayload
		if err := decode(req.Payload, &p); err != nil {
			return supervisoripc.Envelope{}, err
		}
		if err := s.Spawn(req.OwnerInstanceID, req.LARMRunID, req.RuntimeSessionID, p.RegistrationID, p.ProcessInstanceID, p.Spec); err != nil {
			return supervisoripc.Envelope{}, err
		}
		return s.reply(req, map[string]any{"spawned": true})
	case "SIGNAL":
		var p signalPayload
		if err := decode(req.Payload, &p); err != nil {
			return supervisoripc.Envelope{}, err
		}
		if err := s.Signal(req.OwnerInstanceID, req.LARMRunID, req.RuntimeSessionID, p.Authorization); err != nil {
			return supervisoripc.Envelope{}, err
		}
		return s.reply(req, map[string]any{"accepted": true})
	case "GET_PROCESS":
		var p struct {
			ProcessInstanceID supervisorcontract.ProcessInstanceID `json:"process_instance_id"`
		}
		if err := decode(req.Payload, &p); err != nil {
			return supervisoripc.Envelope{}, err
		}
		v, err := s.GetProcess(p.ProcessInstanceID)
		if err != nil {
			return supervisoripc.Envelope{}, err
		}
		return s.reply(req, v)
	case "LIST_PROCESSES":
		return s.reply(req, s.ListProcesses())
	case "GET_EVIDENCE":
		var p evidencePayload
		if err := decode(req.Payload, &p); err != nil {
			return supervisoripc.Envelope{}, err
		}
		var v supervisorcontract.PhysicalTerminationAttestation
		var err error
		if p.EvidenceID != "" {
			v, err = s.Evidence(p.EvidenceID)
		} else {
			v, err = s.EvidenceForProcess(p.ProcessInstanceID)
		}
		if err != nil {
			return supervisoripc.Envelope{}, err
		}
		return s.reply(req, v)
	case "GET_CHECKPOINT":
		v, err := s.Checkpoints()
		if err != nil {
			return supervisoripc.Envelope{}, err
		}
		return s.reply(req, v)
	case "GET_DIAGNOSTICS":
		return s.reply(req, s.Diagnostics())
	case "ACKNOWLEDGE":
		var p ackPayload
		if err := decode(req.Payload, &p); err != nil {
			return supervisoripc.Envelope{}, err
		}
		if err := s.Acknowledge(p.RecordID, p.Digest, p.Consumer); err != nil {
			return supervisoripc.Envelope{}, err
		}
		return s.reply(req, map[string]any{"acknowledged": true})
	case "BIND_CORRELATION", "CLOSE_CORRELATION":
		var p struct {
			Binding supervisorcontract.CorrelationBinding `json:"binding"`
		}
		if err := decode(req.Payload, &p); err != nil {
			return supervisoripc.Envelope{}, err
		}
		if err := s.BindCorrelation(req.OwnerInstanceID, req.LARMRunID, req.RuntimeSessionID, p.Binding); err != nil {
			return supervisoripc.Envelope{}, err
		}
		return s.reply(req, map[string]any{"bound": true})
	case "BEGIN_AUTHORITY_TRANSFER", "COMPLETE_AUTHORITY_TRANSFER":
		var p transferPayload
		if err := decode(req.Payload, &p); err != nil {
			return supervisoripc.Envelope{}, err
		}
		if req.Operation == "BEGIN_AUTHORITY_TRANSFER" {
			transfer, err := s.BeginAuthorityTransfer(req.OwnerInstanceID, req.LARMRunID, req.RuntimeSessionID, p.Transfer.HistoricalRecordSetDigest)
			if err != nil {
				return supervisoripc.Envelope{}, err
			}
			return s.reply(req, transfer)
		}
		if err := s.CompleteAuthorityTransfer(p.Transfer); err != nil {
			return supervisoripc.Envelope{}, err
		}
		return s.reply(req, map[string]any{"completed": true})
	default:
		return supervisoripc.Envelope{}, errors.New("unknown supervisor operation")
	}
}

func (s *Supervisor) reply(req supervisoripc.Request, value any) (supervisoripc.Envelope, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return supervisoripc.Envelope{}, err
	}
	return supervisoripc.Envelope{ProtocolVersion: supervisoripc.ProtocolVersion, MessageType: supervisoripc.Response, IPCRequestID: req.IPCRequestID, Payload: data}, nil
}
func decode(data []byte, target any) error {
	if len(data) == 0 {
		return errors.New("request payload is required")
	}
	return json.Unmarshal(data, target)
}
func (s *Supervisor) ListProcesses() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := make([]map[string]any, 0, len(s.processes))
	for id, rec := range s.processes {
		result = append(result, map[string]any{"process_instance_id": id, "pid": rec.identity.PID, "pgid": rec.identity.PGID, "wait_observed": rec.wait.Observed})
	}
	return result
}
