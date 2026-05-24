// Package main is the composition root.
// It is the ONLY place that knows about every layer — it wires them together
// and starts the server. Nothing else imports across layer boundaries.
package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	kafkaadapter "github.com/mariosoaresreis/go-ledger-command/internal/adapters/kafka"
	"github.com/mariosoaresreis/go-ledger-command/internal/adapters/outbox"
	pgadapter "github.com/mariosoaresreis/go-ledger-command/internal/adapters/postgres"
	"github.com/mariosoaresreis/go-ledger-command/internal/application"
	"github.com/mariosoaresreis/go-ledger-command/internal/docs"
	"github.com/mariosoaresreis/go-ledger-command/internal/handler"
	"github.com/mariosoaresreis/go-ledger-command/internal/observability"
)

func main() {
	log := mustLogger()
	defer log.Sync() //nolint:errcheck

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	obs, err := observability.Init(ctx, log)
	if err != nil {
		log.Fatal("otel init", zap.Error(err))
	}
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := obs.Shutdown(shutCtx); err != nil {
			log.Error("otel shutdown", zap.Error(err))
		}
	}()

	// ── Infrastructure ──────────────────────────────────────────────────────
	pool := mustPool(ctx, mustEnv("DATABASE_URL"), log)
	defer pool.Close()

	pub := kafkaadapter.New([]string{mustEnv("KAFKA_BROKER")}, log)
	defer pub.Close() //nolint:errcheck

	// ── Wire layers (dependency injection by hand — no DI container) ────────
	//
	//   adapters  →  ports  →  application  →  domain
	//
	repo      := pgadapter.New(pool)
	outboxRepo := pgadapter.NewOutboxRepo(pool)
	svc       := application.New(repo, pub, log)
	h         := handler.New(svc, log)

	// ── Outbox relay ────────────────────────────────────────────────────────
	// The relay polls outbox_events and forwards them to Kafka, guaranteeing
	// at-least-once delivery even when Kafka is temporarily unavailable.
	relay := outbox.NewRelay(outboxRepo, pub, log,
		500*time.Millisecond, // poll interval
		100,                  // batch size
	)
	go relay.Run(ctx)

	// ── Router ──────────────────────────────────────────────────────────────
	gin.SetMode(envOr("GIN_MODE", "release"))
	r := gin.New()
	r.Use(gin.Recovery(), obs.Middleware, requestLogger(log))

	r.GET("/health", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok", "service": "ledger-command"})
	})
	r.GET("/ready", func(c *gin.Context) {
		if err := pool.Ping(c.Request.Context()); err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "ready"})
	})
	r.GET("/swagger-doc.json", func(c *gin.Context) {
		c.Data(http.StatusOK, "application/json; charset=utf-8", docs.CommandOpenAPI())
	})
	r.GET("/swagger", func(c *gin.Context) {
		c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(swaggerUIHTML("/swagger-doc.json")))
	})
	r.GET("/swagger/index.html", func(c *gin.Context) {
		c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(swaggerUIHTML("/swagger-doc.json")))
	})

	h.Register(r.Group("/v1"))

	srv := &http.Server{
		Addr:         ":" + envOr("PORT", "8080"),
		Handler:      r,
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 30 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	go func() {
		log.Info("ledger-command starting", zap.String("addr", srv.Addr))
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatal("server error", zap.Error(err))
		}
	}()

	<-ctx.Done()
	log.Info("shutdown signal — draining...")

	shutCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutCtx); err != nil {
		log.Error("graceful shutdown failed", zap.Error(err))
	}
	log.Info("server stopped")
}

// ── helpers ──────────────────────────────────────────────────────────────────

func mustPool(ctx context.Context, dsn string, log *zap.Logger) *pgxpool.Pool {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		log.Fatal("pg config", zap.Error(err))
	}
	cfg.MaxConns = 25
	cfg.MinConns = 5
	cfg.MaxConnLifetime = 30 * time.Minute
	cfg.MaxConnIdleTime = 5 * time.Minute

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		log.Fatal("pg connect", zap.Error(err))
	}
	if err := pool.Ping(ctx); err != nil {
		log.Fatal("pg ping", zap.Error(err))
	}
	log.Info("postgres connected")
	return pool
}

func mustLogger() *zap.Logger {
	l, err := zap.NewProduction()
	if err != nil {
		panic(err)
	}
	return l
}

func mustEnv(key string) string {
	v := os.Getenv(key)
	if v == "" {
		panic("required env var not set: " + key)
	}
	return v
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func requestLogger(log *zap.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		log.Info("http",
			zap.String("method", c.Request.Method),
			zap.String("path", c.FullPath()),
			zap.Int("status", c.Writer.Status()),
			zap.Duration("latency", time.Since(start)),
			zap.String("ip", c.ClientIP()),
		)
	}
}

func swaggerUIHTML(specPath string) string {
  return strings.ReplaceAll(`<!doctype html>
<html>
<head>
  <meta charset="utf-8" />
  <title>Swagger UI</title>
  <link rel="stylesheet" href="https://unpkg.com/swagger-ui-dist@5/swagger-ui.css" />
</head>
<body>
  <div id="swagger-ui"></div>
  <script src="https://unpkg.com/swagger-ui-dist@5/swagger-ui-bundle.js"></script>
  <script>
	window.ui = SwaggerUIBundle({
	  url: "__SPEC_PATH__",
	  dom_id: '#swagger-ui'
	});
  </script>
</body>
</html>
`, "__SPEC_PATH__", specPath)
}

