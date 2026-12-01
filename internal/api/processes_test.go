package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"local-ai-runtime/internal/config"
	"local-ai-runtime/internal/corecontract"
	"local-ai-runtime/internal/runtime"
)

func TestProcessEndpointsAreReadOnlyAndMetadataOnly(t *testing.T) {
	manager, sched := apiTestScheduler(t)
	server := httptest.NewServer(NewHandler(manager, sched))
	defer server.Close()
	lease, err := sched.Request("model-1")
	if err != nil {
		t.Fatal(err)
	}
	waitActiveAPI(t, sched, lease.ID)
	response, err := server.Client().Get(server.URL + "/api/v1/processes")
	if err != nil {
		t.Fatal(err)
	}
	var processes []corecontract.ProcessInstance
	if err := json.NewDecoder(response.Body).Decode(&processes); err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK || len(processes) != 1 || processes[0].ProcessInstanceID == "" || processes[0].OwnershipStatus != "OWNED_VERIFIED" {
		t.Fatalf("process listing: status=%d processes=%+v", response.StatusCode, processes)
	}
	response, err = server.Client().Get(server.URL + "/api/v1/processes/" + processes[0].ProcessInstanceID)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("process detail status = %d", response.StatusCode)
	}
	if _, err := sched.Release(lease.ID); err != nil {
		t.Fatal(err)
	}
}

func TestProcessEndpointsExposeBackendErrorClassification(t *testing.T) {
	manager := runtime.NewManager(config.Config{
		Runtime: config.RuntimeConfig{
			Backend:         "llamacpp",
			Binary:          filepath.Join(t.TempDir(), "missing-backend"),
			StartupTimeout:  "100ms",
			ShutdownTimeout: "100ms",
		},
		Models: map[string]config.ModelConfig{"model-1": {Path: "fixture.gguf"}},
	})
	defer func() { _ = manager.Shutdown(context.Background()) }()
	if err := manager.Start(context.Background(), "model-1"); err == nil {
		t.Fatal("Start unexpectedly succeeded")
	}
	server := httptest.NewServer(NewHandler(manager))
	defer server.Close()
	response, err := server.Client().Get(server.URL + "/api/v1/processes")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var processes []corecontract.ProcessInstance
	if err := json.NewDecoder(response.Body).Decode(&processes); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK || len(processes) != 1 ||
		processes[0].BackendErrorClassification == nil ||
		processes[0].BackendErrorClassification.Code != corecontract.BackendErrorCodeBackendBinaryNotFound ||
		processes[0].BackendErrorClassification.ProcessInstanceID != processes[0].ProcessInstanceID {
		t.Fatalf("classified process response: status=%d processes=%+v", response.StatusCode, processes)
	}
	response, err = server.Client().Get(server.URL + "/api/v1/processes/" + processes[0].ProcessInstanceID)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var process corecontract.ProcessInstance
	if err := json.NewDecoder(response.Body).Decode(&process); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK || process.BackendErrorClassification == nil ||
		process.BackendErrorClassification.Code != corecontract.BackendErrorCodeBackendBinaryNotFound {
		t.Fatalf("classified process detail: status=%d process=%+v", response.StatusCode, process)
	}
}
