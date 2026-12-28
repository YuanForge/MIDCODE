package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"fanapi/internal/config"
)

func TestRunWithRecoveryEntersDegradedModeAndRecovers(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var attempts atomic.Int32
	recoveredHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok","recovered":true}`))
	})

	cfg := &config.Config{}
	cfg.Server.Port = 8080

	var servedHandler http.Handler
	err := runWithRecovery(
		ctx,
		cfg,
		20*time.Millisecond,
		func(_ *config.Config) (http.Handler, error) {
			if attempts.Add(1) < 3 {
				return nil, errors.New("dial tcp 172.17.0.1:15432: connect: connection refused")
			}
			return recoveredHandler, nil
		},
		func(addr string, h http.Handler) error {
			if addr != ":8080" {
				t.Fatalf("unexpected addr: %s", addr)
			}
			servedHandler = h

			// While degraded: /health returns 200 degraded, /public/settings returns 503 SERVICE_UNAVAILABLE.
			healthRec := httptest.NewRecorder()
			h.ServeHTTP(healthRec, httptest.NewRequest(http.MethodGet, "/health", nil))
			if healthRec.Code != http.StatusOK {
				t.Fatalf("expected 200 on degraded /health, got %d", healthRec.Code)
			}
			var healthBody map[string]string
			if err := json.Unmarshal(healthRec.Body.Bytes(), &healthBody); err != nil {
				t.Fatalf("decode /health body: %v", err)
			}
			if healthBody["status"] != "degraded" {
				t.Fatalf("expected degraded status, got %q", healthBody["status"])
			}

			settingsRec := httptest.NewRecorder()
			h.ServeHTTP(settingsRec, httptest.NewRequest(http.MethodGet, "/public/settings", nil))
			if settingsRec.Code != http.StatusServiceUnavailable {
				t.Fatalf("expected 503 on degraded /public/settings, got %d", settingsRec.Code)
			}
			var settingsBody map[string]string
			if err := json.Unmarshal(settingsRec.Body.Bytes(), &settingsBody); err != nil {
				t.Fatalf("decode /public/settings body: %v", err)
			}
			if settingsBody["code"] != "SERVICE_UNAVAILABLE" {
				t.Fatalf("expected SERVICE_UNAVAILABLE code, got %q", settingsBody["code"])
			}
			if !strings.Contains(settingsBody["error"], "767281836") {
				t.Fatalf("expected QQ group in degraded error message, got %q", settingsBody["error"])
			}

			// Wait for background recovery goroutine to swap to the full handler.
			deadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(deadline) {
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/public/settings", nil))
				if rec.Code == http.StatusOK {
					return nil
				}
				time.Sleep(15 * time.Millisecond)
			}
			return errors.New("timed out waiting for degraded server to recover")
		},
	)
	if err != nil {
		t.Fatalf("runWithRecovery failed: %v", err)
	}
	if servedHandler == nil {
		t.Fatal("expected serveFn to be called")
	}
}

func TestRunWithRecoveryServesImmediatelyWhenHealthy(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg := &config.Config{}
	cfg.Server.Port = 8081

	var calls atomic.Int32
	healthy := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})

	err := runWithRecovery(
		ctx,
		cfg,
		20*time.Millisecond,
		func(_ *config.Config) (http.Handler, error) {
			calls.Add(1)
			return healthy, nil
		},
		func(addr string, h http.Handler) error {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("expected 200, got %d", rec.Code)
			}
			return nil
		},
	)
	if err != nil {
		t.Fatalf("runWithRecovery failed: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected exactly 1 init attempt when healthy, got %d", calls.Load())
	}
}
