package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
	"local-ai-runtime/internal/config"
	"local-ai-runtime/internal/corecontract"
	"local-ai-runtime/internal/inference"
	"local-ai-runtime/internal/supervisor"
	"local-ai-runtime/internal/supervisorcontract"
	"local-ai-runtime/internal/supervisoripc"
	"local-ai-runtime/internal/supervisorstore"
)

const criticalRuntimeHelper = "LARM_RUNTIME_CRITICAL_HELPER"

// TestSupervisorRuntimeRecoveryAfterSIGKILL is opt-in because it starts and
// kills real independent processes. Without the operator opt-in it is
// reported as unsupported by the suite, never as a passing physical test.
func TestSupervisorRuntimeRecoveryAfterSIGKILL(t *testing.T) {
	if os.Getenv("LARM_PHYSICAL_INTEGRATION") != "1" {
		t.Skip("set LARM_PHYSICAL_INTEGRATION=1 to run the real-process integration")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	socketDir, err := os.MkdirTemp("/tmp", "lr-")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(socketDir, 0700); err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(socketDir)
	binary := filepath.Join(dir, "critical-runtime.test")
	if err := copyFile(os.Args[0], binary, 0700); err != nil {
		t.Fatal(err)
	}
	modelPath := filepath.Join(dir, "fixture.gguf")
	if err := os.WriteFile(modelPath, []byte("controlled integration fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	port := freePort(t)
	model := config.ModelConfig{Path: modelPath, Port: port, Context: 128, Batch: 128, UBatch: 64, GPULayers: "all", Parallel: 1}
	journalPath := filepath.Join(dir, "runtime.json")
	journal, err := inference.OpenJournal(inference.JournalOptions{Path: journalPath, Durability: "sync", MaxRecords: 100})
	if err != nil {
		t.Fatal(err)
	}
	owner := journal.OwnerInstanceID()
	digest := fileDigest(t, binary)
	supervisorCfg := supervisor.Config{
		SupervisorID: "00000000-0000-4000-8000-000000000001", OwnerInstanceID: supervisorcontract.OwnerInstanceID(owner),
		SocketPath: filepath.Join(socketDir, "s.sock"), StorePath: filepath.Join(dir, "store"),
		TrustManifestPath: filepath.Join(dir, "trust.json"), SigningKeyPath: filepath.Join(dir, "key.json"),
		PolicyVersion: "supervisor-policy-v1", ExecutableAllowlist: []supervisor.ExecutableRule{{
			ID: "critical-runtime-backend", Path: binary, Digests: []supervisorcontract.ExecutableDigest{digest},
			Args: [][]string{{binary, "-m", model.Path, "--host", "127.0.0.1", "--port", strconv.Itoa(port), "-c", "128", "-b", "128", "-ub", "64", "-ngl", "all", "--parallel", "1"}},
		}}, EnvironmentAllowlist: []string{criticalRuntimeHelper}, WorkingDirectoryAllowlist: []string{dir}, Scope: supervisor.ScopeConfig{Mode: supervisorcontract.OBSERVED, ExplicitOptIn: true, PolicyVersion: "scope-v1", RequireEnumeration: true},
		IPCLimits: supervisor.IPCLimits{MaxConnections: 16, MaxFrameBytes: 1 << 20, MaxInFlight: 16}, OutputCapture: supervisor.OutputLimits{MaxBytes: 1 << 20, DrainGrace: time.Second},
	}
	if err := supervisor.Provision(supervisorCfg); err != nil {
		t.Fatal(err)
	}
	store, err := supervisorstore.Open(supervisorCfg.StorePath, supervisorstore.Options{})
	if err != nil {
		t.Fatal(err)
	}
	storeID := store.Manifest().StoreID
	_ = store.Close()
	supervisorCfgPath := filepath.Join(dir, "supervisor.yaml")
	writeYAML(t, supervisorCfgPath, supervisorCfg)
	supervisorProc := startHelper(t, binary, "supervisor", "LARM_CRITICAL_CONFIG="+supervisorCfgPath)
	defer killAndWait(supervisorProc)
	waitSupervisor(t, supervisorCfg.SocketPath, supervisorcontract.OwnerInstanceID(owner))
	runtimeCfg := config.Config{Runtime: config.RuntimeConfig{Backend: "llamacpp", Binary: binary, StartupTimeout: "5s", ShutdownTimeout: "3s"}, Lifecycle: config.LifecycleConfig{Mode: "supervisor", Supervisor: config.SupervisorLifecycleConfig{OwnerInstanceID: owner, SupervisorID: string(supervisorCfg.SupervisorID), StoreID: storeID, SocketPath: supervisorCfg.SocketPath, TrustManifestPath: supervisorCfg.TrustManifestPath, ConnectTimeout: "2s", RequestTimeout: "2s", Scope: "observed", ExecutableID: "critical-runtime-backend", WorkingDirectory: dir, Environment: map[string]string{criticalRuntimeHelper: "backend"}}}, Recovery: config.RecoveryConfig{JournalPath: journalPath, Durability: "sync", MaxRecords: 100}, Models: map[string]config.ModelConfig{"fixture": model}}
	configPath := filepath.Join(dir, "runtime.yaml")
	writeYAML(t, configPath, runtimeCfg)
	initial := filepath.Join(dir, "initial.json")
	active := filepath.Join(dir, "inference-active")
	runtimeProc := startHelper(t, binary, "runtime", "LARM_RUNTIME_CONFIG="+configPath, "LARM_RUNTIME_RESULT="+initial, "LARM_RUNTIME_PHASE=initial", "LARM_RUNTIME_ACTIVE="+active)
	waitFile(t, initial, 10*time.Second)
	var initialResult map[string]any
	readJSON(t, initial, &initialResult)
	if message, ok := initialResult["error"].(string); ok && message != "" {
		t.Fatalf("initial runtime failed: %s", message)
	}
	waitFile(t, active, 10*time.Second)
	if err := runtimeProc.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = runtimeProc.Wait()
	if _, err := os.Stat(supervisorCfg.SocketPath); err != nil {
		t.Fatalf("supervisor did not survive Runtime SIGKILL: %v", err)
	}
	recovery := filepath.Join(dir, "recovery.json")
	restarted := startHelper(t, binary, "runtime", "LARM_RUNTIME_CONFIG="+configPath, "LARM_RUNTIME_RESULT="+recovery, "LARM_RUNTIME_PHASE=recovery")
	waitFile(t, recovery, 15*time.Second)
	if err := restarted.Wait(); err != nil {
		t.Fatal(err)
	}
	var result struct {
		Reconciled bool   `json:"reconciled"`
		Restarted  bool   `json:"restarted"`
		Error      string `json:"error"`
	}
	readJSON(t, recovery, &result)
	if !result.Reconciled || !result.Restarted {
		t.Fatalf("recovery did not reconcile and admit a new process: %+v", result)
	}
}

func runCriticalRuntimeBackend() {
	port := 0
	for i, arg := range os.Args {
		if arg == "--port" && i+1 < len(os.Args) {
			port, _ = strconv.Atoi(os.Args[i+1])
		}
	}
	marker := os.Getenv("LARM_RUNTIME_ACTIVE")
	server := &http.Server{Addr: "127.0.0.1:" + strconv.Itoa(port), Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			w.WriteHeader(http.StatusOK)
			return
		}
		if r.URL.Path == "/v1/chat/completions" {
			if marker != "" {
				_ = os.WriteFile(marker, []byte("active"), 0600)
			}
			select {}
		}
		http.NotFound(w, r)
	})}
	go func() { _ = server.ListenAndServe() }()
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM)
	<-signals
	_ = server.Close()
	os.Exit(0)
}

