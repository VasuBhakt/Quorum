package health_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"quorum/agent/internal/health"
	"quorum/agent/internal/store"
)

func TestHealthAndReadiness(t *testing.T) {
	t.Run("healthz returns 200 for GET and HEAD", func(t *testing.T) {
		h := health.NewHandler(health.ReadinessCheck{
			StartedAt: time.Now().UTC().Add(-10 * time.Second),
		})
		mux := http.NewServeMux()
		mux.HandleFunc("GET /healthz", h.HandleHealthz)

		for _, method := range []string{http.MethodGet, http.MethodHead} {
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(method, "/healthz", nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("%s /healthz: expected 200, got %d", method, rec.Code)
			}
			if method == http.MethodGet {
				var body map[string]interface{}
				if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
					t.Fatalf("decode /healthz: %v", err)
				}
				if body["status"] != "ok" || body["service"] != "quorum-agent" {
					t.Fatalf("unexpected /healthz body: %+v", body)
				}
			}
		}
	})

	t.Run("readyz succeeds with healthy SQLite store and fixtures", func(t *testing.T) {
		sqlStore, err := store.NewSQLiteStore(":memory:")
		if err != nil {
			t.Fatalf("NewSQLiteStore: %v", err)
		}
		defer sqlStore.Close()

		h := health.NewHandler(health.ReadinessCheck{
			StorageMode:   "sqlite",
			ForgeAppID:  "ari:cloud:ecosystem::app/021e1d66-e13e-4268-b459-94af2a451069",
			PingStore:     sqlStore.Ping,
			CheckFixtures: func() error { return nil },
		})

		rec := httptest.NewRecorder()
		h.HandleReadyz(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d (%s)", rec.Code, rec.Body.String())
		}
		var body struct {
			Status          string            `json:"status"`
			Storage         string            `json:"storage"`
			FitVerification string            `json:"fitVerification"`
			Checks          map[string]string `json:"checks"`
		}
		_ = json.NewDecoder(rec.Body).Decode(&body)
		if body.Status != "ready" || body.Storage != "sqlite" || body.FitVerification != "enabled" {
			t.Fatalf("unexpected /readyz payload: %+v", body)
		}
		if body.Checks["storage"] != "ok" || body.Checks["config"] != "ok" || body.Checks["fixtures"] != "ok" {
			t.Fatalf("expected all checks ok, got %+v", body.Checks)
		}
	})

	t.Run("readyz returns 503 when SQLite store is closed or config/fixtures fail", func(t *testing.T) {
		sqlStore, err := store.NewSQLiteStore(":memory:")
		if err != nil {
			t.Fatalf("NewSQLiteStore: %v", err)
		}
		_ = sqlStore.Close()

		h := health.NewHandler(health.ReadinessCheck{
			StorageMode:   "sqlite",
			ForgeAppID:  "",
			PingStore:     func(ctx context.Context) error { return sqlStore.Ping(ctx) },
			CheckFixtures: func() error { return errors.New("missing fixture") },
		})

		rec := httptest.NewRecorder()
		h.HandleReadyz(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503 on unhealthy dependencies, got %d (%s)", rec.Code, rec.Body.String())
		}
		var body struct {
			Status string            `json:"status"`
			Checks map[string]string `json:"checks"`
		}
		_ = json.NewDecoder(rec.Body).Decode(&body)
		if body.Status != "not_ready" || body.Checks["storage"] != "error" || body.Checks["config"] != "error" || body.Checks["fixtures"] != "error" {
			t.Fatalf("expected all checks error, got %+v", body)
		}
	})
}
