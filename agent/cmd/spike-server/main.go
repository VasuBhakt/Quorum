package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"quorum/agent/internal/a2a"
	"quorum/agent/internal/auth"
	"quorum/agent/internal/config"
)

var (
	appConfig        *config.Config
	fitValidator     *auth.FITValidator
	jiraUserResolver *auth.JiraUserResolver
	a2aHandler       *a2a.Handler
	taskStore        a2a.TaskStore
)

func main() {
	var err error
	appConfig, err = config.Load()
	if err != nil {
		log.Fatalf("Failed loading configuration: %v", err)
	}

	keySet := auth.NewCachedKeySet(appConfig.JWKSURL, appConfig.JWKSCacheTTL, nil)
	fitValidator = auth.NewFITValidator(appConfig.ForgeAppID, keySet, appConfig.SkipFITVerification)
	jiraUserResolver = auth.NewJiraUserResolver(appConfig.HTTPClientTimeout)

	taskStore = a2a.NewMemoryTaskStore()
	a2aHandler = a2a.NewHandler(taskStore)

	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok","service":"quorum-spike-agent"}`))
	})

	mux.HandleFunc("POST /a2a/json-rpc", handleA2A)

	log.Printf("==========================================================")
	log.Printf("  QUORUM A2A Spike Server (A2A 1.0 + FIT JWKS Verification)")
	log.Printf("  Listening on http://localhost:%s/a2a/json-rpc", appConfig.Port)
	log.Printf("  Expected Forge App: %s", appConfig.ForgeAppID)
	log.Printf("==========================================================")

	server := &http.Server{
		Addr:    ":" + appConfig.Port,
		Handler: mux,
	}

	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("Server failed: %v", err)
	}
}

func handleA2A(w http.ResponseWriter, r *http.Request) {
	log.Printf("\n--- [INCOMING A2A REQUEST] %s %s ---", r.Method, r.URL.Path)

	logHeadersAndAuth(r)

	// Step 1: Validate Forge Invocation Token (FIT)
	verifiedFIT, err := fitValidator.Validate(r.Context(), r.Header.Get("Authorization"))
	if err != nil {
		log.Printf("[AUTH ERROR] FIT verification failed: %v", err)
		a2a.WriteJSONRPCError(w, nil, a2a.ErrCodeUnauthorized, fmt.Sprintf("Unauthorized: %v", err))
		return
	}

	log.Printf("[AUTH SUCCESS] FIT Verified! Tenant CloudID: %s | Installation: %s | Principal: %s",
		verifiedFIT.CloudID, verifiedFIT.InstallationID, verifiedFIT.Principal)

	// Step 2: If x-forge-oauth-user is present, resolve user identity
	userOAuthToken := r.Header.Get("x-forge-oauth-user")
	if userOAuthToken != "" {
		jiraUser, err := jiraUserResolver.ResolveUser(r.Context(), verifiedFIT.ApiBaseUrl, userOAuthToken)
		if err != nil {
			log.Printf("[AUTH WARN] Could not resolve Jira user via GET /myself: %v", err)
		} else {
			log.Printf("[USER RESOLVED] Jira accountId: %s | Name: %s", jiraUser.AccountID, jiraUser.DisplayName)
		}
	} else {
		log.Printf("[AUTH INFO] x-forge-oauth-user header not present on this request")
	}

	bodyBytes, err := io.ReadAll(r.Body)
	if err != nil {
		log.Printf("[ERROR] Reading body: %v", err)
		http.Error(w, "Cannot read body", http.StatusBadRequest)
		return
	}
	defer r.Body.Close()

	saveCapturedRequest(r, bodyBytes)

	var req a2a.JSONRPCRequest
	if err := json.Unmarshal(bodyBytes, &req); err != nil {
		log.Printf("[ERROR] Invalid JSON-RPC: %v", err)
		a2a.WriteJSONRPCError(w, nil, a2a.ErrCodeParseError, "Parse error")
		return
	}

	log.Printf("[JSON-RPC] Method: %s | ID: %v", req.Method, req.ID)

	// Dispatch request using compliant a2a.Handler
	a2aHandler.Dispatch(w, r, &req)
}

func logHeadersAndAuth(r *http.Request) {
	log.Printf("--- Headers ---")
	for name, values := range r.Header {
		if strings.EqualFold(name, "Authorization") {
			token := strings.TrimPrefix(values[0], "Bearer ")
			log.Printf("  Authorization: Bearer [len=%d, claims=%s]", len(token), decodeUnverifiedJWT(token))
		} else if strings.EqualFold(name, "x-forge-oauth-user") {
			log.Printf("  x-forge-oauth-user: [len=%d, claims=%s]", len(values[0]), decodeUnverifiedJWT(values[0]))
		} else {
			log.Printf("  %s: %s", name, strings.Join(values, ", "))
		}
	}
}

func decodeUnverifiedJWT(tokenStr string) string {
	parts := strings.Split(tokenStr, ".")
	if len(parts) < 2 {
		return "invalid-jwt-format"
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return fmt.Sprintf("base64-decode-error: %v", err)
	}
	var claims map[string]interface{}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return string(payload)
	}
	summary, _ := json.Marshal(claims)
	return string(summary)
}

func saveCapturedRequest(r *http.Request, body []byte) {
	headersMap := make(map[string]interface{})
	for k, v := range r.Header {
		if strings.EqualFold(k, "Authorization") || strings.EqualFold(k, "x-forge-oauth-user") {
			headersMap[k] = fmt.Sprintf("[REDACTED_TOKEN len=%d claims=%s]", len(v[0]), decodeUnverifiedJWT(v[0]))
		} else {
			headersMap[k] = strings.Join(v, ", ")
		}
	}

	record := map[string]interface{}{
		"timestamp": time.Now().UTC().Format(time.RFC3339),
		"method":    r.Method,
		"path":      r.URL.Path,
		"headers":   headersMap,
		"body":      json.RawMessage(body),
	}

	data, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return
	}

	_ = os.MkdirAll("docs", 0755)
	_ = os.WriteFile(filepath.Join("docs", "spike-raw-request.json"), data, 0644)
	log.Printf("[RECORDED] Request saved to docs/spike-raw-request.json")
}
