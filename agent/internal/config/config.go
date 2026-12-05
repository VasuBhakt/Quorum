// Package config provides centralized, typed configuration for the Quorum service.
// Every operational parameter, timeout, threshold, and external endpoint is defined
// here and loaded from environment variables with safe defaults.
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config encapsulates all runtime configuration for the Quorum agent service.
type Config struct {
	// Port is the HTTP port the service listens on.
	Port string

	// ForgeAppID is the trusted Forge App ARI (aud claim in Forge Invocation Tokens).
	// Incoming tokens with mismatched audience or app.id are rejected.
	ForgeAppID string

	// JWKSURL is the Atlassian public key set endpoint for verifying Forge Invocation Tokens.
	JWKSURL string

	// JWKSCacheTTL is the duration public keys are cached before refreshing from the JWKS endpoint.
	JWKSCacheTTL time.Duration

	// HTTPClientTimeout is the default timeout for external HTTP calls (e.g. Jira REST API).
	HTTPClientTimeout time.Duration

	// SkipFITVerification allows disabling token signature verification in local integration tests.
	// MUST remain false in all production and staging environments.
	SkipFITVerification bool

	// DatabasePath is the path to the SQLite database file for durable persistence (e.g. "quorum.db" or ":memory:").
	// If empty, an in-memory task store is used.
	DatabasePath string

	// SSEKeepaliveInterval is the interval between SSE keepalive comments (": keepalive\n\n")
	// sent on active streams to prevent reverse proxies from closing idle connections.
	SSEKeepaliveInterval time.Duration

	// SSESubscriberBufferSize is the per-subscriber channel buffer capacity for live SSE events.
	SSESubscriberBufferSize int

	// MaxRequestBodyBytes caps inbound JSON-RPC HTTP request bodies to protect memory.
	MaxRequestBodyBytes int64

	// MaxAttachmentBytes caps individual Jira incident attachment downloads.
	MaxAttachmentBytes int64

	// RateLimitRPS is the sustained per-caller requests-per-second limit.
	RateLimitRPS float64

	// RateLimitBurst is the maximum token-bucket burst allowed per caller.
	RateLimitBurst int

	// SpecialistTimeout is the per-specialist execution deadline enforced by the supervisor.
	SpecialistTimeout time.Duration

	// MaxConcurrentSpecialists bounds how many specialists may run in parallel per task.
	MaxConcurrentSpecialists int

	// TelemetryMinPreSamples is the minimum pre-deployment metric rows required for baseline analysis.
	TelemetryMinPreSamples int

	// TelemetryMinPostSamples is the minimum post-deployment metric rows required for comparison.
	TelemetryMinPostSamples int

	// TelemetryMinErrorDelta is the minimum absolute error_rate increase (0..1) considered material.
	TelemetryMinErrorDelta float64

	// TelemetryMinSustainedPoints is the number of consecutive elevated rows required to confirm onset.
	TelemetryMinSustainedPoints int

	// TelemetryPreWindow is the lookback window before deployed_at.
	TelemetryPreWindow time.Duration

	// TelemetryPostWindow is the lookahead window after deployed_at.
	TelemetryPostWindow time.Duration

	// LogsMinPostErrors is the minimum post-deployment error log count required for diagnosis.
	LogsMinPostErrors int

	// LogsMinSignatureCount is the minimum occurrences of a new post-deploy signature.
	LogsMinSignatureCount int

	// LogsMinShare is the minimum fraction (0..1) of post-deploy errors a new signature must represent.
	LogsMinShare float64

	// LogsMaxMalformedLineSamples caps how many malformed line numbers are reported.
	LogsMaxMalformedLineSamples int

	// LogsMaxMalformedRate is the maximum tolerated fraction of malformed JSONL lines before flagging an input error.
	LogsMaxMalformedRate float64

	// RunbookBlockingChecks lists prerequisite check IDs that are authoritative blocking gates.
	RunbookBlockingChecks []string

	// RunbookAdvisoryChecks lists prerequisite check IDs that are advisory (require acknowledgement when unknown).
	RunbookAdvisoryChecks []string

	// RunbookAllowedActions lists the remediation action names permitted in simulation mode.
	RunbookAllowedActions []string

	// FaultInjectTelemetry configures optional fault injection ("", "none", "hang", "crash", "slow")
	// for the Telemetry specialist. Strictly off by default.
	FaultInjectTelemetry string

	// FaultInjectLogs configures optional fault injection ("", "none", "hang", "crash", "slow")
	// for the Logs specialist. Strictly off by default.
	FaultInjectLogs string

	// FaultInjectRunbook configures optional fault injection ("", "none", "hang", "crash", "slow")
	// for the Runbook specialist. Strictly off by default.
	FaultInjectRunbook string

	// FaultInjectSlowDelay controls the artificial delay when a specialist fault mode is "slow".
	FaultInjectSlowDelay time.Duration

	// CorrelationOnsetTolerance is the maximum allowed time difference between telemetry onset
	// and log signature first-seen time under Rule R3.
	CorrelationOnsetTolerance time.Duration

	// ApprovalTTL is the validity duration of a single-use remediation approval challenge.
	ApprovalTTL time.Duration

	// SimulatedDefaultBeforeErrorRate is the fallback pre-rollback error rate when telemetry summary is unavailable.
	SimulatedDefaultBeforeErrorRate float64

	// SimulatedDefaultAfterErrorRate is the fallback post-rollback error rate when telemetry baseline is unavailable.
	SimulatedDefaultAfterErrorRate float64

	// SimulatedPreviousVersionSuffix is appended when no prior deployment version exists in telemetry.
	SimulatedPreviousVersionSuffix string

	// SampleFixturesDir locates on-disk default incident fixture files for P4-03 sample generation.
	// Falls back to embedded fixtures when the directory is unavailable at runtime.
	SampleFixturesDir string

	// SampleIssueSummary is the summary assigned to generated sample Jira issues.
	SampleIssueSummary string

	// SamplePreferredIssueTypes orders preferred Jira issue type names when creating sample issues.
	SamplePreferredIssueTypes []string

	// SampleIssueLabel is applied to generated sample Jira issues for easy identification.
	SampleIssueLabel string

	// SampleDefaultService is the fallback simulated service name when omitted from issue.txt.
	SampleDefaultService string

	// SampleDefaultDeployment is the initial active deployment restored on sample load/reset.
	SampleDefaultDeployment string

	// SampleDefaultEnvState labels the initial simulated environment state after load/reset.
	SampleDefaultEnvState string
}

