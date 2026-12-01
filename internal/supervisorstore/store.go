package supervisorstore

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"local-ai-runtime/internal/supervisorcontract"
)

type Store struct {
	mu              sync.RWMutex
	path            string
	manifest        StoreManifest
	journal         *os.File
	lock            *os.File
	state           State
	status          StoreStatus
	maxRecordBytes  int
	maxPayloadBytes int
	faults          *TestFaults
	uncertain       bool
}

func Initialize(path string, supervisorID supervisorcontract.SupervisorID, opts Options) (*Store, error) {
	if path == "" {
		return nil, storeError("initialize", ErrInvalidInput, errors.New("path is required"))
	}
	if err := supervisorcontract.ValidateIdentity(string(supervisorID), "store", "supervisor_id"); err != nil {
		return nil, contractError("initialize", err)
	}
	if opts.Faults != nil && opts.Faults.BeforeInitialize != nil {
		if err := opts.Faults.BeforeInitialize(); err != nil {
			return nil, storeError("initialize", err, nil)
		}
	}
	if _, err := os.Lstat(path); err == nil {
		return nil, storeError("initialize", ErrAlreadyExists, nil)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, storeError("initialize", ErrAlreadyExists, err)
	}
	parent := filepath.Dir(path)
	if info, err := os.Stat(parent); err != nil || !info.IsDir() {
		if err == nil {
			err = errors.New("parent directory must be an existing directory")
		}
		return nil, storeError("initialize", ErrUnsupported, err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil, storeError("initialize", ErrAlreadyExists, err)
		}
		return nil, err
	}
	cleanup := true
	defer func() {
		if cleanup {
			// Do not remove the directory: a failed initialization is diagnostic
			// evidence and must never overwrite a pre-existing path.
		}
	}()
	id, err := supervisorcontract.NewUUIDv4()
	if err != nil {
		return nil, err
	}
	manifest := StoreManifest{
		SchemaVersion:   supervisorcontract.ContractVersion,
		EnvelopeVersion: EnvelopeVersion,
		StoreID:         id,
		SupervisorID:    supervisorID,
		StoreGeneration: 1,
		InitialSequence: 1,
		Journal:         "records.log",
	}
	if err := writePrivateFile(filepath.Join(path, "manifest.json"), mustJSON(manifest), opts.Faults); err != nil {
		return nil, storeError("initialize manifest", ErrCorrupt, err)
	}
	lockPath := filepath.Join(path, "store.lock")
	lock, err := os.OpenFile(lockPath, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, storeError("initialize lock", ErrCorrupt, err)
	}
	if err := lock.Close(); err != nil {
		return nil, err
	}
	journalPath := filepath.Join(path, manifest.Journal)
	journal, err := os.OpenFile(journalPath, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, storeError("initialize journal", ErrCorrupt, err)
	}
	if _, err := journal.Write([]byte(JournalMagic)); err != nil {
		_ = journal.Close()
		return nil, err
	}
	if err := journal.Sync(); err != nil {
		_ = journal.Close()
		return nil, storeError("initialize journal sync", ErrCommitUncertain, err)
	}
	if err := journal.Close(); err != nil {
		return nil, err
	}
	if err := syncDirectory(path); err != nil {
		return nil, storeError("initialize directory sync", ErrCommitUncertain, err)
	}
	cleanup = false
	return Open(path, opts)
}

