package runtime

import (
	"bytes"
	"context"
	"errors"
	"os"
	"syscall"
	"testing"
	"time"

	"local-ai-runtime/internal/corecontract"
)

func outputFixture(t *testing.T, mode, instanceID, modelID string, args ...string) *process {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("LARM_TEST_CHILD", "1")
	t.Setenv("LARM_TEST_MODE", mode)
	p, err := startProcess(binary, args, instanceID, modelID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if !processDone(p) {
			_ = p.cmd.Process.Kill()
		}
		<-p.done
	})
	return p
}

func outputStream(t *testing.T, p *process, stream OutputStream) CapturedProcessOutput {
	t.Helper()
	<-p.done
	<-p.output.drainDone
	for _, output := range p.output.snapshots(p.instanceID, p.modelID, p.pid) {
		if output.Stream == stream {
			return output
		}
	}
	t.Fatalf("stream %q not found", stream)
	return CapturedProcessOutput{}
}

func TestOutputCaptureStdout(t *testing.T) {
	p := outputFixture(t, "capture-stdout", "instance-stdout", "model-stdout", "--fixture-message", "known")
	output := outputStream(t, p, OutputStdout)
	if string(output.Data) != "known stdout\n" || output.Truncated {
		t.Fatalf("stdout capture = %+v", output)
	}
	if output.ProcessInstanceID != "instance-stdout" || output.ModelID != "model-stdout" || output.PID == 0 {
		t.Fatalf("stdout identity = %+v", output)
	}
}

func TestOutputCaptureStderr(t *testing.T) {
	p := outputFixture(t, "capture-stderr", "instance-stderr", "model-stderr", "--fixture-message", "known")
	output := outputStream(t, p, OutputStderr)
	if string(output.Data) != "known stderr\n" || output.Truncated {
		t.Fatalf("stderr capture = %+v", output)
	}
}

func TestOutputCaptureSeparatesStreams(t *testing.T) {
	p := outputFixture(t, "capture-both", "instance-both", "model-both", "--fixture-message", "known")
	<-p.done
	<-p.output.drainDone
	outputs := p.output.snapshots(p.instanceID, p.modelID, p.pid)
	if len(outputs) != 2 || string(outputs[0].Data) != "known stdout\n" || string(outputs[1].Data) != "known stderr\n" {
		t.Fatalf("separated output = %+v", outputs)
	}
}

func TestOutputCaptureAndLogFileAreIndependent(t *testing.T) {
	logPath := t.TempDir() + "/backend.log"
	p := outputFixture(t, "capture-log-file", "instance-log", "model-log", "--fixture-message", "known", "--fixture-log", logPath)
	<-p.done
	<-p.output.drainDone
	outputs := p.output.snapshots(p.instanceID, p.modelID, p.pid)
	if string(outputs[0].Data) != "known stdout\n" || string(outputs[1].Data) != "known stderr\n" {
		t.Fatalf("captured streams = %+v", outputs)
	}
	logData, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(logData) != "known log\n" {
		t.Fatalf("fixture log = %q", logData)
	}
	if bytes.Contains(outputs[0].Data, logData) || bytes.Contains(outputs[1].Data, logData) {
		t.Fatal("process log was mixed into captured streams")
	}
}

func TestOutputCaptureIsolatesInstances(t *testing.T) {
	first := outputFixture(t, "capture-both", "instance-one", "model-one", "--fixture-message", "one")
	second := outputFixture(t, "capture-both", "instance-two", "model-two", "--fixture-message", "two")
	<-first.done
	<-second.done
	<-first.output.drainDone
	<-second.output.drainDone
	firstOutput := first.output.snapshots(first.instanceID, first.modelID, first.pid)
	secondOutput := second.output.snapshots(second.instanceID, second.modelID, second.pid)
	if !bytes.Contains(firstOutput[0].Data, []byte("one")) || bytes.Contains(firstOutput[0].Data, []byte("two")) {
		t.Fatalf("first instance contaminated: %+v", firstOutput)
	}
	if !bytes.Contains(secondOutput[0].Data, []byte("two")) || bytes.Contains(secondOutput[0].Data, []byte("one")) {
		t.Fatalf("second instance contaminated: %+v", secondOutput)
	}
}