// Load reads configuration from environment variables, falling back to sensible defaults.
// It returns an error if any required variable has an invalid format.
func Load() (*Config, error) {
	cfg := &Config{
		Port:                            getEnv("PORT", "3000"),
		ForgeAppID:                      getEnv("FORGE_APP_ID", "ari:cloud:ecosystem::app/021e1d66-e13e-4268-b459-94af2a451069"),
		JWKSURL:                         getEnv("FORGE_JWKS_URL", "https://forge.cdn.prod.atlassian-dev.net/.well-known/jwks.json"),
		JWKSCacheTTL:                    getDurationEnv("FORGE_JWKS_CACHE_TTL", 1*time.Hour),
		HTTPClientTimeout:               getDurationEnv("HTTP_CLIENT_TIMEOUT", 10*time.Second),
		SkipFITVerification:             getBoolEnv("SKIP_FIT_VERIFICATION", false),
		DatabasePath:                    getEnv("DATABASE_PATH", ""),
		SSEKeepaliveInterval:            getDurationEnv("SSE_KEEPALIVE_INTERVAL", 15*time.Second),
		SSESubscriberBufferSize:         getIntEnv("SSE_SUBSCRIBER_BUFFER_SIZE", 64),
		MaxRequestBodyBytes:             getInt64Env("MAX_REQUEST_BODY_BYTES", 1048576),
		MaxAttachmentBytes:              getInt64Env("MAX_ATTACHMENT_BYTES", 5242880),
		RateLimitRPS:                    getFloatEnv("RATE_LIMIT_RPS", 10.0),
		RateLimitBurst:                  getIntEnv("RATE_LIMIT_BURST", 20),
		SpecialistTimeout:               getDurationEnv("SPECIALIST_TIMEOUT", 10*time.Second),
		MaxConcurrentSpecialists:        getIntEnv("MAX_CONCURRENT_SPECIALISTS", 3),
		TelemetryMinPreSamples:          getIntEnv("TELEMETRY_MIN_PRE_SAMPLES", 5),
		TelemetryMinPostSamples:         getIntEnv("TELEMETRY_MIN_POST_SAMPLES", 5),
		TelemetryMinErrorDelta:          getFloatEnv("TELEMETRY_MIN_ERROR_DELTA", 0.02),
		TelemetryMinSustainedPoints:     getIntEnv("TELEMETRY_MIN_SUSTAINED_POINTS", 3),
		TelemetryPreWindow:              getDurationEnv("TELEMETRY_PRE_WINDOW", 60*time.Minute),
		TelemetryPostWindow:             getDurationEnv("TELEMETRY_POST_WINDOW", 60*time.Minute),
		LogsMinPostErrors:               getIntEnv("LOGS_MIN_POST_ERRORS", 5),
		LogsMinSignatureCount:           getIntEnv("LOGS_MIN_SIGNATURE_COUNT", 3),
		LogsMinShare:                    getFloatEnv("LOGS_MIN_SHARE", 0.30),
		LogsMaxMalformedLineSamples:     getIntEnv("LOGS_MAX_MALFORMED_LINE_SAMPLES", 5),
		LogsMaxMalformedRate:            getFloatEnv("LOGS_MAX_MALFORMED_RATE", 0.25),
		RunbookBlockingChecks:           getCSVEnv("RUNBOOK_BLOCKING_CHECKS", "db-compatibility-check"),
		RunbookAdvisoryChecks:           getCSVEnv("RUNBOOK_ADVISORY_CHECKS", "notify-db-owner-notice"),
		RunbookAllowedActions:           getCSVEnv("RUNBOOK_ALLOWED_ACTIONS", "rollback,mitigation"),
		FaultInjectTelemetry:            strings.ToLower(strings.TrimSpace(getEnv("FAULT_INJECT_TELEMETRY", ""))),
		FaultInjectLogs:                 strings.ToLower(strings.TrimSpace(getEnv("FAULT_INJECT_LOGS", ""))),
		FaultInjectRunbook:              strings.ToLower(strings.TrimSpace(getEnv("FAULT_INJECT_RUNBOOK", ""))),
		FaultInjectSlowDelay:            getDurationEnv("FAULT_INJECT_SLOW_DELAY", 2*time.Second),
		CorrelationOnsetTolerance:       getDurationEnv("CORRELATION_ONSET_TOLERANCE", 10*time.Minute),
		ApprovalTTL:                     getDurationEnv("APPROVAL_TTL", 15*time.Minute),
		SimulatedDefaultBeforeErrorRate: getFloatEnv("SIMULATED_DEFAULT_BEFORE_ERROR_RATE", 0.079),
		SimulatedDefaultAfterErrorRate:  getFloatEnv("SIMULATED_DEFAULT_AFTER_ERROR_RATE", 0.004),
		SimulatedPreviousVersionSuffix:  getEnv("SIMULATED_PREVIOUS_VERSION_SUFFIX", "-prev"),
		SampleFixturesDir:               getEnv("SAMPLE_FIXTURES_DIR", "fixtures/default"),
		SampleIssueSummary:              getEnv("SAMPLE_ISSUE_SUMMARY", "[Sample] Checkout API elevated 5xx errors after release-2.8.1"),
		SamplePreferredIssueTypes:       getCSVEnv("SAMPLE_PREFERRED_ISSUE_TYPES", "Incident,Task,Bug,Story,Idea"),
		SampleIssueLabel:                getEnv("SAMPLE_ISSUE_LABEL", "quorum-sample"),
		SampleDefaultService:            getEnv("SAMPLE_DEFAULT_SERVICE", "checkout-api"),
		SampleDefaultDeployment:         getEnv("SAMPLE_DEFAULT_DEPLOYMENT", "release-2.8.1"),
		SampleDefaultEnvState:           getEnv("SAMPLE_DEFAULT_ENV_STATE", "degraded (simulated)"),
	}

	if cfg.Port == "" {
		return nil, fmt.Errorf("PORT cannot be empty")
	}
	if cfg.ForgeAppID == "" {
		return nil, fmt.Errorf("FORGE_APP_ID cannot be empty")
	}
	for envName, mode := range map[string]string{
		"FAULT_INJECT_TELEMETRY": cfg.FaultInjectTelemetry,
		"FAULT_INJECT_LOGS":      cfg.FaultInjectLogs,
		"FAULT_INJECT_RUNBOOK":   cfg.FaultInjectRunbook,
	} {
		if !isValidFaultMode(mode) {
			return nil, fmt.Errorf("invalid %s=%q: must be empty, none, hang, crash, or slow", envName, mode)
		}
	}

	return cfg, nil
}

