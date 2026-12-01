package supervisor

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"local-ai-runtime/internal/supervisorcontract"
	"local-ai-runtime/internal/supervisorstore"
)

type keyFile struct {
	KeyID      supervisorcontract.SupervisorKeyID `json:"key_id"`
	Generation supervisorcontract.KeyGeneration   `json:"generation"`
	PrivateKey string                             `json:"private_key"`
}

type Supervisor struct {
	cfg        Config
	store      *supervisorstore.Store
	instanceID supervisorcontract.SupervisorInstanceID
	keyID      supervisorcontract.SupervisorKeyID
	privateKey ed25519.PrivateKey
	policy     supervisorcontract.SpawnValidationPolicy
	paths      map[string]string
	mu         *syncMutex
	processes  map[supervisorcontract.ProcessInstanceID]*processRecord
}

// syncMutex is an alias kept local so the lifecycle lock is easy to audit.
type syncMutex struct{ mu chan struct{} }

func newSyncMutex() *syncMutex { m := &syncMutex{make(chan struct{}, 1)}; m.mu <- struct{}{}; return m }
func (m *syncMutex) Lock()     { <-m.mu }
func (m *syncMutex) Unlock()   { m.mu <- struct{}{} }

type processRecord struct {
	reg            supervisorcontract.SpawnRegistration
	spec           supervisorcontract.SpawnSpec
	cmd            *os.Process
	identity       supervisorcontract.ProcessIdentity
	waitDone       chan struct{}
	wait           supervisorcontract.WaitResult
	stdout, stderr capture
}

func Provision(cfg Config) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	for _, path := range []string{cfg.StorePath, cfg.SigningKeyPath, cfg.TrustManifestPath} {
		if _, err := os.Lstat(path); err == nil {
			return fmt.Errorf("refusing to overwrite existing %s", path)
		}
	}
	if err := ensurePrivateParent(filepath.Dir(cfg.StorePath)); err != nil {
		return err
	}
	if err := ensurePrivateParent(filepath.Dir(cfg.SigningKeyPath)); err != nil {
		return err
	}
	if err := ensurePrivateParent(filepath.Dir(cfg.TrustManifestPath)); err != nil {
		return err
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	keyID, err := supervisorcontract.NewUUIDv4()
	if err != nil {
		return err
	}
	kf := keyFile{KeyID: supervisorcontract.SupervisorKeyID(keyID), Generation: 1, PrivateKey: base64.StdEncoding.EncodeToString(priv)}
	encoded, _ := json.Marshal(kf)
	if err := writePrivateExclusive(cfg.SigningKeyPath, encoded); err != nil {
		return err
	}
	store, err := supervisorstore.Initialize(cfg.StorePath, cfg.SupervisorID, supervisorstore.Options{})
	if err != nil {
		return err
	}
	defer store.Close()
	now := time.Now().UTC()
	identityID, _ := supervisorcontract.NewUUIDv4()
	if _, err := store.Commit(supervisorstore.RecordInput{RecordType: supervisorstore.RecordSupervisorIdentity, RecordID: identityID, Timestamp: now,
		Payload: supervisorstore.SupervisorIdentity{SchemaVersion: supervisorcontract.ContractVersion, SupervisorID: cfg.SupervisorID, StableIdentityVersion: "v1"}}); err != nil {
		return err
	}
	manifest := supervisorcontract.TrustManifest{SchemaVersion: supervisorcontract.ContractVersion, SupervisorID: cfg.SupervisorID, PolicyVersion: cfg.PolicyVersion,
		ActiveKey:       supervisorcontract.KeyReference{KeyID: kf.KeyID, Generation: 1, PublicKey: pub, NotBefore: now.Add(-time.Minute), NotAfter: now.Add(10 * 365 * 24 * time.Hour)},
		StoreGeneration: 1, InitialSequence: 1, Integrity: supervisorcontract.IntegrityKnown}
	trustID, _ := supervisorcontract.NewUUIDv4()
	if _, err := store.Commit(supervisorstore.RecordInput{RecordType: supervisorstore.RecordTrustManifest, RecordID: trustID, Timestamp: now, Payload: manifest}); err != nil {
		return err
	}
	return writePrivateExclusive(cfg.TrustManifestPath, mustJSON(manifest))
}