func Open(path string, opts Options) (*Store, error) {
	if path == "" {
		return nil, storeError("open", ErrInvalidInput, errors.New("path is required"))
	}
	if opts.Faults != nil && opts.Faults.BeforeOpen != nil {
		if err := opts.Faults.BeforeOpen(); err != nil {
			return nil, storeError("open", err, nil)
		}
	}
	maxRecord, maxPayload := limits(opts)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, storeError("open", ErrUnsupported, errors.New("store path must be a private non-symlink directory"))
	}
	manifest, err := readManifest(filepath.Join(path, "manifest.json"), opts.Faults)
	if err != nil {
		return nil, err
	}
	if manifest.EnvelopeVersion != EnvelopeVersion || manifest.SchemaVersion != supervisorcontract.ContractVersion ||
		manifest.StoreID == "" || manifest.Journal == "" {
		return nil, storeError("open manifest", ErrIncompatible, errors.New("unsupported or incomplete manifest"))
	}
	lock, err := openWriterLock(filepath.Join(path, "store.lock"), func() error {
		if opts.Faults != nil && opts.Faults.BeforeLock != nil {
			return opts.Faults.BeforeLock()
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrLocked) {
			return nil, storeError("open lock", ErrLocked, nil)
		}
		return nil, storeError("open lock", ErrCorrupt, err)
	}
	journalPath := filepath.Join(path, manifest.Journal)
	journal, err := openRegular(journalPath, os.O_RDWR)
	if err != nil {
		_ = unlockWriterLock(lock)
		return nil, storeError("open journal", ErrCorrupt, err)
	}
	s := &Store{
		path: path, manifest: manifest, journal: journal, lock: lock,
		status: StatusValid, maxRecordBytes: maxRecord, maxPayloadBytes: maxPayload,
		faults: opts.Faults,
	}
	state, err := s.replayFileLocked(journal)
	if err != nil {
		_ = journal.Close()
		_ = unlockWriterLock(lock)
		if errors.Is(err, ErrIncompatible) {
			return nil, err
		}
		return nil, storeError("replay", ErrCorrupt, err)
	}
	s.state = state
	s.state.StoreID = manifest.StoreID
	s.state.SupervisorID = manifest.SupervisorID
	return s, nil
}

func limits(opts Options) (int, int) {
	record, payload := opts.MaxRecordBytes, opts.MaxPayloadBytes
	if record <= 0 {
		record = DefaultMaxRecordBytes
	}
	if payload <= 0 {
		payload = DefaultMaxPayloadBytes
	}
	if payload >= record {
		payload = record / 2
	}
	return record, payload
}

func (s *Store) Status() StoreStatus {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.status
}

func (s *Store) Manifest() StoreManifest {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.manifest
}

func (s *Store) State() (State, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.status == StatusClosed {
		return State{}, ErrClosed
	}
	return cloneState(s.state), nil
}

func (s *Store) Commit(input RecordInput) (CommitResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureWritableLocked(); err != nil {
		return CommitResult{}, err
	}
	payload, err := marshalPayload(input.Payload)
	if err != nil {
		return CommitResult{}, storeError("commit payload", ErrInvalidInput, err)
	}
	if input.RecordType == "" || input.RecordID == "" || input.Timestamp.IsZero() {
		return CommitResult{}, storeError("commit", ErrInvalidInput, errors.New("record type, record ID, and supplied timestamp are required"))
	}
	if err := supervisorcontract.ValidateIdentity(input.RecordID, "envelope", "record_id"); err != nil {
		return CommitResult{}, contractError("commit", err)
	}
	if len(payload) > s.maxPayloadBytes {
		return CommitResult{}, storeError("commit", ErrRecordTooLarge, nil)
	}
	if previous, ok := findRecordID(s.state.Records, input.RecordID); ok {
		digest := payloadDigest(payload)
		if previous.RecordType == input.RecordType && previous.PayloadDigest == digest {
			return CommitResult{Envelope: cloneEnvelope(previous), Replayed: true}, nil
		}
		return CommitResult{}, storeError("commit", ErrRecordConflict, nil)
	}
	if err := s.validatePayloadLocked(input.RecordType, payload, input.Timestamp); err != nil {
		return CommitResult{}, err
	}
	if err := s.validateDomainTransitionLocked(input.RecordType, payload); err != nil {
		return CommitResult{}, err
	}
	next, err := nextSequence(s.state.Sequence)
	if err != nil {
		return CommitResult{}, err
	}
	env := Envelope{
		SchemaVersion: supervisorcontract.ContractVersion, RecordType: input.RecordType, RecordID: input.RecordID,
		StoreID: s.manifest.StoreID, SupervisorID: s.manifest.SupervisorID, Sequence: next,
		PreviousDigest: s.state.LastDigest, Payload: payload, PayloadDigest: payloadDigest(payload),
		Timestamp: input.Timestamp.UTC(), CorrelationRefs: sortedStrings(input.CorrelationRefs),
		KeyID: input.KeyID, Signature: append([]byte(nil), input.Signature...),
	}
	env.RecordDigest = envelopeDigest(env)
	if err := validateEnvelope(env, s.manifest, s.state.Sequence, s.state.LastDigest, s.maxRecordBytes); err != nil {
		return CommitResult{}, err
	}
	frame, err := encodeFrame(env, s.maxRecordBytes)
	if err != nil {
		return CommitResult{}, err
	}
	wrote, err := s.appendFrameLocked(frame)
	if err != nil {
		if wrote {
			s.uncertain = true
			s.status = StatusUncertain
			return CommitResult{}, storeError("commit write", ErrCommitUncertain, err)
		}
		return CommitResult{}, err
	}
	if s.faults != nil && s.faults.AfterWrite != nil {
		if err := s.faults.AfterWrite(); err != nil {
			s.uncertain = true
			s.status = StatusUncertain
			return CommitResult{}, storeError("commit after write", ErrCommitUncertain, err)
		}
	}
	if s.faults != nil && s.faults.BeforeSync != nil {
		if err := s.faults.BeforeSync(); err != nil {
			s.uncertain = true
			s.status = StatusUncertain
			return CommitResult{}, storeError("commit sync", ErrCommitUncertain, err)
		}
	}
	if err := s.journal.Sync(); err != nil {
		s.uncertain = true
		s.status = StatusUncertain
		return CommitResult{}, storeError("commit sync", ErrCommitUncertain, err)
	}
	if s.faults != nil && s.faults.AfterSync != nil {
		if err := s.faults.AfterSync(); err != nil {
			s.uncertain = true
			s.status = StatusUncertain
			return CommitResult{}, storeError("commit after sync", ErrCommitUncertain, err)
		}
	}
	if s.faults != nil && s.faults.BeforePublish != nil {
		if err := s.faults.BeforePublish(); err != nil {
			s.uncertain = true
			s.status = StatusUncertain
			return CommitResult{}, storeError("commit publish", ErrCommitUncertain, err)
		}
	}
	nextState, err := applyEnvelope(s.state, env)
	if err != nil {
		s.uncertain = true
		s.status = StatusUncertain
		return CommitResult{}, storeError("commit publish", ErrCommitUncertain, err)
	}
	s.state = nextState
	return CommitResult{Envelope: cloneEnvelope(env)}, nil
}

