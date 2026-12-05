// Package sample implements HTTP JSON endpoints (/api/sample, /api/sample/load,
// /api/sample/reset) exposed behind Quorum's FIT + /myself security middleware.
package sample

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"quorum/agent/internal/auth"
	"quorum/agent/internal/store"
)

type projectActionRequest struct {
	ProjectKey string `json:"projectKey"`
}

// Handler serves /api/sample* requests scoped strictly to the authenticated caller.
type Handler struct {
	svc   *Service
	store store.Store
}

// NewHandler creates a Handler backed by svc and s.
func NewHandler(svc *Service, s store.Store) *Handler {
	return &Handler{svc: svc, store: s}
}

// HandleStatus serves GET /api/sample.
func (h *Handler) HandleStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	caller, scope, token, ok := h.extractCaller(w, r)
	if !ok {
		return
	}
	if installed, _ := h.isInstalled(r, caller.InstallationID); !installed {
		writeJSON(w, http.StatusOK, &Result{
			Status:        "not_configured",
			Installed:     false,
			SimulatedOnly: true,
			Message:       "Quorum site installation is inactive or not provisioned yet.",
		})
		return
	}

	res, err := h.svc.GetStatus(r.Context(), scope, caller.ApiBaseUrl, token)
	if err != nil && res == nil {
		writeErrorJSON(w, statusForErr(err), err.Error())
		return
	}
	if err != nil && res != nil && len(res.Projects) == 0 {
		res.Message = err.Error()
	}
	writeJSON(w, http.StatusOK, res)
}

// HandleLoad serves POST /api/sample/load.
func (h *Handler) HandleLoad(w http.ResponseWriter, r *http.Request) {
	h.handleAction(w, r, false)
}

// HandleReset serves POST /api/sample/reset.
func (h *Handler) HandleReset(w http.ResponseWriter, r *http.Request) {
	h.handleAction(w, r, true)
}

func (h *Handler) handleAction(w http.ResponseWriter, r *http.Request, isReset bool) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	caller, scope, token, ok := h.extractCaller(w, r)
	if !ok {
		return
	}
	if installed, _ := h.isInstalled(r, caller.InstallationID); !installed {
		writeErrorJSON(w, http.StatusPreconditionFailed, "Quorum installation is inactive; reinstall or refresh site provisioning first.")
		return
	}

	var req projectActionRequest
	if r.Body != nil {
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 16384))
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &req)
		}
	}

	var (
		res *Result
		err error
	)
	if isReset {
		res, err = h.svc.Reset(r.Context(), scope, caller.ApiBaseUrl, token, req.ProjectKey)
	} else {
		res, err = h.svc.Load(r.Context(), scope, caller.ApiBaseUrl, token, req.ProjectKey)
	}
	if err != nil {
		writeErrorJSON(w, statusForErr(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) extractCaller(w http.ResponseWriter, r *http.Request) (*auth.CallerIdentity, store.Scope, string, bool) {
	caller, ok := auth.CallerFromContext(r.Context())
	if !ok {
		writeErrorJSON(w, http.StatusUnauthorized, "Unauthorized: missing caller context")
		return nil, store.Scope{}, "", false
	}
	scope := store.Scope{
		InstallationID: caller.InstallationID,
		CloudID:        caller.CloudID,
		UserAccountID:  caller.UserAccountID,
	}
	token := auth.UserOAuthTokenFromContext(r.Context())
	return caller, scope, token, true
}

func (h *Handler) isInstalled(r *http.Request, installationID string) (bool, error) {
	if h.store == nil || installationID == "" {
		return true, nil
	}
	inst, err := h.store.GetInstallation(r.Context(), installationID)
	if err != nil || inst == nil || !inst.Active {
		return false, err
	}
	return true, nil
}

func statusForErr(err error) int {
	switch {
	case errors.Is(err, ErrMissingUserToken), errors.Is(err, ErrJiraPermission):
		return http.StatusForbidden
	case errors.Is(err, ErrNoAccessibleProjects):
		return http.StatusBadRequest
	default:
		return http.StatusBadGateway
	}
}

func writeJSON(w http.ResponseWriter, code int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErrorJSON(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]interface{}{
		"error":   msg,
		"message": msg,
	})
}
