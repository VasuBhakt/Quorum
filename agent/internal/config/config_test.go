package config_test

import (
	"os"
	"testing"
	"time"

	"quorum/agent/internal/config"
)

func TestConfig_Defaults(t *testing.T) {
	// Clear relevant env vars to test defaults
	envVars := []string{"PORT", "FORGE_APP_ID", "FORGE_JWKS_URL", "FORGE_JWKS_CACHE_TTL", "HTTP_CLIENT_TIMEOUT", "SKIP_FIT_VERIFICATION"}
	for _, k := range envVars {
		orig := os.Getenv(k)
		defer os.Setenv(k, orig)
		os.Unsetenv(k)
	}

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("unexpected error loading defaults: %v", err)
	}

	if cfg.Port != "3000" {
		t.Errorf("expected default Port 3000, got %s", cfg.Port)
	}
	if cfg.ForgeAppID != "ari:cloud:ecosystem::app/021e1d66-e13e-4268-b459-94af2a451069" {
		t.Errorf("unexpected default ForgeAppID: %s", cfg.ForgeAppID)
	}
	if cfg.JWKSURL != "https://forge.cdn.prod.atlassian-dev.net/.well-known/jwks.json" {
		t.Errorf("unexpected default JWKSURL: %s", cfg.JWKSURL)
	}
	if cfg.JWKSCacheTTL != 1*time.Hour {
		t.Errorf("expected 1h cache TTL, got %v", cfg.JWKSCacheTTL)
	}
	if cfg.HTTPClientTimeout != 10*time.Second {
		t.Errorf("expected 10s HTTP timeout, got %v", cfg.HTTPClientTimeout)
	}
	if cfg.SkipFITVerification != false {
		t.Errorf("expected default SkipFITVerification to be false")
	}
	if cfg.SSEKeepaliveInterval != 15*time.Second {
		t.Errorf("expected default SSEKeepaliveInterval 15s, got %v", cfg.SSEKeepaliveInterval)
	}
	if cfg.SSESubscriberBufferSize != 64 {
		t.Errorf("expected default SSESubscriberBufferSize 64, got %d", cfg.SSESubscriberBufferSize)
	}
	if cfg.MaxRequestBodyBytes != 1048576 {
		t.Errorf("expected default MaxRequestBodyBytes 1048576, got %d", cfg.MaxRequestBodyBytes)
	}
	if cfg.MaxAttachmentBytes != 5242880 {
		t.Errorf("expected default MaxAttachmentBytes 5242880, got %d", cfg.MaxAttachmentBytes)
	}
	if cfg.RateLimitRPS != 10.0 {
		t.Errorf("expected default RateLimitRPS 10.0, got %f", cfg.RateLimitRPS)
	}
	if cfg.RateLimitBurst != 20 {
		t.Errorf("expected default RateLimitBurst 20, got %d", cfg.RateLimitBurst)
	}
	if cfg.SpecialistTimeout != 10*time.Second {
		t.Errorf("expected default SpecialistTimeout 10s, got %v", cfg.SpecialistTimeout)
	}
	if cfg.MaxConcurrentSpecialists != 3 {
		t.Errorf("expected default MaxConcurrentSpecialists 3, got %d", cfg.MaxConcurrentSpecialists)
	}
	if cfg.TelemetryMinPreSamples != 5 || cfg.TelemetryMinPostSamples != 5 {
		t.Errorf("unexpected telemetry sample defaults: pre=%d post=%d", cfg.TelemetryMinPreSamples, cfg.TelemetryMinPostSamples)
	}
	if cfg.TelemetryMinErrorDelta != 0.02 || cfg.TelemetryMinSustainedPoints != 3 {
		t.Errorf("unexpected telemetry threshold defaults: delta=%f sustained=%d", cfg.TelemetryMinErrorDelta, cfg.TelemetryMinSustainedPoints)
	}
	if cfg.LogsMinPostErrors != 5 || cfg.LogsMinSignatureCount != 3 || cfg.LogsMinShare != 0.30 {
		t.Errorf("unexpected log threshold defaults: %+v", cfg)
	}
	if len(cfg.RunbookBlockingChecks) != 1 || cfg.RunbookBlockingChecks[0] != "db-compatibility-check" {
		t.Errorf("unexpected RunbookBlockingChecks default: %+v", cfg.RunbookBlockingChecks)
	}
	if len(cfg.RunbookAdvisoryChecks) != 1 || cfg.RunbookAdvisoryChecks[0] != "notify-db-owner-notice" {
		t.Errorf("unexpected RunbookAdvisoryChecks default: %+v", cfg.RunbookAdvisoryChecks)
	}
	if len(cfg.RunbookAllowedActions) != 2 {
		t.Errorf("unexpected RunbookAllowedActions default: %+v", cfg.RunbookAllowedActions)
	}
	if cfg.FaultInjectTelemetry != "" || cfg.FaultInjectLogs != "" || cfg.FaultInjectRunbook != "" {
		t.Errorf("expected all fault injection modes off by default, got telemetry=%q logs=%q runbook=%q",
			cfg.FaultInjectTelemetry, cfg.FaultInjectLogs, cfg.FaultInjectRunbook)
	}
	if cfg.FaultInjectSlowDelay != 2*time.Second {
		t.Errorf("expected default FaultInjectSlowDelay 2s, got %v", cfg.FaultInjectSlowDelay)
	}
	if cfg.CorrelationOnsetTolerance != 10*time.Minute {
		t.Errorf("expected default CorrelationOnsetTolerance 10m, got %v", cfg.CorrelationOnsetTolerance)
	}
	if cfg.ApprovalTTL != 15*time.Minute {
		t.Errorf("expected default ApprovalTTL 15m, got %v", cfg.ApprovalTTL)
	}
	if cfg.SimulatedDefaultBeforeErrorRate != 0.079 || cfg.SimulatedDefaultAfterErrorRate != 0.004 || cfg.SimulatedPreviousVersionSuffix != "-prev" {
		t.Errorf("unexpected simulated executor defaults: %+v", cfg)
	}
}