func (s *Store) Records(query RecordQuery) ([]Envelope, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.status == StatusClosed {
		return nil, ErrClosed
	}
	out := make([]Envelope, 0)
	for _, record := range s.state.Records {
		if query.RecordType != "" && record.RecordType != query.RecordType {
			continue
		}
		if query.RecordID != "" && record.RecordID != query.RecordID {
			continue
		}
		if query.CorrelationRef != "" && !contains(record.CorrelationRefs, query.CorrelationRef) {
			continue
		}
		out = append(out, cloneEnvelope(record))
		if query.Limit > 0 && len(out) >= query.Limit {
			break
		}
	}
	return out, nil
}

func (s *Store) Evidence(id string) (supervisorcontract.PhysicalTerminationAttestation, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.status == StatusClosed {
		return supervisorcontract.PhysicalTerminationAttestation{}, ErrClosed
	}
	evidence, ok := s.state.Evidence[id]
	if !ok {
		return supervisorcontract.PhysicalTerminationAttestation{}, ErrNotFound
	}
	return cloneEvidence(evidence), nil
}

func (s *Store) Checkpoints() (Checkpoints, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.status == StatusClosed {
		return Checkpoints{}, ErrClosed
	}
	out := Checkpoints{}
	for _, value := range s.state.RuntimeCheckpoints {
		out.Runtime = append(out.Runtime, value)
	}
	for _, value := range s.state.SupervisorCheckpoints {
		out.Supervisor = append(out.Supervisor, value)
	}
	sort.Slice(out.Runtime, func(i, j int) bool {
		return out.Runtime[i].RuntimeJournalSequence < out.Runtime[j].RuntimeJournalSequence
	})
	sort.Slice(out.Supervisor, func(i, j int) bool {
		return out.Supervisor[i].SupervisorSequence < out.Supervisor[j].SupervisorSequence
	})
	return out, nil
}

func (s *Store) Replay() (State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status == StatusClosed {
		return State{}, ErrClosed
	}
	state, err := s.replayFileLocked(s.journal)
	if err != nil {
		return State{}, storeError("replay", ErrCorrupt, err)
	}
	state.StoreID = s.manifest.StoreID
	state.SupervisorID = s.manifest.SupervisorID
	return state, nil
}

