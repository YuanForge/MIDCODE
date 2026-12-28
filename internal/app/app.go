package app

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"time"

	_ "fanapi/docs"
	"fanapi/internal/cache"
	"fanapi/internal/config"
	"fanapi/internal/db"
	"fanapi/internal/handler"
	"fanapi/internal/middleware"
	"fanapi/internal/mq"
	"fanapi/internal/networkpolicy"
	"fanapi/internal/router"
	"fanapi/pkg/mailer"

	"github.com/gin-gonic/gin"
)

const (
	defaultStartupRetryInterval = 5 * time.Second
	maintenanceErrorMessage     = "系统维护中，服务暂时不可用，请加入 QQ 群 767281836 获取最新通知"
)

type App struct {
	cfg    *config.Config
	engine *gin.Engine
	cancel context.CancelFunc
}

type switchableHandler struct {
	current atomic.Pointer[http.Handler]
}

func newSwitchableHandler(initial http.Handler) *switchableHandler {
	h := &switchableHandler{}
	h.Swap(initial)
	return h
}

func (s *switchableHandler) Swap(next http.Handler) {
	s.current.Store(&next)
}

func (s *switchableHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if p := s.current.Load(); p != nil && *p != nil {
		(*p).ServeHTTP(w, r)
		return
	}
	http.Error(w, "service unavailable", http.StatusServiceUnavailable)
}

func newDegradedHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		if r.URL.Path == "/health" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			w.WriteHeader(http.StatusOK)
			if r.Method == http.MethodGet {
				_ = json.NewEncoder(w).Encode(map[string]string{
					"status": "degraded",
					"reason": "dependencies_unavailable",
				})
			}
			return
		}
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusServiceUnavailable)
		if r.Method != http.MethodHead {
			_ = json.NewEncoder(w).Encode(map[string]string{
				"error": maintenanceErrorMessage,
				"code":  "SERVICE_UNAVAILABLE",
			})
		}
	})
}

func Run() error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	return runWithRecovery(
		context.Background(),
		cfg,
		defaultStartupRetryInterval,
		func(c *config.Config) (http.Handler, error) {
			a, initErr := newWithConfig(c)
			if initErr != nil {
				return nil, initErr
			}
			return a.engine, nil
		},
		func(addr string, h http.Handler) error {
			log.Printf("server starting on %s", addr)
			return http.ListenAndServe(addr, h)
		},
	)
}

func runWithRecovery(
	ctx context.Context,
	cfg *config.Config,
	retryInterval time.Duration,
	initFn func(*config.Config) (http.Handler, error),
	serveFn func(addr string, h http.Handler) error,
) error {
	addr := fmt.Sprintf(":%d", cfg.Server.Port)
	h, err := initFn(cfg)
	if err == nil {
		return serveFn(addr, h)
	}

	log.Printf("[startup] dependencies unavailable (%v); starting in degraded mode and retrying every %s", err, retryInterval)
	switcher := newSwitchableHandler(newDegradedHandler())

	go func() {
		ticker := time.NewTicker(retryInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				recovered, retryErr := initFn(cfg)
				if retryErr != nil {
					log.Printf("[startup] dependency retry failed: %v", retryErr)
					continue
				}
				switcher.Swap(recovered)
				log.Printf("[startup] dependencies recovered; switched from degraded mode to full service")
				return
			}
		}
	}()

	return serveFn(addr, switcher)
}

func New() (*App, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	return newWithConfig(cfg)
}

func cleanupPartialRuntime() {
	mq.Close()
	cache.Close()
	db.Close()
}