func TestOutputCaptureImmediateFailure(t *testing.T) {
	p := outputFixture(t, "capture-invalid", "instance-invalid", "model-invalid")
	select {
	case <-p.done:
	case <-time.After(time.Second):
		t.Fatal("immediate failure did not terminate")
	}
	output := outputStream(t, p, OutputStderr)
	if !bytes.Contains(output.Data, []byte("Unknown reasoning format: on")) {
		t.Fatalf("missing invalid-format diagnostic: %q", output.Data)
	}
	result := p.waitResult()
	if result.exitCode == nil || *result.exitCode != 1 || result.errorClass != "nonzero_exit" {
		t.Fatalf("wait result = %+v", result)
	}
}

func TestOutputCaptureIsBoundedAndKeepsRecentData(t *testing.T) {
	p := outputFixture(t, "capture-volume", "instance-volume", "model-volume")
	output := outputStream(t, p, OutputStdout)
	if len(output.Data) != processOutputCapacity || !output.Truncated {
		t.Fatalf("bounded stdout = len:%d truncated:%t", len(output.Data), output.Truncated)
	}
	if !bytes.Equal(output.Data, bytes.Repeat([]byte("x"), processOutputCapacity)) {
		t.Fatal("bounded stdout did not retain the most recent bytes")
	}
}

func TestOutputCaptureHighVolumeBothStreamsDoesNotBlock(t *testing.T) {
	p := outputFixture(t, "capture-volume", "instance-volume-both", "model-volume-both")
	select {
	case <-p.done:
	case <-time.After(2 * time.Second):
		t.Fatal("high-volume fixture did not terminate")
	}
	for _, output := range p.output.snapshots(p.instanceID, p.modelID, p.pid) {
		if len(output.Data) != processOutputCapacity || !output.Truncated {
			t.Fatalf("%s capture = len:%d truncated:%t", output.Stream, len(output.Data), output.Truncated)
		}
	}
}

func TestOutputCaptureConcurrentSnapshotsAreConsistent(t *testing.T) {
	p := outputFixture(t, "capture-stream", "instance-stream", "model-stream")
	for !processDone(p) {
		for _, output := range p.output.snapshots(p.instanceID, p.modelID, p.pid) {
			if len(output.Data) > processOutputCapacity {
				t.Fatalf("%s exceeded capacity", output.Stream)
			}
		}
		time.Sleep(time.Millisecond)
	}
	output := outputStream(t, p, OutputStdout)
	if !bytes.Contains(output.Data, []byte("stdout-199")) {
		t.Fatalf("concurrent snapshot lost final output: %q", output.Data[len(output.Data)-min(len(output.Data), 64):])
	}
}

func TestOutputCaptureNoOutput(t *testing.T) {
	p := outputFixture(t, "capture-no-output", "instance-empty", "model-empty")
	<-p.done
	<-p.output.drainDone
	for _, output := range p.output.snapshots(p.instanceID, p.modelID, p.pid) {
		if len(output.Data) != 0 || output.Truncated {
			t.Fatalf("empty process output = %+v", output)
		}
	}
}

func TestOutputCaptureControlledTerminationPreservesLifecycle(t *testing.T) {
	m := testManager(t, "normal", 1, time.Second, 200*time.Millisecond)
	if err := m.Start(context.Background(), "model-1"); err != nil {
		t.Fatal(err)
	}
	instance := m.Status().ProcessInstanceID
	if err := m.Stop(context.Background(), "model-1"); err != nil {
		t.Fatal(err)
	}
	if m.Status().State != Stopped {
		t.Fatalf("runtime state after stop = %s", m.Status().State)
	}
	if output, ok := m.CapturedOutput(instance); !ok || len(output) != 2 {
		t.Fatalf("terminal capture after controlled stop = %+v, ok=%t", output, ok)
	}
}

