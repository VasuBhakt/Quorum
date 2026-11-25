// Package main provides the production entrypoint for the Quorum A2A service.
// Quorum is an autonomous incident investigation agent for Jira that verifies evidence
// through deterministic specialist quorum and gates remediation behind human authorization.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"quorum/agent/internal/a2a"
	"quorum/agent/internal/auth"
	"quorum/agent/internal/config"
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

	// 6. Setup HTTP Router
	mux := http.NewServeMux()

	// Operational health probe
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok","service":"quorum-agent","version":"1.0.0"}`))
	})

	// A2A 1.0 JSON-RPC 2.0 endpoint (guarded by FIT authentication)
	mux.HandleFunc("POST /a2a/json-rpc", func(w http.ResponseWriter, r *http.Request) {
		// Authenticate inbound request with Atlassian FIT
		verifiedFIT, err := fitValidator.Validate(r.Context(), r.Header.Get("Authorization"))
		if err != nil {
			log.Printf("[AUTH ERROR] FIT validation failed: %v", err)
			a2a.WriteJSONRPCError(w, nil, a2a.ErrCodeUnauthorized, fmt.Sprintf("Unauthorized: %v", err))
			return
		}

		log.Printf("[AUTH SUCCESS] CloudID: %s | Install: %s | Principal: %s",
			verifiedFIT.CloudID, verifiedFIT.InstallationID, verifiedFIT.Principal)

		// Optional: Resolve user identity through Jira /myself when user token is present
		userOAuthToken := r.Header.Get("x-forge-oauth-user")
		if userOAuthToken != "" {
			jiraUser, err := jiraUserResolver.ResolveUser(r.Context(), verifiedFIT.ApiBaseUrl, userOAuthToken)
			if err != nil {
				log.Printf("[AUTH WARN] Could not resolve Jira user via GET /myself: %v", err)
			} else {
				log.Printf("[USER RESOLVED] AccountID: %s | Name: %s", jiraUser.AccountID, jiraUser.DisplayName)
			}
		}

		// Delegate to A2A protocol handler (handles parse errors, envelope validation, and dispatch)
		a2aHandler.ServeHTTP(w, r)
	})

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
