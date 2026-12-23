package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"local-ai-runtime/internal/config"
	"local-ai-runtime/internal/corecontract"
	"local-ai-runtime/internal/inference"
	"local-ai-runtime/internal/observability"
	runtime "local-ai-runtime/internal/runtime"
	"local-ai-runtime/internal/scheduler"
)

const maxInferenceRequest = 16 << 20

func defaultProxyConfig(cfg config.ProxyConfig) config.ProxyConfig {
	if cfg.QueueWaitTimeout == "" {
		cfg.QueueWaitTimeout = "5m"
	}
	if cfg.InferenceTimeout == "" {
		cfg.InferenceTimeout = "10m"
	}
	if cfg.ConnectTimeout == "" {
		cfg.ConnectTimeout = "5s"
	}
	if cfg.StreamIdleTimeout == "" {
		cfg.StreamIdleTimeout = "2m"
	}
	if cfg.InferenceMaxTerminalRecords <= 0 {
		cfg.InferenceMaxTerminalRecords = 1000
	}
	return cfg
}

func newBackendClient(connectTimeout time.Duration) *http.Client {
	return &http.Client{Transport: &http.Transport{
		Proxy:             nil,
		DialContext:       (&net.Dialer{Timeout: connectTimeout}).DialContext,
		DisableKeepAlives: true,
	}}
}

func (h *Handler) openAIModels(w http.ResponseWriter, _ *http.Request) {
	models := h.manager.Models()
	data := make([]map[string]any, 0, len(models))
	ids := make([]string, 0, len(models))
	for id := range models {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		data = append(data, map[string]any{"id": id, "object": "model", "created": 0, "owned_by": "larm"})
	}
	writeJSON(w, http.StatusOK, map[string]any{"object": "list", "data": data})
}

func (h *Handler) chatCompletions(w http.ResponseWriter, r *http.Request) {
	h.serveInference(w, r, "/v1/chat/completions", true)
}

// responses proxies the OpenAI Responses API. llama-server implements
// /v1/responses natively, so the request body and the response events are
// forwarded unchanged. The stream terminator is the "response.completed"
// event, not the Chat Completions "[DONE]" sentinel.
func (h *Handler) responses(w http.ResponseWriter, r *http.Request) {
	h.serveInference(w, r, "/v1/responses", true)
}

func (h *Handler) embeddings(w http.ResponseWriter, r *http.Request) {
	h.serveInference(w, r, "/v1/embeddings", false)
}