func TestOutputCaptureDoesNotExtendWaitForInheritedDescriptors(t *testing.T) {
	start := time.Now()
	p := outputFixture(t, "capture-inherited-descriptor", "instance-inherited", "model-inherited")
	select {
	case <-p.done:
		t.Logf("leader observed after %s", time.Since(start))
	case <-time.After(3 * time.Second):
		t.Fatal("leader Wait was blocked by an inherited descriptor")
	}
	if time.Since(start) >= 2*time.Second {
		t.Fatal("capture added an unbounded wait for an inherited descriptor")
	}
	if output := outputStream(t, p, OutputStdout); string(output.Data) != "leader output\n" {
		t.Fatalf("leader output = %q", output.Data)
	}
	killTestProcessGroup(t, p)
	if gone, err := p.waitGroupGone(time.Second); err != nil || !gone {
		t.Fatalf("inherited descriptor group remained: gone=%t err=%v", gone, err)
	}
}

func TestLeaderWaitIsIndependentOfCaptureDrain(t *testing.T) {
	p := outputFixture(t, "capture-inherited-descriptor-late-output", "instance-wait-delay", "model-wait-delay")
	waitForObservedDescendant(t, p)
	<-p.done
	result := p.waitResult()
	if result.err != nil {
		t.Fatalf("Wait result error = %v, want leader result without drain error", result.err)
	}
	if result.errorClass != "exited_zero" || result.exitCode == nil || *result.exitCode != 0 {
		t.Fatalf("process result = %+v", result)
	}
	select {
	case <-p.output.drainDone:
		t.Fatal("capture drain completed before its bounded deadline")
	default:
	}
	output := outputStream(t, p, OutputStdout)
	if string(output.Data) != "leader output\n" || output.Truncated {
		t.Fatalf("late output capture = %+v", output)
	}
	if p.output.drainStatus() != captureDrainExpired {
		t.Fatalf("drain status = %q, want expired", p.output.drainStatus())
	}
	if err := p.terminationObserved(50 * time.Millisecond); err == nil {
		t.Fatal("termination was accepted while the inherited-descriptor descendant remained")
	}
	killTestProcessGroup(t, p)
	if err := p.terminationObserved(time.Second); err != nil {
		t.Fatalf("termination after group disappearance = %v", err)
	}
}

func TestLeaderResultPublishesBeforeCaptureDrainCompletes(t *testing.T) {
	p := outputFixture(t, "capture-inherited-descriptor-late-output", "instance-independent", "model-independent")
	waitForObservedDescendant(t, p)
	<-p.output.drainStarted
	select {
	case <-p.done:
	default:
		t.Fatal("capture drain started before leader Wait result was published")
	}
	select {
	case <-p.output.drainDone:
		t.Fatal("capture drain completed before the inherited descriptor deadline")
	default:
	}
	killTestProcessGroup(t, p)
	<-p.done
	<-p.output.drainDone
	if p.output.drainStatus() != captureDrainComplete {
		t.Fatalf("drain status = %q, want complete after group disappearance", p.output.drainStatus())
	}
}

func TestStartupOutputDiagnosticMarksPartialAndExpiredCapture(t *testing.T) {
	p := outputFixture(t, "capture-inherited-descriptor-late-output", "instance-startup-state", "model-startup-state")
	waitForObservedDescendant(t, p)
	<-p.done
	<-p.output.drainStarted
	partial := startupOutputDiagnostic(p.instanceID, p)
	if partial.CaptureState != corecontract.StartupOutputPartial || partial.Definitive ||
		partial.Source != corecontract.StartupOutputStdout {
		t.Fatalf("partial startup diagnostic = %+v", partial)
	}
	<-p.output.drainDone
	expired := startupOutputDiagnostic(p.instanceID, p)
	if expired.CaptureState != corecontract.StartupOutputExpired || expired.Definitive ||
		expired.Source != corecontract.StartupOutputStdout {
		t.Fatalf("expired startup diagnostic = %+v", expired)
	}
	killTestProcessGroup(t, p)
}