func runCriticalRuntimeSupervisor() {
	cfg, err := supervisor.LoadConfig(os.Getenv("LARM_CRITICAL_CONFIG"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "critical supervisor config:", err)
		os.Exit(1)
	}
	s, err := supervisor.Open(cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, "critical supervisor open:", err)
		os.Exit(1)
	}
	defer s.Close()
	server, err := supervisoripc.NewServer(cfg.SocketPath, s, cfg.IPCLimits.MaxFrameBytes, cfg.IPCLimits.MaxConnections)
	if err != nil || server.Listen() != nil {
		fmt.Fprintln(os.Stderr, "critical supervisor listen:", err)
		os.Exit(1)
	}
	defer server.Close()
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM)
	<-signals
}

func runCriticalRuntimeManager() {
	cfg, err := config.Load(os.Getenv("LARM_RUNTIME_CONFIG"))
	if err != nil {
		os.Exit(1)
	}
	journal, err := inference.OpenJournal(inference.JournalOptions{Path: cfg.Recovery.JournalPath, Durability: cfg.Recovery.Durability, MaxRecords: cfg.Recovery.MaxRecords})
	if err != nil {
		os.Exit(1)
	}
	m := NewManager(cfg, journal)
	phase := os.Getenv("LARM_RUNTIME_PHASE")
	if phase == "initial" {
		err = m.Start(context.Background(), "fixture")
		if err == nil {
			_ = os.WriteFile(os.Getenv("LARM_RUNTIME_RESULT"), []byte(`{"started":true}`), 0600)
			_ = os.WriteFile(os.Getenv("LARM_RUNTIME_ACTIVE"), []byte("ready"), 0600)
			req, _ := http.NewRequest(http.MethodPost, "http://127.0.0.1:"+strconv.Itoa(cfg.Models["fixture"].Port)+"/v1/chat/completions", nil)
			go func() { _, _ = http.DefaultClient.Do(req) }()
			select {}
		}
	} else {
		var instanceID string
		for _, instance := range m.ProcessInstances() {
			instanceID = instance.ProcessInstanceID
		}
		err = m.RequestProcessTermination(context.Background(), instanceID)
		if err == nil {
			err = m.ReconcileProcess(context.Background(), corecontract.ProcessReconciliationRequest{OperationKey: "critical-recovery", ProcessInstanceID: instanceID, OwnerInstanceID: journal.OwnerInstanceID()})
		}
		restarted := false
		if err == nil {
			err = m.Start(context.Background(), "fixture")
			restarted = err == nil
			if err == nil {
				err = m.Stop(context.Background(), "fixture")
			}
		}
		data, _ := json.Marshal(map[string]any{"reconciled": err == nil, "restarted": restarted, "error": errorString(err)})
		_ = os.WriteFile(os.Getenv("LARM_RUNTIME_RESULT"), data, 0600)
	}
	if err != nil {
		_ = os.WriteFile(os.Getenv("LARM_RUNTIME_RESULT"), []byte(fmt.Sprintf(`{"error":%q}`, err.Error())), 0600)
	}
	os.Exit(0)
}

