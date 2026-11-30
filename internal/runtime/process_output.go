package runtime

import (
	"io"
	"os"
	"sync"
	"time"
)

const (
	processOutputCapacity = 64 * 1024
	processOutputDrain    = 100 * time.Millisecond
)

type captureDrainStatus string

const (
	captureDrainComplete captureDrainStatus = "complete"
	captureDrainExpired  captureDrainStatus = "expired"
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
	stdout       *boundedOutput
	stderr       *boundedOutput
	stdoutReader *os.File
	stderrReader *os.File
	stdoutWriter *os.File
	stderrWriter *os.File
	readDone     chan struct{}
	drainStarted chan struct{}
	drainDone    chan struct{}
	closeReaders sync.Once
	closeWriters sync.Once
	finishOnce   sync.Once
	statusMu     sync.RWMutex
	status       captureDrainStatus
}

func newProcessOutputCapture() (*processOutputCapture, error) {
	stdoutReader, stdoutWriter, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	stderrReader, stderrWriter, err := os.Pipe()
	if err != nil {
		_ = stdoutReader.Close()
		_ = stdoutWriter.Close()
		return nil, err
	}
	capture := &processOutputCapture{
		stdout:       newBoundedOutput(processOutputCapacity),
		stderr:       newBoundedOutput(processOutputCapacity),
		stdoutReader: stdoutReader,
		stderrReader: stderrReader,
		stdoutWriter: stdoutWriter,
		stderrWriter: stderrWriter,
		readDone:     make(chan struct{}),
		drainStarted: make(chan struct{}),
		drainDone:    make(chan struct{}),
	}
	var readers sync.WaitGroup
	readers.Add(2)
	go func() {
		defer readers.Done()
		_, _ = io.Copy(capture.stdout, capture.stdoutReader)
	}()
	go func() {
		defer readers.Done()
		_, _ = io.Copy(capture.stderr, capture.stderrReader)
	}()
	go func() {
		readers.Wait()
		close(capture.readDone)
	}()
	return capture, nil
}

func (c *processOutputCapture) closePipeWriters() {
	c.closeWriters.Do(func() {
		_ = c.stdoutWriter.Close()
		_ = c.stderrWriter.Close()
	})
}

func (c *processOutputCapture) closePipeReaders() {
	c.closeReaders.Do(func() {
		_ = c.stdoutReader.Close()
		_ = c.stderrReader.Close()
	})
}

// shortcut: 100 ms bounds capture only; physical termination still requires
// identity and group observation.
func (c *processOutputCapture) finish(timeout time.Duration) {
	c.finishOnce.Do(func() {
		close(c.drainStarted)
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		status := captureDrainComplete
		select {
		case <-c.readDone:
		case <-timer.C:
			status = captureDrainExpired
			c.closePipeReaders()
			<-c.readDone
		}
		c.closePipeReaders()
		c.statusMu.Lock()
		c.status = status
		c.statusMu.Unlock()
		close(c.drainDone)
	})
}

func (c *processOutputCapture) drainStatus() captureDrainStatus {
	c.statusMu.RLock()
	status := c.status
	c.statusMu.RUnlock()
	if status != "" {
		return status
	}
	select {
	case <-c.drainDone:
		c.statusMu.RLock()
		status = c.status
		c.statusMu.RUnlock()
		return status
	default:
		return captureDrainStatus("partial")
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