// getEnv retrieves an environment variable or returns the fallback if unset.
func getEnv(key, fallback string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return fallback
}

// getDurationEnv parses an environment variable as a time.Duration or returns fallback.
func getDurationEnv(key string, fallback time.Duration) time.Duration {
	val := os.Getenv(key)
	if val == "" {
		return fallback
	}
	d, err := time.ParseDuration(val)
	if err != nil {
		return fallback
	}
	return d
}

// getBoolEnv parses an environment variable as a boolean or returns fallback.
func getBoolEnv(key string, fallback bool) bool {
	val := os.Getenv(key)
	if val == "" {
		return fallback
	}
	b, err := strconv.ParseBool(val)
	if err != nil {
		return fallback
	}
	return b
}

// getIntEnv parses an environment variable as an integer or returns fallback.
func getIntEnv(key string, fallback int) int {
	val := os.Getenv(key)
	if val == "" {
		return fallback
	}
	n, err := strconv.Atoi(val)
	if err != nil || n <= 0 {
		return fallback
	}
	return n
}

// getInt64Env parses an environment variable as a positive int64 or returns fallback.
func getInt64Env(key string, fallback int64) int64 {
	val := os.Getenv(key)
	if val == "" {
		return fallback
	}
	n, err := strconv.ParseInt(val, 10, 64)
	if err != nil || n <= 0 {
		return fallback
	}
	return n
}

// getFloatEnv parses an environment variable as a positive float64 or returns fallback.
func getFloatEnv(key string, fallback float64) float64 {
	val := os.Getenv(key)
	if val == "" {
		return fallback
	}
	f, err := strconv.ParseFloat(val, 64)
	if err != nil || f <= 0 {
		return fallback
	}
	return f
}

// getCSVEnv parses a comma-separated environment variable into trimmed non-empty strings.
func getCSVEnv(key, fallback string) []string {
	raw := os.Getenv(key)
	if strings.TrimSpace(raw) == "" {
		raw = fallback
	}
	parts := strings.Split(raw, ",")
	var out []string
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func isValidFaultMode(mode string) bool {
	switch mode {
	case "", "none", "hang", "crash", "slow":
		return true
	default:
		return false
	}
}