func (h *Handler) serveInference(w http.ResponseWriter, r *http.Request, path string, supportsStream bool) {
	requestID := ""
	started := time.Now()
	firstChunk := time.Time{}
	var timing inference.Timing
	defer func() {
		if requestID == "" {
			h.failed.Add(1)
			return
		}
		snapshot, err := h.inferences.Get(requestID)
		if err != nil {
			h.failed.Add(1)
			return
		}
		switch {
		case snapshot.IsAmbiguous():
			h.unknown.Add(1)
		case snapshot.Semantic == corecontract.SemanticSucceeded && snapshot.Transport == corecontract.TransportCompleted:
			h.completed.Add(1)
		default:
			h.failed.Add(1)
		}
		if requestID != "" && h.observability != nil {
			snapshot, err := h.inferences.Get(requestID)
			if err == nil {
				cfg, _ := h.manager.ModelConfig(snapshot.ModelID)
				event := map[string]any{"event": "INFERENCE_PERFORMANCE", "timestamp": time.Now().UTC(),
					"request_id": snapshot.RequestID, "lease_id": snapshot.LeaseID,
					"process_instance_id": snapshot.ProcessInstanceID, "model_id": snapshot.ModelID,
					"alias": cfg.Alias, "model_file": observability.Basename(cfg.Path),
					"stream": snapshot.Stream, "duration_ms": float64(time.Since(started)) / float64(time.Millisecond),
					"outcome": performanceOutcome(snapshot)}
				if timing.PromptTokens != nil {
					event["prompt_tokens"] = *timing.PromptTokens
				}
				if timing.CompletionTokens != nil {
					event["completion_tokens"] = *timing.CompletionTokens
				}
				if timing.PromptMS != nil {
					event["prompt_duration_ms"] = *timing.PromptMS
				}
				if timing.GenerationMS != nil {
					event["generation_duration_ms"] = *timing.GenerationMS
				}
				if timing.PromptTPS != nil {
					event["prompt_tps"] = *timing.PromptTPS
				}
				if timing.GenerationTPS != nil {
					event["generation_tps"] = *timing.GenerationTPS
				}
				if !firstChunk.IsZero() {
					event["ttft_ms"] = float64(firstChunk.Sub(started)) / float64(time.Millisecond)
					if timing.GenerationMS == nil && timing.CompletionTokens != nil {
						ms := float64(time.Since(firstChunk)) / float64(time.Millisecond)
						if ms > 0 {
							event["generation_duration_ms"] = ms
							event["generation_tps"] = float64(*timing.CompletionTokens) / (ms / 1000)
							event["metrics_source"] = "derived"
						}
					}
				}
				if timing.PromptTPS != nil || timing.GenerationTPS != nil {
					event["metrics_source"] = "llama.cpp"
				}
				h.observability.Performance(event)
			}
		}
	}()

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxInferenceRequest))
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "request body is too large or unreadable")
		return
	}
	var request struct {
		Model  string `json:"model"`
		Stream bool   `json:"stream"`
	}
	if err := json.Unmarshal(body, &request); err != nil || request.Model == "" {
		writeOpenAIError(w, http.StatusBadRequest, "request must be valid JSON and include a model")
		return
	}
	requestID, err = h.inferences.Reserve(r.Header.Get("X-LARM-Request-ID"))
	if err != nil {
		if errors.Is(err, inference.ErrRecoveryRequired) {
			writeOpenAIError(w, http.StatusServiceUnavailable, err.Error())
		} else if errors.Is(err, inference.ErrRequestIDCollision) {
			writeOpenAIError(w, http.StatusConflict, err.Error())
		} else {
			writeOpenAIError(w, http.StatusBadRequest, err.Error())
		}
		return
	}
	w.Header().Set("X-LARM-Request-ID", requestID)
	reserved := true
	defer func() {
		if reserved {
			h.inferences.CancelReservation(requestID)
		}
	}()
	executionID := r.Header.Get("X-LARM-Execution-ID")
	if executionID == "" {
		executionID, err = corecontract.NewID()
	} else if !inference.ValidID(executionID) {
		err = inference.ErrInvalidRequestID
	}
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "X-LARM-Execution-ID must be a canonical UUIDv4")
		return
	}
	model, ok := h.manager.Models()[request.Model]
	if !ok {
		writeOpenAIError(w, http.StatusNotFound, "model not found")
		return
	}

	leaseID := r.Header.Get("X-LARM-Lease-ID")
	automatic := leaseID == ""
	releaseReady := false
	defer func() {
		if !automatic {
			return
		}
		if releaseReady {
			_, _ = h.scheduler.ReleaseAutomatic(leaseID, requestID, request.Model)
			return
		}
		_, _ = h.scheduler.Release(leaseID)
	}()
	executionOwnership := "GENERATED_EPHEMERAL"
	if r.Header.Get("X-LARM-Execution-ID") != "" {
		executionOwnership = "DECLARED_UNVERIFIED"
	}
	createRecord := func() error {
		_, createErr := h.inferences.Create(inference.CreateInput{RequestID: requestID, ExecutionID: executionID, ExecutionDeclared: r.Header.Get("X-LARM-Execution-ID") != "", ExecutionOwnership: executionOwnership, ModelID: request.Model, LeaseID: leaseID, Stream: supportsStream && request.Stream})
		if createErr != nil {
			h.inferences.ProtectLease(leaseID, "inference admission was not durably accepted")
			return createErr
		}
		reserved = false
		_ = h.inferences.AdmissionAccepted(requestID)
		return nil
	}
	if automatic {
		// The queue context bounds the wait for the lease only. It carries the
		// proxy queue_wait_timeout and the caller deadline, so the effective
		// admission deadline is min(D_admission, D_proxy, D_context). It never
		// limits an inference that already started.
		queueCtx, cancelQueue := context.WithTimeout(r.Context(), h.proxy.QueueWaitDuration())
		defer cancelQueue()
		lease, err := h.scheduler.RequestWithContext(queueCtx, requestID, request.Model)
		if err != nil {
			writeInferenceSchedulerError(w, err)
			return
		}
		leaseID = lease.ID
		if err := createRecord(); err != nil {
			status := http.StatusConflict
			if errors.Is(err, inference.ErrRecoveryRequired) {
				status = http.StatusServiceUnavailable
			}
			writeOpenAIError(w, status, err.Error())
			return
		}
		releaseReady = true
		_ = h.inferences.WaitingLease(requestID)
		err = h.scheduler.WaitActive(queueCtx, leaseID)
		if err != nil {
			_ = h.inferences.MarkProcessUnverifiedWithPID(requestID, model.Port, h.manager.Models()[request.Model].PID)
			if r.Context().Err() != nil || errors.Is(err, context.Canceled) {
				_ = h.inferences.CancelBeforeUpstream(requestID)
			} else {
				_ = h.inferences.FailBeforeUpstream(requestID, corecontract.ErrorBackend)
			}
			if r.Context().Err() == nil {
				if errors.Is(err, context.DeadlineExceeded) {
					writeOpenAIError(w, http.StatusGatewayTimeout, "timed out waiting for model queue")
				} else {
					writeInferenceSchedulerError(w, err)
				}
			}
			return
		}
		_ = h.inferences.LeaseActive(requestID)
	} else {
		lease, err := h.scheduler.Get(leaseID)
		if err != nil {
			writeInferenceSchedulerError(w, err)
			return
		}
		if lease.State == scheduler.Queued {
			// An explicit lease that is still pending keeps its own admission
			// wait and its own deadlines. No second acquisition is created:
			// the request waits for that lease instead of requesting one.
			if lease.Model != request.Model {
				writeOpenAIError(w, http.StatusConflict, "lease model does not match request model")
				return
			}
			queueCtx, cancelQueue := context.WithTimeout(r.Context(), h.proxy.QueueWaitDuration())
			defer cancelQueue()
			if err := createRecord(); err != nil {
				status := http.StatusConflict
				if errors.Is(err, inference.ErrRecoveryRequired) {
					status = http.StatusServiceUnavailable
				}
				writeOpenAIError(w, status, err.Error())
				return
			}
			releaseReady = false
			_ = h.inferences.WaitingLease(requestID)
			if err := h.scheduler.WaitActive(queueCtx, leaseID); err != nil {
				_ = h.inferences.MarkProcessUnverifiedWithPID(requestID, model.Port, h.manager.Models()[request.Model].PID)
				if r.Context().Err() != nil || errors.Is(err, context.Canceled) {
					_ = h.inferences.CancelBeforeUpstream(requestID)
				} else {
					_ = h.inferences.FailBeforeUpstream(requestID, corecontract.ErrorBackend)
				}
				if r.Context().Err() == nil {
					if errors.Is(err, context.DeadlineExceeded) {
						writeOpenAIError(w, http.StatusGatewayTimeout, "timed out waiting for model queue")
					} else {
						writeInferenceSchedulerError(w, err)
					}
				}
				return
			}
			_ = h.inferences.LeaseActive(requestID)
		} else if lease.State != scheduler.Active {
			if lease.State == scheduler.Expired {
				writeOpenAIError(w, http.StatusConflict, "lease has expired")
			} else {
				writeOpenAIError(w, http.StatusConflict, "lease is not active")
			}
			return
		} else {
			if lease.Model != request.Model {
				writeOpenAIError(w, http.StatusConflict, "lease model does not match request model")
				return
			}
			if err := createRecord(); err != nil {
				status := http.StatusConflict
				if errors.Is(err, inference.ErrRecoveryRequired) {
					status = http.StatusServiceUnavailable
				}
				writeOpenAIError(w, status, err.Error())
				return
			}
			releaseReady = false
			_ = h.inferences.LeaseActive(requestID)
		}
	}

	inferCtx, cancelInference := context.WithTimeout(r.Context(), h.proxy.InferenceDuration())
	endInference, err := h.scheduler.BeginInference(leaseID, request.Model, cancelInference, requestID)
	if err != nil {
		cancelInference()
		_ = h.inferences.MarkProcessUnverifiedWithPID(requestID, model.Port, h.manager.Models()[request.Model].PID)
		if r.Context().Err() != nil {
			_ = h.inferences.CancelBeforeUpstream(requestID)
		} else {
			_ = h.inferences.FailBeforeUpstream(requestID, corecontract.ErrorBackend)
		}
		writeInferenceSchedulerError(w, err)
		return
	}
	defer cancelInference()
	defer endInference()
	processInstance, processReady := h.manager.CurrentProcessForModel(request.Model)
	if !processReady {
		_ = h.inferences.MarkProcessUnverifiedWithPID(requestID, model.Port, h.manager.Models()[request.Model].PID)
		_ = h.inferences.FailBeforeUpstream(requestID, corecontract.ErrorBackend)
		writeOpenAIError(w, http.StatusServiceUnavailable, "runtime process identity is not verified")
		return
	}
	if err := h.inferences.AssignProcess(requestID, processInstance, model.Port); err != nil {
		_ = h.inferences.MarkProcessUnverifiedWithPID(requestID, model.Port, processInstance.PID)
		_ = h.inferences.FailBeforeUpstream(requestID, corecontract.ErrorBackend)
		writeOpenAIError(w, http.StatusServiceUnavailable, "runtime process identity could not be durably assigned")
		return
	}
	_ = h.inferences.PrepareTransport(requestID)

	backendHost := model.Host
	if backendHost == "" {
		backendHost = "127.0.0.1"
	}
	backendURL := "http://" + net.JoinHostPort(backendHost, strconv.Itoa(model.Port)) + path
	backendRequest, err := http.NewRequestWithContext(inferCtx, http.MethodPost, backendURL, bytes.NewReader(body))
	if err != nil {
		_ = h.inferences.FailBeforeUpstream(requestID, corecontract.ErrorBackend)
		writeOpenAIError(w, http.StatusInternalServerError, "could not create backend request")
		return
	}
	backendRequest.Header.Set("Content-Type", "application/json")
	if accept := r.Header.Get("Accept"); accept != "" {
		backendRequest.Header.Set("Accept", accept)
	}
	_ = h.inferences.StartTransport(requestID)
	response, err := h.client.Do(backendRequest)
	if err != nil {
		if connectionFailedBeforeSend(err) {
			_ = h.inferences.FailBeforeUpstream(requestID, corecontract.ErrorTransport)
		} else {
			_ = h.inferences.FailTransport(requestID, corecontract.ErrorBackend)
		}
		if r.Context().Err() != nil {
			_ = h.inferences.RequestCancellation(requestID)
			_ = h.inferences.MarkCancellationUnknown(requestID)
			return
		}
		if errors.Is(inferCtx.Err(), context.DeadlineExceeded) {
			writeOpenAIError(w, http.StatusGatewayTimeout, "inference timed out")
		} else {
			writeOpenAIError(w, http.StatusBadGateway, "backend request failed")
		}
		return
	}
	defer response.Body.Close()
	_ = h.inferences.Headers(requestID)
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		copyBackendHeaders(w.Header(), response.Header)
		w.WriteHeader(response.StatusCode)
		_ = h.inferences.BodyStarted(requestID)
		if _, copyErr := io.Copy(w, response.Body); copyErr != nil {
			if r.Context().Err() != nil {
				_ = h.inferences.MarkDownstreamDisconnected(requestID)
				return
			}
			_ = h.inferences.FailTransport(requestID, corecontract.ErrorTransport)
			return
		}
		_ = h.inferences.BodyCompleted(requestID)
		_ = h.inferences.FailHTTP(requestID, response.StatusCode)
		return
	}
	if supportsStream && request.Stream {
		if !strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream") {
			_ = h.inferences.FailTransport(requestID, corecontract.ErrorBackend)
			writeOpenAIError(w, http.StatusBadGateway, "backend did not return an SSE stream")
			return
		}
		copyBackendHeaders(w.Header(), response.Header)
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(response.StatusCode)
		flusher, ok := w.(http.Flusher)
		if !ok {
			_ = h.inferences.FailTransport(requestID, corecontract.ErrorTransport)
			return
		}
		idle := time.AfterFunc(h.proxy.StreamIdleDuration(), cancelInference)
		defer idle.Stop()
		buf := make([]byte, 32*1024)
		var sseParser inference.SSEParser
		_ = h.inferences.SSEHeaders(requestID)
		for {
			select {
			case <-r.Context().Done():
				cancelInference()
				_ = h.inferences.MarkDownstreamDisconnected(requestID)
				return
			default:
			}
			n, readErr := response.Body.Read(buf)
			if n > 0 {
				if firstChunk.IsZero() {
					firstChunk = time.Now()
				}
				_ = h.inferences.SSEChunk(requestID, sseParser.Feed(buf[:n]), sseParser.Count())
				timing.Merge(sseParser.Timing())
				idle.Reset(h.proxy.StreamIdleDuration())
				select {
				case <-r.Context().Done():
					cancelInference()
					_ = h.inferences.MarkDownstreamDisconnected(requestID)
					return
				default:
				}
				if _, err := w.Write(buf[:n]); err != nil {
					cancelInference()
					_ = h.inferences.MarkDownstreamDisconnected(requestID)
					return
				}
				flusher.Flush()
				select {
				case <-r.Context().Done():
					cancelInference()
					_ = h.inferences.MarkDownstreamDisconnected(requestID)
					return
				default:
				}
			}
			if readErr != nil {
				// Cancellation can reach the upstream transport before the
				// downstream request context is observable here. Preserve the
				// ambiguous cancellation instead of committing a terminal SSE
				// truncation first.
				if r.Context().Err() != nil {
					_ = h.inferences.MarkDownstreamDisconnected(requestID)
				} else if inferCtx.Err() != nil {
					_ = h.inferences.RequestCancellation(requestID)
					_ = h.inferences.MarkCancellationUnknown(requestID)
				} else if errors.Is(readErr, io.EOF) {
					done := sseParser.Finish()
					timing.Merge(sseParser.Timing())
					_ = h.inferences.SSEEOF(requestID, done, sseParser.Count())
				} else {
					_ = h.inferences.SSEReadError(requestID, sseParser.Count())
				}
				return
			}
		}
	}
	copyBackendHeaders(w.Header(), response.Header)
	w.WriteHeader(response.StatusCode)
	_ = h.inferences.BodyStarted(requestID)
	responseBody, err := io.ReadAll(response.Body)
	if err != nil {
		if r.Context().Err() != nil {
			_ = h.inferences.MarkDownstreamDisconnected(requestID)
			return
		}
		_ = h.inferences.FailTransport(requestID, corecontract.ErrorTransport)
		return
	}
	timing = inference.ExtractTiming(responseBody)
	if _, err := w.Write(responseBody); err != nil {
		if r.Context().Err() != nil {
			_ = h.inferences.MarkDownstreamDisconnected(requestID)
			return
		}
		_ = h.inferences.FailTransport(requestID, corecontract.ErrorTransport)
		return
	}
	_ = h.inferences.BodyCompleted(requestID)
	if err := h.inferences.CompleteJSON(requestID, response.StatusCode); err != nil {
		_ = h.inferences.FailHTTP(requestID, response.StatusCode)
		return
	}
}

