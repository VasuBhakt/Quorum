// Package auth provides authentication, authorization, and cryptographic token verification
// for Quorum.
//
// This file (lifecycle.go) implements JWKS-verified Forge lifecycle handlers
// (/lifecycle/installed and /lifecycle/uninstalled) plus zero-config auto-provisioning
// so judges and new Jira sites work immediately without manual tenant mapping (ADR-014).
package auth

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
)

// ErrInstallationNotFound is returned when an installationId is not yet recorded.
var ErrInstallationNotFound = errors.New("installation not found")

// InstallationRecord captures the verified Forge installation metadata.
type InstallationRecord struct {
	InstallationID  string
	CloudID         string
	ApiBaseUrl      string
	EnvironmentType string
	Active          bool
}

// InstallationStore defines persistence operations for Forge site installations.
type InstallationStore interface {
	UpsertInstallation(ctx context.Context, rec *InstallationRecord) error
	GetInstallation(ctx context.Context, installationID string) (*InstallationRecord, error)
	MarkUninstalled(ctx context.Context, installationID string) error
}

// LifecycleHandler processes Forge app lifecycle webhooks (/lifecycle/installed, /lifecycle/uninstalled).
// Every webhook MUST pass cryptographic FIT verification before mutating installation state.
type LifecycleHandler struct {
	fitValidator *FITValidator
	store        InstallationStore
}

// NewLifecycleHandler constructs a LifecycleHandler.
func NewLifecycleHandler(fitValidator *FITValidator, store InstallationStore) *LifecycleHandler {
	return &LifecycleHandler{
		fitValidator: fitValidator,
		store:        store,
	}
}

// HandleInstalled processes avi:forge:installed:app triggers, storing cloudId and
// installationId from verified FIT claims and activating the tenant.
func (h *LifecycleHandler) HandleInstalled(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}

	verifiedFIT, err := h.fitValidator.Validate(r.Context(), r.Header.Get("Authorization"))
	if err != nil {
		log.Printf("[LIFECYCLE REJECT] installed FIT verification failed: %v", err)
		writeSecurityError(w, http.StatusUnauthorized, -32000, "Unauthorized: invalid FIT")
		return
	}

	if h.store != nil {
		rec := &InstallationRecord{
			InstallationID:  verifiedFIT.InstallationID,
			CloudID:         verifiedFIT.CloudID,
			ApiBaseUrl:      verifiedFIT.ApiBaseUrl,
			EnvironmentType: verifiedFIT.EnvironmentType,
			Active:          true,
		}
		if err := h.store.UpsertInstallation(r.Context(), rec); err != nil {
			log.Printf("[LIFECYCLE ERROR] upsert installation failed: %v", err)
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)
			return
		}
	}

	log.Printf("[LIFECYCLE] Installed cloudId=%s installationId=%s env=%s",
		verifiedFIT.CloudID, verifiedFIT.InstallationID, verifiedFIT.EnvironmentType)

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"status":         "installed",
		"cloudId":        verifiedFIT.CloudID,
		"installationId": verifiedFIT.InstallationID,
	})
}

// HandleUninstalled processes avi:forge:uninstalled:app triggers, marking the
// installation inactive while preserving audit and task history.
func (h *LifecycleHandler) HandleUninstalled(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}

	verifiedFIT, err := h.fitValidator.Validate(r.Context(), r.Header.Get("Authorization"))
	if err != nil {
		log.Printf("[LIFECYCLE REJECT] uninstalled FIT verification failed: %v", err)
		writeSecurityError(w, http.StatusUnauthorized, -32000, "Unauthorized: invalid FIT")
		return
	}

	if h.store != nil {
		err := h.store.MarkUninstalled(r.Context(), verifiedFIT.InstallationID)
		if err != nil && !errors.Is(err, ErrInstallationNotFound) {
			log.Printf("[LIFECYCLE ERROR] mark uninstalled failed: %v", err)
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)
			return
		}
	}

	log.Printf("[LIFECYCLE] Uninstalled cloudId=%s installationId=%s",
		verifiedFIT.CloudID, verifiedFIT.InstallationID)

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"status":         "uninstalled",
		"installationId": verifiedFIT.InstallationID,
	})
}