func Open(cfg Config) (*Supervisor, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	store, err := supervisorstore.Open(cfg.StorePath, supervisorstore.Options{})
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(cfg.SigningKeyPath)
	if err != nil {
		store.Close()
		return nil, err
	}
	var kf keyFile
	if err := json.Unmarshal(raw, &kf); err != nil {
		store.Close()
		return nil, errors.New("invalid supervisor signing key metadata")
	}
	priv, err := base64.StdEncoding.DecodeString(kf.PrivateKey)
	if err != nil || len(priv) != ed25519.PrivateKeySize {
		store.Close()
		return nil, errors.New("invalid supervisor signing key")
	}
	state, err := store.State()
	if err != nil {
		store.Close()
		return nil, err
	}
	if state.TrustManifest == nil || state.TrustManifest.SupervisorID != cfg.SupervisorID || state.TrustManifest.ActiveKey.KeyID != kf.KeyID ||
		!bytes.Equal(ed25519.PublicKey(ed25519.PrivateKey(priv).Public().(ed25519.PublicKey)), state.TrustManifest.ActiveKey.PublicKey) {
		store.Close()
		return nil, errors.New("signing key does not match durable trust manifest")
	}
	trustRaw, err := os.ReadFile(cfg.TrustManifestPath)
	if err != nil {
		store.Close()
		return nil, errors.New("trust manifest file is unavailable")
	}
	var configuredTrust supervisorcontract.TrustManifest
	if json.Unmarshal(trustRaw, &configuredTrust) != nil || configuredTrust.ActiveKey.KeyID != state.TrustManifest.ActiveKey.KeyID ||
		configuredTrust.StoreGeneration != state.TrustManifest.StoreGeneration {
		store.Close()
		return nil, errors.New("trust manifest file does not match the durable Store")
	}
	instance, err := supervisorcontract.NewUUIDv4()
	if err != nil {
		store.Close()
		return nil, err
	}
	policy, paths := cfg.validationPolicy()
	s := &Supervisor{cfg: cfg, store: store, instanceID: supervisorcontract.SupervisorInstanceID(instance), keyID: kf.KeyID,
		privateKey: ed25519.PrivateKey(priv), policy: policy, paths: paths, processes: map[supervisorcontract.ProcessInstanceID]*processRecord{}, mu: newSyncMutex()}
	id, _ := supervisorcontract.NewUUIDv4()
	if _, err := store.Commit(supervisorstore.RecordInput{RecordType: supervisorstore.RecordSupervisorInstance, RecordID: id, Timestamp: time.Now().UTC(),
		Payload: supervisorstore.SupervisorInstance{SchemaVersion: supervisorcontract.ContractVersion, SupervisorID: cfg.SupervisorID, SupervisorInstanceID: s.instanceID}}); err != nil {
		store.Close()
		return nil, err
	}
	return s, nil
}

func writePrivateExclusive(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := f.Chmod(0600); err != nil {
		return err
	}
	_, err = f.Write(data)
	return err
}

func ensurePrivateParent(path string) error {
	if err := os.MkdirAll(path, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("provisioning parent must be a private, non-symlink directory: %s", path)
	}
	return nil
}
func mustJSON(v any) []byte                                               { b, _ := json.Marshal(v); return b }
func (s *Supervisor) Close() error                                        { return s.store.Close() }
func (s *Supervisor) ID() supervisorcontract.SupervisorID                 { return s.cfg.SupervisorID }
func (s *Supervisor) InstanceID() supervisorcontract.SupervisorInstanceID { return s.instanceID }
func (s *Supervisor) Store() *supervisorstore.Store                       { return s.store }