func performanceOutcome(s inference.Snapshot) string {
	if s.IsAmbiguous() {
		return "unknown"
	}
	if s.Semantic == corecontract.SemanticSucceeded && s.Transport == corecontract.TransportCompleted {
		return "succeeded"
	}
	if s.Cancellation != "" || s.ErrorClass == corecontract.ErrorCancellation {
		return "cancelled"
	}
	if s.SSE != nil && s.SSE.Truncated {
		return "interrupted"
	}
	return "failed"
}

func connectionFailedBeforeSend(err error) bool {
	var opErr *net.OpError
	return errors.As(err, &opErr) && opErr.Op == "dial"
}

func copyBackendHeaders(dst, src http.Header) {
	for _, name := range []string{"Content-Type", "Cache-Control", "X-Request-ID"} {
		if value := src.Get(name); value != "" {
			dst.Set(name, value)
		}
	}
}

func writeOpenAIError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"message": message, "type": "server_error"}})
}

func writeInferenceSchedulerError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, scheduler.ErrNotFound), errors.Is(err, runtime.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, scheduler.ErrQueueFull):
		status = http.StatusTooManyRequests
	case errors.Is(err, scheduler.ErrAdmissionCapacity):
		// A preventive capacity decision reuses the existing Scheduler
		// conflict branch, exactly like scheduler.ErrCapacity.
		status = http.StatusConflict
	case errors.Is(err, scheduler.ErrAdmissionTimeout):
		// The admission wait timed out: the existing queue-wait 504 branch.
		status = http.StatusGatewayTimeout
	case errors.Is(err, scheduler.ErrAdmissionUnavailable):
		// No evaluation could be obtained: the existing availability 503.
		status = http.StatusServiceUnavailable
	case errors.Is(err, scheduler.ErrAdmissionRecovery):
		// Recovery blocks admission: the existing availability 503.
		status = http.StatusServiceUnavailable
	case errors.Is(err, scheduler.ErrIdempotencyRecovery):
		// Recovery blocks the acquisition: the existing availability 503.
		status = http.StatusServiceUnavailable
	case errors.Is(err, scheduler.ErrAdmissionCancelled):
		// The caller went away before the upstream started.
		status = http.StatusServiceUnavailable
	case errors.Is(err, scheduler.ErrConflict), errors.Is(err, scheduler.ErrExpired), errors.Is(err, scheduler.ErrInferenceProtected), errors.Is(err, scheduler.ErrCapacity):
		status = http.StatusConflict
	case errors.Is(err, scheduler.ErrClosed), errors.Is(err, runtime.ErrUnavailable):
		status = http.StatusServiceUnavailable
	case errors.Is(err, context.DeadlineExceeded):
		status = http.StatusGatewayTimeout
	case errors.Is(err, context.Canceled):
		status = http.StatusServiceUnavailable
	}
	writeOpenAIError(w, status, admissionSafeMessage(err))
}

// admissionSafeMessage keeps the OpenAI error body free of internal process,
// path and memory details. A typed admission error is reported with its
// kind only; any other error keeps its current message.
func admissionSafeMessage(err error) string {
	var admissionErr *scheduler.AdmissionError
	if errors.As(err, &admissionErr) {
		switch admissionErr.Kind {
		case scheduler.AdmissionErrorCapacity:
			return "model capacity is exhausted"
		case scheduler.AdmissionErrorTimeout:
			return "timed out waiting for model capacity"
		case scheduler.AdmissionErrorUnavailable:
			return "capacity evaluation is unavailable"
		case scheduler.AdmissionErrorCancelled:
			return "request was cancelled"
		case scheduler.AdmissionErrorRecovery:
			return "recovery is required before admission"
		}
	}
	return err.Error()
}