func TestWaitResultWithInheritedDescriptorsPreservesNonzeroExit(t *testing.T) {
	p := outputFixture(t, "capture-inherited-descriptor-nonzero", "instance-wait-nonzero", "model-wait-nonzero")
	waitForObservedDescendant(t, p)
	<-p.done
	result := p.waitResult()
	if result.errorClass != "nonzero_exit" || result.exitCode == nil || *result.exitCode != 7 {
		t.Fatalf("process result = %+v", result)
	}
	if result.err == nil {
		t.Fatalf("nonzero process result lost its process error")
	}
	if err := p.terminationObserved(50 * time.Millisecond); err == nil {
		t.Fatal("nonzero leader exit was treated as group termination")
	}
	killTestProcessGroup(t, p)
}

func TestWaitResultWithInheritedDescriptorsPreservesSignalExit(t *testing.T) {
	p := outputFixture(t, "capture-inherited-descriptor-signaled", "instance-wait-signal", "model-wait-signal")
	waitForObservedDescendant(t, p)
	<-p.done
	result := p.waitResult()
	if result.errorClass != "signaled_exit" || result.signal != "SIGTERM" || result.exitCode != nil {
		t.Fatalf("process result = %+v", result)
	}
	if result.err == nil {
		t.Fatal("signaled process result lost its process error")
	}
	if err := p.terminationObserved(50 * time.Millisecond); err == nil {
		t.Fatal("signaled leader exit was treated as group termination")
	}
	killTestProcessGroup(t, p)
}

func killTestProcessGroup(t *testing.T, p *process) {
	t.Helper()
	if err := syscall.Kill(-p.processGroup, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("kill fixture process group: %v", err)
	}
}

func waitForObservedDescendant(t *testing.T, p *process) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		members, err := p.observe()
		if err != nil {
			t.Fatal(err)
		}
		if len(members) > 1 {
			return
		}
		select {
		case <-p.done:
			t.Fatal("leader exited before the descendant was observed")
		default:
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("did not observe the inherited-descriptor descendant")
}

func TestManagerCapturedOutputRetentionIsBounded(t *testing.T) {
	m := testManager(t, "capture-invalid", 1, time.Second, 200*time.Millisecond)
	var first string
	for i := 0; i < 5; i++ {
		if err := m.Start(context.Background(), "model-1"); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("Start %d error = %v", i, err)
		}
		instance := m.ProcessInstances()[0]
		if i == 0 {
			first = instance.ProcessInstanceID
			output, ok := m.CapturedOutput(first)
			if !ok || len(output) != 2 || !bytes.Contains(output[1].Data, []byte("Unknown reasoning format: on")) {
				t.Fatalf("manager capture = %+v, ok=%t", output, ok)
			}
		}
		m.mu.Lock()
		retained := len(m.terminalOutput)
		m.mu.Unlock()
		if retained > 1 {
			t.Fatalf("terminal captures accumulated: %d", retained)
		}
	}
	if _, ok := m.CapturedOutput(first); ok {
		t.Fatal("old process output was retained after the model's next cycle")
	}
}

func TestManagerCapturedOutputCopiesData(t *testing.T) {
	m := testManager(t, "capture-invalid", 1, time.Second, 200*time.Millisecond)
	if err := m.Start(context.Background(), "model-1"); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
	instance := m.ProcessInstances()[0]
	output, ok := m.CapturedOutput(instance.ProcessInstanceID)
	if !ok {
		t.Fatal("manager did not expose terminal capture")
	}
	output[1].Data[0] = 'X'
	again, ok := m.CapturedOutput(instance.ProcessInstanceID)
	if !ok || again[1].Data[0] == 'X' {
		t.Fatal("manager returned mutable internal output")
	}
}
