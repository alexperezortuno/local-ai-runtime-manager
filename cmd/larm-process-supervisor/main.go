package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"local-ai-runtime/internal/supervisor"
	"local-ai-runtime/internal/supervisoripc"
)

const version = "2.3.5"

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "version":
		fmt.Println(version)
	case "init":
		cfg, err := configArg(os.Args[2:])
		if err != nil {
			fail(err, 2)
		}
		if err := supervisor.Provision(cfg); err != nil {
			fail(err, 1)
		}
	case "validate":
		_, err := configArg(os.Args[2:])
		if err != nil {
			fail(err, 2)
		}
		if _, err := supervisor.LoadConfig(cfgPath(os.Args[2:])); err != nil {
			fail(err, 1)
		}
		fmt.Println("valid")
	case "serve":
		path := cfgPath(os.Args[2:])
		cfg, err := supervisor.LoadConfig(path)
		if err != nil {
			fail(err, 2)
		}
		s, err := supervisor.Open(cfg)
		if err != nil {
			fail(err, 1)
		}
		defer s.Close()
		server, err := supervisoripc.NewServer(cfg.SocketPath, s, cfg.IPCLimits.MaxFrameBytes, cfg.IPCLimits.MaxConnections)
		if err != nil {
			fail(err, 1)
		}
		if err := server.Listen(); err != nil {
			fail(err, 1)
		}
		defer server.Close()
		logEvent("serve", map[string]any{"supervisor_id": s.ID(), "supervisor_instance_id": s.InstanceID(), "socket": cfg.SocketPath})
		signals := make(chan os.Signal, 2)
		signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM)
		for sig := range signals {
			if s.ActiveProcesses() != 0 {
				logEvent("shutdown_rejected", map[string]any{"signal": sig.String(), "active_processes": s.ActiveProcesses()})
				continue
			}
			logEvent("shutdown", map[string]any{"signal": sig.String()})
			return
		}
	default:
		usage()
		os.Exit(2)
	}
}

func cfgPath(args []string) string {
	for i, arg := range args {
		if arg == "--config" && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}
func configArg(args []string) (supervisor.Config, error) {
	p := cfgPath(args)
	if p == "" {
		return supervisor.Config{}, fmt.Errorf("--config is required")
	}
	return supervisor.LoadConfig(p)
}
func fail(err error, code int) {
	logEvent("error", map[string]any{"error": err.Error()})
	os.Exit(code)
}
func logEvent(event string, fields map[string]any) {
	fields["event"] = event
	fields["component"] = "larm-process-supervisor"
	b, _ := json.Marshal(fields)
	fmt.Fprintln(os.Stderr, string(b))
}
func usage() {
	fmt.Fprintln(os.Stderr, "usage: larm-process-supervisor {init|validate|serve} --config supervisor.yaml | version")
}