func errorString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func startHelper(t *testing.T, binary, helper string, env ...string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(binary)
	cmd.Env = append(os.Environ(), criticalRuntimeHelper+"="+helper)
	cmd.Env = append(cmd.Env, env...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	return cmd
}

func waitFile(t *testing.T, path string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", path)
}

func waitSupervisor(t *testing.T, socket string, owner supervisorcontract.OwnerInstanceID) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		id, _ := supervisorcontract.NewUUIDv4()
		_, err := (supervisoripc.Client{Path: socket, Timeout: time.Second}).Call(context.Background(), supervisoripc.Envelope{
			ProtocolVersion: supervisoripc.ProtocolVersion, MessageType: supervisoripc.RequestMessage,
			IPCRequestID: supervisorcontract.IPCRequestID(id), OwnerInstanceID: owner, LARMRunID: supervisorcontract.LARMRunID(id),
			RuntimeSessionID: supervisorcontract.RuntimeSessionID(id), Operation: "GET_STATUS",
		})
		if err == nil {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("supervisor did not become ready")
}

func writeYAML(t *testing.T, path string, value any) {
	t.Helper()
	data, err := yaml.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func readJSON(t *testing.T, path string, value any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, value); err != nil {
		t.Fatal(err)
	}
}

func fileDigest(t *testing.T, path string) supervisorcontract.ExecutableDigest {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	return supervisorcontract.ExecutableDigest("sha256:" + hex.EncodeToString(sum[:]))
}

func copyFile(source, target string, mode os.FileMode) error {
	data, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	return os.WriteFile(target, data, mode)
}

func freePort(t *testing.T) int {
	t.Helper()
	server, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := server.Addr().(*net.TCPAddr).Port
	_ = server.Close()
	return port
}

func killAndWait(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
}
