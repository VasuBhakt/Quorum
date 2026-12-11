// Package main provides the production entrypoint for the Quorum A2A service.
// Quorum is an autonomous incident investigation agent for Jira that verifies evidence
// through deterministic specialist quorum and gates remediation behind human authorization.
package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"quorum/agent/internal/a2a"
	"quorum/agent/internal/auth"
	"quorum/agent/internal/config"
	"quorum/agent/internal/correlation"
	"quorum/agent/internal/health"
	"quorum/agent/internal/inputs"
	"quorum/agent/internal/orchestrator"
	"quorum/agent/internal/panel"
	"quorum/agent/internal/remediation"
	"quorum/agent/internal/sample"
	"quorum/agent/internal/specialists"
	"quorum/agent/internal/store"
)

func main() {
	// 1. Load centralized typed configuration
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("[FATAL] Configuration load failed: %v", err)
	}

	// 2. Initialize Atlassian public key provider (JWKS)
	keySet := auth.NewCachedKeySet(cfg.JWKSURL, cfg.JWKSCacheTTL, nil)

	// 3. Initialize Forge Invocation Token validator
	fitValidator := auth.NewFITValidator(cfg.ForgeAppID, keySet, cfg.SkipFITVerification)

	// 4. Initialize Jira user identity resolver
	jiraUserResolver := auth.NewJiraUserResolver(cfg.HTTPClientTimeout)

	// 5. Initialize Storage and A2A Protocol Handler
	var underlyingStore store.Store
	if cfg.DatabasePath != "" {
		sqliteStore, err := store.NewSQLiteStore(cfg.DatabasePath)
		if err != nil {
			log.Fatalf("[FATAL] Failed to initialize SQLite store at %s: %v", cfg.DatabasePath, err)
		}
		defer sqliteStore.Close()
		log.Printf("[STORAGE] Initialized durable SQLite persistence at %s", cfg.DatabasePath)
		underlyingStore = sqliteStore
	} else {
		log.Printf("[STORAGE] Initialized in-memory task store")
		underlyingStore = store.NewMemoryStore()
		defer underlyingStore.Close()
	}

	taskStore := store.NewA2AAdapter(underlyingStore, "", "", "")
	a2aHandler := a2a.NewHandlerWithConfig(taskStore, a2a.StreamConfig{
		KeepaliveInterval:    cfg.SSEKeepaliveInterval,
		SubscriberBufferSize: cfg.SSESubscriberBufferSize,
	})

	// 5b. Wire supervised deterministic specialists + Jira input adapter to A2A SSE runner
	jiraAdapter := inputs.NewJiraAdapter(cfg.HTTPClientTimeout, cfg.MaxAttachmentBytes)
	supervisor := orchestrator.NewSupervisor(orchestrator.SupervisorConfig{
		PerSpecialistTimeout: cfg.SpecialistTimeout,
		MaxConcurrent:        cfg.MaxConcurrentSpecialists,
	})
	specs := []specialists.Specialist{
		specialists.WrapWithFault(
			specialists.NewTelemetrySpecialist(specialists.TelemetryConfig{
				MinPreSamples:      cfg.TelemetryMinPreSamples,
				MinPostSamples:     cfg.TelemetryMinPostSamples,
				MinErrorRateDelta:  cfg.TelemetryMinErrorDelta,
				MinSustainedPoints: cfg.TelemetryMinSustainedPoints,
				PreWindow:          cfg.TelemetryPreWindow,
				PostWindow:         cfg.TelemetryPostWindow,
			}),
			specialists.FaultMode(cfg.FaultInjectTelemetry),
			cfg.FaultInjectSlowDelay,
		),
		specialists.WrapWithFault(
			specialists.NewLogsSpecialist(specialists.LogsConfig{
				MinPostErrors:           cfg.LogsMinPostErrors,
				MinSignatureCount:       cfg.LogsMinSignatureCount,
				MinShare:                cfg.LogsMinShare,
				MaxMalformedLineSamples: cfg.LogsMaxMalformedLineSamples,
				MaxMalformedRate:        cfg.LogsMaxMalformedRate,
			}),
			specialists.FaultMode(cfg.FaultInjectLogs),
			cfg.FaultInjectSlowDelay,
		),
		specialists.WrapWithFault(
			specialists.NewRunbookSpecialist(specialists.RunbookConfig{
				BlockingChecks: cfg.RunbookBlockingChecks,
				AdvisoryChecks: cfg.RunbookAdvisoryChecks,
				AllowedActions: cfg.RunbookAllowedActions,
			}),
			specialists.FaultMode(cfg.FaultInjectRunbook),
			cfg.FaultInjectSlowDelay,
		),
	}
	corrEngine := correlation.NewEngine(correlation.Config{
		OnsetTolerance: cfg.CorrelationOnsetTolerance,
	})
	approvalStore := remediation.NewApprovalStore(cfg.ApprovalTTL)
	simExecutor := remediation.NewSimulatedExecutorWithConfig(remediation.ExecutorConfig{
		DefaultBeforeErrorRate: cfg.SimulatedDefaultBeforeErrorRate,
		DefaultAfterErrorRate:  cfg.SimulatedDefaultAfterErrorRate,
		PreviousVersionSuffix:  cfg.SimulatedPreviousVersionSuffix,
	})
	auditBridge := &storeAuditBridge{store: underlyingStore}
	runner := orchestrator.NewInvestigationRunner(taskStore, supervisor, specs, jiraAdapter, nil).
		WithCorrelationEngine(corrEngine).
		WithApprovalStore(approvalStore).
		WithSimulatedExecutor(simExecutor).
		WithAuditSink(auditBridge)
	a2aHandler.SetStreamRunner(runner.Run)

	// 6. Setup HTTP Router
	mux := http.NewServeMux()

	// Sample incident generator & idempotent reset service (used by both API and /readyz)
	sampleSvc := sample.NewService(underlyingStore, sample.Config{
		FixturesDir:         cfg.SampleFixturesDir,
		IssueSummary:        cfg.SampleIssueSummary,
		PreferredIssueTypes: cfg.SamplePreferredIssueTypes,
		IssueLabel:          cfg.SampleIssueLabel,
		DefaultService:      cfg.SampleDefaultService,
		DefaultDeployment:   cfg.SampleDefaultDeployment,
		DefaultEnvState:     cfg.SampleDefaultEnvState,
		HTTPTimeout:         cfg.HTTPClientTimeout,
	})

	// Operational liveness & readiness probes (P4-06)
	storageMode := "memory"
	if cfg.DatabasePath != "" {
		storageMode = "sqlite"
	}
	healthHandler := health.NewHandler(health.ReadinessCheck{
		ServiceName:         "quorum-agent",
		Version:             "1.0.0",
		StorageMode:         storageMode,
		ForgeAppID:          cfg.ForgeAppID,
		SkipFITVerification: cfg.SkipFITVerification,
		StartedAt:           time.Now().UTC(),
		PingStore:           underlyingStore.Ping,
		CheckFixtures: func() error {
			_, err := sampleSvc.LoadDataset()
			return err
		},
	})
	mux.HandleFunc("GET /healthz", healthHandler.HandleHealthz)
	mux.HandleFunc("GET /readyz", healthHandler.HandleReadyz)

	// A2A 1.0 JSON-RPC 2.0 endpoint (guarded by fail-closed FIT + auto-provisioning + /myself + rate limit + body cap)
	installAdapter := store.NewInstallationAdapter(underlyingStore)
	rateLimiter := auth.NewRateLimiter(cfg.RateLimitRPS, cfg.RateLimitBurst)
	secMiddleware := auth.NewSecurityMiddleware(
		fitValidator,
		jiraUserResolver,
		rateLimiter,
		auth.SecurityConfig{
			MaxRequestBodyBytes: cfg.MaxRequestBodyBytes,
			SkipFITVerification: cfg.SkipFITVerification,
		},
	).WithInstallationStore(installAdapter)
	mux.Handle("POST /a2a/json-rpc", secMiddleware.Wrap(a2aHandler))

	// Read-only Jira Issue Panel API (protected by identical FIT + /myself security middleware)
	panelHandler := panel.NewHandler(underlyingStore)
	mux.Handle("GET /api/panel", secMiddleware.Wrap(panelHandler))

	// Sample incident generator & idempotent reset endpoints (P4-03; strictly user-scoped OAuth)
	sampleHandler := sample.NewHandler(sampleSvc, underlyingStore)
	mux.Handle("GET /api/sample", secMiddleware.Wrap(http.HandlerFunc(sampleHandler.HandleStatus)))
	mux.Handle("POST /api/sample/load", secMiddleware.Wrap(http.HandlerFunc(sampleHandler.HandleLoad)))
	mux.Handle("POST /api/sample/reset", secMiddleware.Wrap(http.HandlerFunc(sampleHandler.HandleReset)))

	// Forge app lifecycle triggers (JWKS-verified + persisted to SQLite/Memory for auto-provisioning)
	lifecycleHandler := auth.NewLifecycleHandler(fitValidator, installAdapter)
	mux.HandleFunc("POST /lifecycle/installed", lifecycleHandler.HandleInstalled)
	mux.HandleFunc("POST /lifecycle/uninstalled", lifecycleHandler.HandleUninstalled)

	server := &http.Server{
		Addr:         ":" + cfg.Port,
		Handler:      mux,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 120 * time.Second, // Accommodate long-lived SSE investigations
		IdleTimeout:  60 * time.Second,
	}

	log.Printf("==========================================================")
	log.Printf("  QUORUM AGENT SERVICE (Production)")
	log.Printf("  Listening on http://localhost:%s", cfg.Port)
	log.Printf("  Expected Forge App ARI: %s", cfg.ForgeAppID)
	log.Printf("==========================================================")

	// Graceful shutdown handling
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)

	go func() {
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("[FATAL] Server crashed: %v", err)
		}
	}()

	<-stop
	log.Printf("[INFO] Shutting down Quorum server gracefully...")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := server.Shutdown(shutdownCtx); err != nil {
		log.Printf("[ERROR] Server shutdown error: %v", err)
	}
	log.Printf("[INFO] Server stopped.")
}

type storeAuditBridge struct {
	store store.Store
}

func (b *storeAuditBridge) AppendAudit(ctx context.Context, entry orchestrator.AuditEntry) error {
	return b.store.AppendAudit(ctx, &store.AuditRecord{
		ID:             entry.ID,
		InstallationID: entry.InstallationID,
		CloudID:        entry.CloudID,
		UserAccountID:  entry.UserAccountID,
		ContextID:      entry.ContextID,
		TaskID:         entry.TaskID,
		EventType:      entry.EventType,
		ActorID:        entry.ActorID,
		Details:        entry.Details,
		CreatedAt:      entry.CreatedAt,
	})
}
