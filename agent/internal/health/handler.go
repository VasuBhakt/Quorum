// Package health implements operational liveness (/healthz) and readiness (/readyz)
// HTTP handlers for Quorum (P4-06, docs/05 Section 7).
//
// Liveness (/healthz) stays lightweight for external uptime monitors (every 5-10 minutes)
// to prevent free-tier spin-down and alert on outages. Readiness (/readyz) actively verifies
// storage connectivity, configuration, and embedded sample dataset availability without
// exposing secrets, tokens, or filesystem paths.
package health

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

// ReadinessCheck validates storage, configuration, and sample fixture availability.
type ReadinessCheck struct {
	ServiceName         string
	Version             string
	StorageMode         string
	ForgeAppID          string
	SkipFITVerification bool
	StartedAt           time.Time
	PingStore           func(context.Context) error
	CheckFixtures       func() error
}

// Handler serves GET/HEAD /healthz and GET/HEAD /readyz.
type Handler struct {
	cfg ReadinessCheck
}

// NewHandler constructs a health Handler from cfg.
func NewHandler(cfg ReadinessCheck) *Handler {
	if strings.TrimSpace(cfg.ServiceName) == "" {
		cfg.ServiceName = "quorum-agent"
	}
	if strings.TrimSpace(cfg.Version) == "" {
		cfg.Version = "1.0.0"
	}
	if strings.TrimSpace(cfg.StorageMode) == "" {
		cfg.StorageMode = "memory"
	}
	if cfg.StartedAt.IsZero() {
		cfg.StartedAt = time.Now().UTC()
	}
	return &Handler{cfg: cfg}
}

// HandleHealthz serves lightweight liveness checks (GET/HEAD /healthz).
func (h *Handler) HandleHealthz(w http.ResponseWriter, r *http.Request) {
	uptime := int64(time.Since(h.cfg.StartedAt).Seconds())
	if uptime < 0 {
		uptime = 0
	}
	writeHealthJSON(w, http.StatusOK, map[string]interface{}{
		"status":        "ok",
		"service":       h.cfg.ServiceName,
		"version":       h.cfg.Version,
		"uptimeSeconds": uptime,
	})
}

// HandleReadyz verifies storage ping, Forge App ARI config, and sample dataset availability.
func (h *Handler) HandleReadyz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()

	checks := map[string]string{
		"storage":  "ok",
		"config":   "ok",
		"fixtures": "ok",
	}
	ready := true

	if h.cfg.PingStore != nil {
		if err := h.cfg.PingStore(ctx); err != nil {
			checks["storage"] = "error"
			ready = false
		}
	}
	if strings.TrimSpace(h.cfg.ForgeAppID) == "" {
		checks["config"] = "error"
		ready = false
	}
	if h.cfg.CheckFixtures != nil {
		if err := h.cfg.CheckFixtures(); err != nil {
			checks["fixtures"] = "error"
			ready = false
		}
	}

	fitMode := "enabled"
	if h.cfg.SkipFITVerification {
		fitMode = "disabled"
	}
	uptime := int64(time.Since(h.cfg.StartedAt).Seconds())
	if uptime < 0 {
		uptime = 0
	}

	code := http.StatusOK
	status := "ready"
	if !ready {
		code = http.StatusServiceUnavailable
		status = "not_ready"
	}

	writeHealthJSON(w, code, map[string]interface{}{
		"status":          status,
		"service":         h.cfg.ServiceName,
		"version":         h.cfg.Version,
		"storage":         h.cfg.StorageMode,
		"fitVerification": fitMode,
		"checks":          checks,
		"uptimeSeconds":   uptime,
	})
}

func writeHealthJSON(w http.ResponseWriter, code int, body interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}