func (s *Store) CompareRuntimeCheckpoint(checkpoint supervisorcontract.RuntimeCheckpoint) (CheckpointComparison, error) {
	if err := supervisorcontract.ValidateRuntimeCheckpoint(checkpoint); err != nil {
		return CheckpointComparison{}, contractError("compare runtime checkpoint", err)
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.status == StatusClosed {
		return CheckpointComparison{}, ErrClosed
	}
	for _, known := range s.state.RuntimeCheckpoints {
		if known.RuntimeJournalGeneration == checkpoint.RuntimeJournalGeneration &&
			known.RuntimeJournalSequence == checkpoint.RuntimeJournalSequence {
			if known.RuntimeJournalDigest != checkpoint.RuntimeJournalDigest {
				return CheckpointComparison{Integrity: supervisorcontract.IntegrityInvalid, Reason: "checkpoint digest differs"}, nil
			}
			return CheckpointComparison{Integrity: supervisorcontract.IntegrityKnown, Current: true, Reason: "checkpoint matches durable history"}, nil
		}
	}
	return CheckpointComparison{
		Integrity: supervisorcontract.RollbackNotDemonstrable,
		Reason:    "no independent external freshness anchor is stored",
	}, nil
}

func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status == StatusClosed {
		return nil
	}
	var first error
	if s.journal != nil {
		if err := s.journal.Close(); err != nil {
			first = err
		}
	}
	if err := unlockWriterLock(s.lock); err != nil && first == nil {
		first = err
	}
	s.status = StatusClosed
	return first
}

func (s *Store) ensureWritableLocked() error {
	if s.status == StatusClosed {
		return ErrClosed
	}
	if s.uncertain || s.status == StatusUncertain {
		return ErrCommitUncertain
	}
	if s.status != StatusValid {
		return storeError("commit", ErrCorrupt, errors.New("store is not writable"))
	}
	return nil
}

func (s *Store) appendFrameLocked(frame []byte) (bool, error) {
	if s.faults != nil && s.faults.BeforeWrite != nil {
		if err := s.faults.BeforeWrite(); err != nil {
			return false, err
		}
	}
	if s.faults != nil && s.faults.PartialWrite > 0 && s.faults.PartialWrite < len(frame) {
		n, err := s.journal.Write(frame[:s.faults.PartialWrite])
		if err != nil {
			return n > 0, err
		}
		return n > 0, io.ErrShortWrite
	}
	n, err := s.journal.Write(frame)
	return n > 0, err
}

func (s *Store) replayFileLocked(file *os.File) (State, error) {
	if s.faults != nil && s.faults.BeforeRead != nil {
		if err := s.faults.BeforeRead(); err != nil {
			return State{}, err
		}
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return State{}, err
	}
	header := make([]byte, len(JournalMagic))
	if _, err := io.ReadFull(file, header); err != nil {
		return State{}, fmt.Errorf("%w: missing journal header: %v", ErrIncompleteTail, err)
	}
	if string(header) != JournalMagic {
		return State{}, fmt.Errorf("%w: invalid journal magic", ErrIncompatible)
	}
	state := newState(s.manifest)
	for {
		var length uint64
		err := binary.Read(file, binary.BigEndian, &length)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return State{}, fmt.Errorf("%w: incomplete frame length", ErrIncompleteTail)
		}
		if length == 0 || length > uint64(s.maxRecordBytes) {
			return State{}, fmt.Errorf("%w: frame length %d", ErrRecordTooLarge, length)
		}
		data := make([]byte, int(length))
		if _, err := io.ReadFull(file, data); err != nil {
			return State{}, fmt.Errorf("%w: %v", ErrIncompleteTail, err)
		}
		var expected uint32
		if err := binary.Read(file, binary.BigEndian, &expected); err != nil {
			return State{}, fmt.Errorf("%w: missing frame checksum", ErrIncompleteTail)
		}
		if crc32.ChecksumIEEE(data) != expected {
			return State{}, fmt.Errorf("%w: frame checksum mismatch", ErrCorrupt)
		}
		var env Envelope
		if err := decodeJSON(data, &env); err != nil {
			return State{}, fmt.Errorf("%w: envelope decode: %v", ErrCorrupt, err)
		}
		if err := validateEnvelope(env, s.manifest, state.Sequence, state.LastDigest, s.maxRecordBytes); err != nil {
			return State{}, err
		}
		if err := validatePayloadState(env.RecordType, env.Payload, env.Timestamp, state); err != nil {
			return State{}, err
		}
		if err := s.validateDomainTransitionState(state, env.RecordType, env.Payload); err != nil {
			return State{}, err
		}
		state, err = applyEnvelope(state, env)
		if err != nil {
			return State{}, err
		}
	}
	_, _ = file.Seek(0, io.SeekEnd)
	return state, nil
}

