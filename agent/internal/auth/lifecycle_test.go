package auth_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"quorum/agent/internal/auth"
)

type memInstallStore struct {
	mu   sync.RWMutex
	recs map[string]*auth.InstallationRecord
}

func newMemInstallStore() *memInstallStore {
	return &memInstallStore{recs: make(map[string]*auth.InstallationRecord)}
}

func (m *memInstallStore) UpsertInstallation(_ context.Context, rec *auth.InstallationRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, existing := range m.recs {
		if existing.CloudID == rec.CloudID && id != rec.InstallationID {
			existing.Active = false
		}
	}
	cp := *rec
	m.recs[rec.InstallationID] = &cp
	return nil
}

func (m *memInstallStore) GetInstallation(_ context.Context, installationID string) (*auth.InstallationRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec, ok := m.recs[installationID]
	if !ok {
		return nil, auth.ErrInstallationNotFound
	}
	cp := *rec
	return &cp, nil
}

func (m *memInstallStore) MarkUninstalled(_ context.Context, installationID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.recs[installationID]
	if !ok {
		return auth.ErrInstallationNotFound
	}
	rec.Active = false
	return nil
}

func TestLifecycleAndAutoProvisioning(t *testing.T) {
	privKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate RSA key: %v", err)
	}
	keyProvider := &mockKeyProvider{
		keys: map[string]*rsa.PublicKey{"test-kid": &privKey.PublicKey},
	}
	validator := auth.NewFITValidator("ari:cloud:ecosystem::app/test-app-id", keyProvider, false)
	installStore := newMemInstallStore()
	lifecycle := auth.NewLifecycleHandler(validator, installStore)

	makeFITForInstall := func(installID, cloudID string) string {
		return generateTestToken(t, privKey, "test-kid", nil, map[string]interface{}{
			"context": map[string]interface{}{
				"cloudId": cloudID,
			},
			"app": map[string]interface{}{
				"id":             "ari:cloud:ecosystem::app/test-app-id",
				"installationId": installID,
				"apiBaseUrl":     "https://api.atlassian.com/ex/jira/" + cloudID,
				"environment":    map[string]interface{}{"type": "PRODUCTION"},
				"installation": map[string]interface{}{
					"id": installID,
					"contexts": []map[string]interface{}{
						{"cloudId": cloudID, "apiBaseUrl": "https://api.atlassian.com/ex/jira/" + cloudID},
					},
				},
			},
		})
	}

	t.Run("unverified installed webhook is rejected with 401", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/lifecycle/installed", nil)
		w := httptest.NewRecorder()
		lifecycle.HandleInstalled(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 Unauthorized, got %d", w.Code)
		}
	})

	t.Run("installed -> uninstalled -> reinstall supersedes old installation", func(t *testing.T) {
		tok1 := makeFITForInstall("inst-1", "cloud-abc")
		req1 := httptest.NewRequest(http.MethodPost, "/lifecycle/installed", nil)
		req1.Header.Set("Authorization", "Bearer "+tok1)
		w1 := httptest.NewRecorder()
		lifecycle.HandleInstalled(w1, req1)
		if w1.Code != http.StatusOK {
			t.Fatalf("installed failed: %d %s", w1.Code, w1.Body.String())
		}

		rec1, err := installStore.GetInstallation(context.Background(), "inst-1")
		if err != nil || !rec1.Active || rec1.CloudID != "cloud-abc" {
			t.Fatalf("expected active inst-1, got %+v (err=%v)", rec1, err)
		}

		// Uninstall inst-1
		reqUn := httptest.NewRequest(http.MethodPost, "/lifecycle/uninstalled", nil)
		reqUn.Header.Set("Authorization", "Bearer "+tok1)
		wUn := httptest.NewRecorder()
		lifecycle.HandleUninstalled(wUn, reqUn)
		if wUn.Code != http.StatusOK {
			t.Fatalf("uninstalled failed: %d", wUn.Code)
		}

		rec1After, _ := installStore.GetInstallation(context.Background(), "inst-1")
		if rec1After.Active {
			t.Fatal("expected inst-1 to be inactive after uninstall")
		}

		// Reinstall on same cloud-abc with new installationId inst-2
		tok2 := makeFITForInstall("inst-2", "cloud-abc")
		req2 := httptest.NewRequest(http.MethodPost, "/lifecycle/installed", nil)
		req2.Header.Set("Authorization", "Bearer "+tok2)
		w2 := httptest.NewRecorder()
		lifecycle.HandleInstalled(w2, req2)
		if w2.Code != http.StatusOK {
			t.Fatalf("reinstall failed: %d", w2.Code)
		}

		rec2, err := installStore.GetInstallation(context.Background(), "inst-2")
		if err != nil || !rec2.Active {
			t.Fatalf("expected inst-2 active, got %+v (err=%v)", rec2, err)
		}
	})

	t.Run("fresh site auto-provisions on first A2A call and uninstalled site is rejected", func(t *testing.T) {
		mw := auth.NewSecurityMiddleware(
			validator,
			&stubUserResolver{user: &auth.JiraUser{AccountID: "acct-judge", Active: true}},
			nil,
			auth.SecurityConfig{MaxRequestBodyBytes: 1024},
		).WithInstallationStore(installStore)

		okNext := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		})

		// 1. Brand new installation inst-fresh (no prior webhook) auto-provisions cleanly
		tokFresh := makeFITForInstall("inst-fresh", "cloud-fresh")
		req := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewBufferString(`{}`))
		req.Header.Set("Authorization", "Bearer "+tokFresh)
		req.Header.Set("x-forge-oauth-user", "judge-tok")
		w := httptest.NewRecorder()
		mw.Wrap(okNext).ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("expected fresh site to auto-provision and return 200, got %d: %s", w.Code, w.Body.String())
		}

		rec, err := installStore.GetInstallation(context.Background(), "inst-fresh")
		if err != nil || !rec.Active || rec.CloudID != "cloud-fresh" {
			t.Fatalf("expected inst-fresh to be auto-provisioned in store, got %+v (err=%v)", rec, err)
		}

		// 2. Uninstalled installation inst-1 is rejected with 401
		tokUninstalled := makeFITForInstall("inst-1", "cloud-abc")
		req2 := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewBufferString(`{}`))
		req2.Header.Set("Authorization", "Bearer "+tokUninstalled)
		req2.Header.Set("x-forge-oauth-user", "judge-tok")
		w2 := httptest.NewRecorder()
		mw.Wrap(okNext).ServeHTTP(w2, req2)
		if w2.Code != http.StatusUnauthorized {
			t.Fatalf("expected uninstalled site to fail closed with 401, got %d", w2.Code)
		}
	})
}
