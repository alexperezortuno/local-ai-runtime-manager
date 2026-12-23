package observability

import (
	"encoding/json"
	"log"
	"path/filepath"
	"sync"
	"time"
)

type Logger struct {
	performance bool
	switches    bool
	mu          sync.Mutex
}

func New(logTPS, logSwitch bool) *Logger { return &Logger{performance: logTPS, switches: logSwitch} }
func (l *Logger) Performance(event any) {
	if l != nil && l.performance {
		l.write(event)
	}
}
func (l *Logger) ModelSwitch(event any) {
	if l != nil && l.switches {
		l.write(event)
	}
}
func (l *Logger) write(event any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	raw, err := json.Marshal(event)
	if err == nil {
		log.Printf("%s", raw)
	}
}
func Timestamp() time.Time        { return time.Now().UTC() }
func Basename(path string) string { return filepath.Base(path) }