func newState(manifest StoreManifest) State {
	return State{
		StoreID: manifest.StoreID, SupervisorID: manifest.SupervisorID,
		Integrity:             supervisorcontract.IntegrityKnown,
		Sessions:              make(map[supervisorcontract.RuntimeSessionID]supervisorcontract.RuntimeSession),
		Registrations:         make(map[supervisorcontract.RegistrationID]supervisorcontract.SpawnRegistration),
		ProcessIdentities:     make(map[supervisorcontract.ProcessInstanceID]supervisorcontract.ProcessIdentity),
		Signals:               make(map[supervisorcontract.AuthorizationID]supervisorcontract.SignalRecord),
		Evidence:              make(map[string]supervisorcontract.PhysicalTerminationAttestation),
		Correlations:          make(map[supervisorcontract.RegistrationID]supervisorcontract.CorrelationBinding),
		Acceptances:           make(map[string]supervisorcontract.ProcessTerminationAcceptance),
		RuntimeCheckpoints:    make(map[string]supervisorcontract.RuntimeCheckpoint),
		SupervisorCheckpoints: make(map[string]supervisorcontract.SupervisorCheckpoint),
	}
}

func nextSequence(previous supervisorcontract.SupervisorSequence) (supervisorcontract.SupervisorSequence, error) {
	next := previous + 1
	if err := supervisorcontract.ValidateSequenceIncrement(previous, next); err != nil {
		return 0, contractError("sequence", err)
	}
	return next, nil
}

func payloadDigest(payload []byte) string {
	return string(supervisorcontract.ComputeFingerprint("larm/supervisorstore/payload/v1", string(payload)))
}

func envelopeDigest(env Envelope) string {
	refs := strings.Join(env.CorrelationRefs, "\x00")
	return string(supervisorcontract.ComputeFingerprint("larm/supervisorstore/envelope/v1",
		env.SchemaVersion, string(env.RecordType), env.RecordID, env.StoreID,
		string(env.SupervisorID), fmt.Sprint(env.Sequence), env.PreviousDigest,
		string(env.Payload), env.PayloadDigest, env.Timestamp.UTC().Format(time.RFC3339Nano),
		refs, string(env.KeyID), hex.EncodeToString(env.Signature)))
}

func validateEnvelope(env Envelope, manifest StoreManifest, previous supervisorcontract.SupervisorSequence, previousDigest string, max int) error {
	if env.SchemaVersion != supervisorcontract.ContractVersion || env.StoreID != manifest.StoreID ||
		env.SupervisorID != manifest.SupervisorID || env.RecordType == "" {
		return storeError("envelope", ErrIncompatible, errors.New("envelope identity or version mismatch"))
	}
	if err := supervisorcontract.ValidateIdentity(env.RecordID, "envelope", "record_id"); err != nil {
		return contractError("envelope", err)
	}
	if env.Sequence == 0 {
		return contractError("envelope", errors.New("sequence must be positive"))
	}
	if err := supervisorcontract.ValidateSequenceIncrement(previous, env.Sequence); err != nil {
		return contractError("envelope", err)
	}
	if env.PreviousDigest != previousDigest {
		return storeError("envelope", ErrCorrupt, errors.New("previous digest does not match chain"))
	}
	if len(env.Payload) == 0 || len(env.Payload) > max {
		return storeError("envelope", ErrRecordTooLarge, nil)
	}
	if env.Timestamp.IsZero() {
		return storeError("envelope", ErrInvalidInput, errors.New("timestamp is required"))
	}
	if env.PayloadDigest != payloadDigest(env.Payload) || env.RecordDigest != envelopeDigest(env) {
		return storeError("envelope", ErrCorrupt, errors.New("payload or record digest mismatch"))
	}
	if err := validateRecordType(env.RecordType); err != nil {
		return err
	}
	return nil
}

