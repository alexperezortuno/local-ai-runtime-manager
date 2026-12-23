//go:build !larmtest

package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"local-ai-runtime/internal/adminauth"
	"local-ai-runtime/internal/admincli"
	"local-ai-runtime/internal/admission"
	"local-ai-runtime/internal/api"
	"local-ai-runtime/internal/capacity"
	"local-ai-runtime/internal/config"
	"local-ai-runtime/internal/configcli"
	"local-ai-runtime/internal/inference"
	"local-ai-runtime/internal/maintenance"
	"local-ai-runtime/internal/observability"
	runtime "local-ai-runtime/internal/runtime"
	"local-ai-runtime/internal/scheduler"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "config" {
		os.Exit(configcli.Run(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "admin" {
		os.Exit(admincli.Run(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "maintenance" {
		os.Exit(maintenance.Run(os.Args[2:], os.Stdout, os.Stderr))
	}
	if index := readOnlyCommandIndex(os.Args[1:]); index >= 0 {
		original := os.Args[1:]
		command := original[index]
		args := append([]string(nil), original[:index]...)
		if command == "capacity" {
			// capacity has a model operand; keep the command before it after flags.
			args = append(args, original[index:]...)
		} else {
			args = append(args, original[index+1:]...)
			args = append(args, command)
		}
		os.Exit(admincli.RunReadOnly(args, os.Stdout, os.Stderr))
	}
	defaultConfig := os.Getenv("LARM_CONFIG")
	if defaultConfig == "" {
		defaultConfig = "configs/models.yaml"
	}
	configPath := flag.String("config", defaultConfig, "path to LARM YAML config")
	logTPS := flag.Bool("log-tps", false, "log one structured inference performance summary per completed inference")
	logModelSwitch := flag.Bool("log-model-switch", false, "log structured runtime model load and switch events")
	flag.Parse()
	cfg, err := config.Load(*configPath)
	if err != nil {
		log.Fatalf("load config: %v", err)
	}
	journal, err := inference.OpenJournal(inference.JournalOptions{Path: cfg.Recovery.JournalPath, Durability: cfg.Recovery.Durability, MaxRecords: cfg.Recovery.MaxRecords})
	if err != nil {
		log.Fatalf("open inference recovery journal: %v", err)
	}
	manager := runtime.NewManager(cfg, journal)
	sched, err := scheduler.NewWithIdempotencyStore(manager, cfg.Scheduler, cfg.Scheduler.IdempotencyStore)
	if err != nil {
		log.Fatalf("open lease idempotency store: %v", err)
	}
	obs := observability.New(*logTPS, *logModelSwitch)
	sched.SetModelSwitchLogger(obs)
	handler, registry, recoveryService, err := api.NewHandlerWithJournalAndRecoveryAndCapacity(manager, sched, cfg.Proxy, journal, capacity.Options{ShadowMode: cfg.Capacity.ShadowMode, SystemMarginPercent: cfg.Capacity.SystemMarginPercent, GPUMarginPercent: cfg.Capacity.GPUMarginPercent})
	if err != nil {
		log.Fatalf("open inference recovery state: %v", err)
	}
	if proxy, ok := handler.(*api.Handler); ok {
		proxy.SetObservability(obs)
	}
	defer func() { _ = handler.(interface{ Close() error }).Close() }()
	// The LAN listener reuses this very handler: the LAN requests share the
	// Scheduler, the Runtime Manager, the Inference Registry and the backend
	// client with the local requests.
	proxy, ok := handler.(*api.Handler)
	if !ok {
		log.Fatalf("local handler does not expose the shared proxy")
	}
	// The capacity admission evaluator is installed only when the validated
	// configuration enables it. With the default capacity.admission.enabled
	// false no evaluator is installed, no admission worker is started and the
	// Scheduler keeps its previous behavior byte for byte.
	admissionWiring, err := installAdmission(sched, handler, cfg)
	if err != nil {
		log.Fatalf("install capacity admission: %v", err)
	}
	if admissionWiring != nil {
		defer admissionWiring.Close()
	}
	// Recovery and the Scheduler admission gate are installed by the handler
	// construction before any configured residency load is admitted.
	if err := sched.Preload(); err != nil {
		log.Printf("model preloading unavailable: %v", err)
	}
	server := &http.Server{
		Addr:              net.JoinHostPort(cfg.Server.Host, strconv.Itoa(cfg.Server.Port)),
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
	}
	var lanServer *http.Server
	var lanListener net.Listener
	if cfg.Server.LAN.Enabled {
		lanHandler, err := api.NewLANHandlerWithProxy(cfg.Server.LAN, proxy)
		if err != nil {
			log.Fatalf("configure LAN authentication: %v", err)
		}
		lanServer = &http.Server{
			Addr:              net.JoinHostPort(cfg.Server.LAN.Host, strconv.Itoa(cfg.Server.LAN.Port)),
			Handler:           lanHandler,
			ReadHeaderTimeout: 5 * time.Second,
			IdleTimeout:       60 * time.Second,
			MaxHeaderBytes:    16 << 10,
		}
		if cfg.Server.LAN.TLS.UsesTLS() {
			certificate, err := tls.LoadX509KeyPair(cfg.Server.LAN.TLS.CertFile, cfg.Server.LAN.TLS.KeyFile)
			if err != nil {
				log.Fatalf("load LAN TLS certificate: %v", err)
			}
			lanServer.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{certificate}}
		} else {
			log.Printf("WARNING: LAN listener is starting without TLS; credentials and traffic are not encrypted")
		}
		lanListener, err = net.Listen("tcp", lanServer.Addr)
		if err != nil {
			log.Fatalf("LAN HTTP bind: %v", err)
		}
	}
	var adminServer *adminauth.Server
	if cfg.Admin.Enabled {
		adminServer, err = adminauth.NewServer(cfg.Admin, registry.RecoveryStatus().LARMInstanceID, recoveryService)
		if err != nil {
			log.Fatalf("configure administrative authentication: %v", err)
		}
		adminServer.SetModelStopper(sched)
		if err := adminServer.Listen(); err != nil {
			log.Fatalf("listen administrative socket: %v", err)
		}
		defer adminServer.Close()
	}
	localErr := make(chan error, 1)
	go func() {
		log.Printf("LARM listening on %s", server.Addr)
		localErr <- server.ListenAndServe()
	}()
	var lanErr <-chan error
	if lanServer != nil {
		errs := make(chan error, 1)
		lanErr = errs
		go func() {
			log.Printf("LARM LAN listening on %s", lanServer.Addr)
			if cfg.Server.LAN.TLS.UsesTLS() {
				errs <- lanServer.ServeTLS(lanListener, "", "")
				return
			}
			errs <- lanServer.Serve(lanListener)
		}()
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	select {
	case err := <-localErr:
		if err != nil && err != http.ErrServerClosed {
			log.Fatalf("HTTP server: %v", err)
		}
	case err := <-lanErr:
		if err != nil && err != http.ErrServerClosed {
			log.Fatalf("LAN HTTP server: %v", err)
		}
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			log.Printf("HTTP shutdown: %v", err)
		}
		if err := <-localErr; err != nil && err != http.ErrServerClosed {
			log.Printf("HTTP server stopped: %v", err)
		}
		if lanServer != nil {
			if err := lanServer.Shutdown(shutdownCtx); err != nil {
				log.Printf("LAN HTTP shutdown: %v", err)
			}
		}
		if adminServer != nil {
			if err := adminServer.Close(); err != nil {
				log.Printf("administrative socket shutdown: %v", err)
			}
		}
		if err := sched.Shutdown(shutdownCtx); err != nil {
			log.Printf("scheduler shutdown: %v", err)
			// Never stop llama-server while an admitted backend request still owns it.
			if err := sched.Shutdown(context.Background()); err != nil {
				log.Printf("scheduler final shutdown: %v", err)
				return
			}
		}
		if err := manager.Shutdown(shutdownCtx); err != nil {
			log.Printf("runtime shutdown: %v", err)
		}
		if err := registry.MarkCleanShutdown(); err != nil {
			log.Printf("persist inference recovery shutdown: %v", err)
		}
	}
}

// installAdmission builds and installs the capacity admission evaluator when
// the validated configuration enables it.
//
// With capacity.admission.enabled false it returns a nil wiring and installs
// nothing: the Scheduler keeps its previous behavior, no admission worker is
// started, no additional snapshot is taken and no HTTP response changes.
func installAdmission(sched *scheduler.Scheduler, handler http.Handler, cfg config.Config) (*admission.Wiring, error) {
	if !cfg.Capacity.Admission.Enabled {
		return nil, nil
	}
	plannerProvider, ok := handler.(interface{ Planner() capacity.PlanSource })
	if !ok {
		return nil, errors.New("capacity admission requires a capacity planner")
	}
	return admission.InstallFromConfig(sched, plannerProvider.Planner(), cfg.Capacity.Admission)
}

func readOnlyCommandIndex(args []string) int {
	for index := 0; index < len(args); index++ {
		arg := args[index]
		if strings.HasPrefix(arg, "-") {
			if !strings.Contains(arg, "=") && index+1 < len(args) {
				index++
			}
			continue
		}
		if isReadOnlyCommand(arg) {
			return index
		}
		return -1
	}
	return -1
}

func isReadOnlyCommand(command string) bool {
	switch command {
	case "models", "status", "queue", "capacity", "capacity-evaluations", "admission-metrics", "admission-events", "doctor":
		return true
	default:
		return false
	}
}
