package runtime

import (
	"io"
	"sync"
	"time"
)

const (
	processOutputCapacity = 64 * 1024
	processOutputDrain    = 100 * time.Millisecond
)

type OutputStream string

const (
	OutputStdout OutputStream = "stdout"
	OutputStderr OutputStream = "stderr"
)

// CapturedProcessOutput is an in-memory, read-only-at-the-call-boundary copy
// of one backend stream. Backend output is untrusted data.
type CapturedProcessOutput struct {
	ProcessInstanceID string
	ModelID           string
	PID               int
	Stream            OutputStream
	Data              []byte
	Truncated         bool
}

type boundedOutput struct {
	mu        sync.RWMutex
	capacity  int
	data      []byte
	truncated bool
}

func newBoundedOutput(capacity int) *boundedOutput {
	return &boundedOutput{capacity: capacity, data: make([]byte, 0, capacity)}
}

func (b *boundedOutput) Write(data []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(data) >= b.capacity {
		b.data = append(b.data[:0], data[len(data)-b.capacity:]...)
		b.truncated = true
		return len(data), nil
	}
	if len(b.data)+len(data) > b.capacity {
		keep := b.capacity - len(data)
		b.data = append(b.data[:0], b.data[len(b.data)-keep:]...)
		b.truncated = true
	}
	b.data = append(b.data, data...)
	return len(data), nil
}

func (b *boundedOutput) snapshot() ([]byte, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return append([]byte(nil), b.data...), b.truncated
}

type processOutputCapture struct {
	stdout *boundedOutput
	stderr *boundedOutput
}

func newProcessOutputCapture() *processOutputCapture {
	return &processOutputCapture{
		stdout: newBoundedOutput(processOutputCapacity),
		stderr: newBoundedOutput(processOutputCapacity),
	}
}

func (c *processOutputCapture) snapshots(instanceID, modelID string, pid int) []CapturedProcessOutput {
	snapshot := func(stream OutputStream, capture *boundedOutput) CapturedProcessOutput {
		data, truncated := capture.snapshot()
		return CapturedProcessOutput{
			ProcessInstanceID: instanceID,
			ModelID:           modelID,
			PID:               pid,
			Stream:            stream,
			Data:              data,
			Truncated:         truncated,
		}
	}
	return []CapturedProcessOutput{
		snapshot(OutputStdout, c.stdout),
		snapshot(OutputStderr, c.stderr),
	}
}

var _ io.Writer = (*boundedOutput)(nil)