func validateRecordType(kind RecordType) error {
	switch kind {
	case RecordSupervisorIdentity, RecordSupervisorInstance, RecordRuntimeAuthority,
		RecordAuthorityTransfer, RecordRuntimeSession, RecordSpawnRegistration,
		RecordSpawnMetadata, RecordProcessIdentity, RecordSignalAuthorization,
		RecordSignal, RecordSyscallResult, RecordPhysicalTermination, RecordWaitResult,
		RecordCorrelationBinding, RecordAcceptance, RecordTrustManifest,
		RecordKeyRotation, RecordKeyRevocation, RecordRuntimeCheckpoint,
		RecordSupervisorCheckpoint, RecordAcknowledgement, RecordConfirmation:
		return nil
	default:
		return storeError("record type", ErrIncompatible, errors.New("unknown record type"))
	}
}

func encodeFrame(env Envelope, max int) ([]byte, error) {
	data, err := json.Marshal(env)
	if err != nil {
		return nil, err
	}
	if len(data) > max {
		return nil, storeError("encode frame", ErrRecordTooLarge, nil)
	}
	var frame bytes.Buffer
	if err := binary.Write(&frame, binary.BigEndian, uint64(len(data))); err != nil {
		return nil, err
	}
	if _, err := frame.Write(data); err != nil {
		return nil, err
	}
	if err := binary.Write(&frame, binary.BigEndian, crc32.ChecksumIEEE(data)); err != nil {
		return nil, err
	}
	return frame.Bytes(), nil
}

func decodeJSON(data []byte, value any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	return decoder.Decode(value)
}

func marshalPayload(value any) ([]byte, error) {
	if value == nil {
		return nil, errors.New("payload is required")
	}
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, data); err != nil {
		return nil, err
	}
	return compact.Bytes(), nil
}

func readManifest(path string, faults *TestFaults) (StoreManifest, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return StoreManifest{}, storeError("read manifest", ErrCorrupt, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return StoreManifest{}, storeError("read manifest", ErrUnsupported, errors.New("manifest must be a private regular file"))
	}
	if links, err := linkCount(path); err != nil {
		return StoreManifest{}, storeError("read manifest", ErrCorrupt, err)
	} else if links > 1 {
		return StoreManifest{}, storeError("read manifest", ErrUnsupported, errors.New("manifest hard links are not supported"))
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return StoreManifest{}, storeError("read manifest", ErrCorrupt, err)
	}
	var manifest StoreManifest
	if err := decodeJSON(data, &manifest); err != nil {
		return StoreManifest{}, storeError("read manifest", ErrCorrupt, err)
	}
	if err := supervisorcontract.ValidateIdentity(manifest.StoreID, "store_manifest", "store_id"); err != nil {
		// StoreID has the same UUIDv4 wire format but is not a contract identity.
		return StoreManifest{}, contractError("read manifest", err)
	}
	if err := supervisorcontract.ValidateIdentity(string(manifest.SupervisorID), "store_manifest", "supervisor_id"); err != nil {
		return StoreManifest{}, contractError("read manifest", err)
	}
	if manifest.StoreGeneration == 0 || manifest.InitialSequence == 0 {
		return StoreManifest{}, storeError("read manifest", ErrIncompatible, errors.New("manifest generation and initial sequence are required"))
	}
	return manifest, nil
}

func writePrivateFile(path string, data []byte, faults *TestFaults) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer file.Close()
	if _, err := file.Write(data); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	return nil
}

func openRegular(path string, flags int) (*os.File, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("journal must be a private, unlinked regular file")
	}
	if links, err := linkCount(path); err != nil {
		return nil, err
	} else if links > 1 {
		return nil, errors.New("journal hard links are not supported")
	}
	return os.OpenFile(path, flags, 0600)
}

func syncDirectory(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func findRecordID(records []Envelope, id string) (Envelope, bool) {
	for _, record := range records {
		if record.RecordID == id {
			return record, true
		}
	}
	return Envelope{}, false
}

func sortedStrings(values []string) []string {
	out := append([]string(nil), values...)
	sort.Strings(out)
	return out
}

func contains(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func mustJSON(value any) []byte {
	data, _ := json.Marshal(value)
	return data
}