func TestConfig_Overrides(t *testing.T) {
	os.Setenv("PORT", "8080")
	os.Setenv("FORGE_APP_ID", "ari:cloud:ecosystem::app/custom-id")
	os.Setenv("FORGE_JWKS_URL", "https://example.com/jwks.json")
	os.Setenv("FORGE_JWKS_CACHE_TTL", "30m")
	os.Setenv("HTTP_CLIENT_TIMEOUT", "5s")
	os.Setenv("SKIP_FIT_VERIFICATION", "true")

	defer func() {
		os.Unsetenv("PORT")
		os.Unsetenv("FORGE_APP_ID")
		os.Unsetenv("FORGE_JWKS_URL")
		os.Unsetenv("FORGE_JWKS_CACHE_TTL")
		os.Unsetenv("HTTP_CLIENT_TIMEOUT")
		os.Unsetenv("SKIP_FIT_VERIFICATION")
	}()

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("unexpected error loading overrides: %v", err)
	}

	if cfg.Port != "8080" {
		t.Errorf("expected Port 8080, got %s", cfg.Port)
	}
	if cfg.ForgeAppID != "ari:cloud:ecosystem::app/custom-id" {
		t.Errorf("expected custom ForgeAppID, got %s", cfg.ForgeAppID)
	}
	if cfg.JWKSURL != "https://example.com/jwks.json" {
		t.Errorf("expected custom JWKSURL, got %s", cfg.JWKSURL)
	}
	if cfg.JWKSCacheTTL != 30*time.Minute {
		t.Errorf("expected 30m cache TTL, got %v", cfg.JWKSCacheTTL)
	}
	if cfg.HTTPClientTimeout != 5*time.Second {
		t.Errorf("expected 5s timeout, got %v", cfg.HTTPClientTimeout)
	}
	if cfg.SkipFITVerification != true {
		t.Errorf("expected SkipFITVerification to be true")
	}
}