func newWithConfig(cfg *config.Config) (app *App, err error) {
	defer func() {
		if err != nil {
			cleanupPartialRuntime()
		}
	}()

	// Rolling code-only deployments can reuse an already migrated schema.
	// Sync2 may otherwise rebuild custom indexes while the old API is serving.
	if err = db.Init(&cfg.DB, os.Getenv("FANAPI_SKIP_MIGRATIONS") != "1"); err != nil {
		return nil, fmt.Errorf("db: %w", err)
	}
	if _, err = db.Engine.Exec("DELETE FROM api_key_model_groups WHERE group_id IN (SELECT id FROM model_groups WHERE is_active = false)"); err != nil {
		return nil, fmt.Errorf("remove disabled model group bindings: %w", err)
	}
	if err = db.EnsureBotKeyTable(); err != nil {
		return nil, fmt.Errorf("bot key schema: %w", err)
	}
	if err = db.EnsureQQBindingTable(); err != nil {
		return nil, fmt.Errorf("QQ binding schema: %w", err)
	}
	log.Println("db connected")

	if err = cache.Init(&cfg.Redis); err != nil {
		return nil, fmt.Errorf("redis: %w", err)
	}
	log.Println("redis connected")

	clearChannelCache()

	if err = mq.Init(&cfg.NATS); err != nil {
		return nil, fmt.Errorf("nats: %w", err)
	}
	log.Println("nats connected")
	if err = mq.EnsureStream(); err != nil {
		return nil, fmt.Errorf("nats ensure stream: %w", err)
	}

	m := mailer.New(&cfg.SMTP)
	deps := router.Dependencies{
		Config:   cfg,
		Auth:     handler.NewAuthHandler(&cfg.Server, m),
		Vendor:   handler.NewVendorHandler(&cfg.Server),
		Reseller: handler.NewResellerHandler(cfg),
	}

	r := gin.New()
	// Exact deployment proxy/CDN hops; never trust arbitrary forwarded headers.
	if proxies := os.Getenv("FANAPI_CAPTCHA_TRUSTED_PROXIES"); proxies != "" {
		cfg.Server.TrustedProxies = strings.Split(proxies, ",")
	}
	r.RemoteIPHeaders = []string{"X-Forwarded-For"}
	if len(cfg.Server.TrustedProxies) > 0 {
		if err = r.SetTrustedProxies(cfg.Server.TrustedProxies); err != nil {
			return nil, fmt.Errorf("invalid trusted proxies: %w", err)
		}
	} else if err = r.SetTrustedProxies(nil); err != nil {
		return nil, fmt.Errorf("disable trusted proxies failed: %w", err)
	}
	r.Use(handler.CaptureIngressTiming)
	r.Use(gin.Logger())
	r.Use(middleware.SecurityAudit())
	r.Use(gin.Recovery())
	r.Use(middleware.RateLimit())
	var networkPolicy *networkpolicy.Policy
	networkPolicy, err = networkpolicy.FromEnv()
	if err != nil {
		return nil, fmt.Errorf("website network policy: %w", err)
	}
	var networkGuard gin.HandlerFunc
	networkGuard, err = middleware.WebsiteNetwork(networkPolicy, cfg.Server.TrustedProxies)
	if err != nil {
		return nil, fmt.Errorf("website proxy configuration: %w", err)
	}
	r.Use(networkGuard)
	if networkPolicy != nil {
		log.Printf("website datacenter policy enabled: %d ranges, %d exceptions", networkPolicy.Deny.Count(), networkPolicy.Allow.Count())
	}
	r.Use(func(c *gin.Context) {
		c.Set("app_config", cfg)
		c.Next()
	})
	r.Static("/uploads", "uploads")
	router.Register(r, deps)

	ctx, jobCancel := context.WithCancel(context.Background())
	if err = startJobs(ctx, cfg); err != nil {
		jobCancel()
		return nil, err
	}

	return &App{cfg: cfg, engine: r, cancel: jobCancel}, nil
}

func (a *App) Run() error {
	addr := fmt.Sprintf(":%d", a.cfg.Server.Port)
	log.Printf("server starting on %s", addr)
	return a.engine.Run(addr)
}

func clearChannelCache() {
	keys, err := cache.Client.Keys(context.Background(), "channel:*").Result()
	if err != nil || len(keys) == 0 {
		return
	}
	cache.Client.Del(context.Background(), keys...)
	log.Printf("cleared %d channel cache keys on startup", len(keys))
}
