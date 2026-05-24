package observability

import (
	"context"
	"os"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	"go.uber.org/zap"
)

type Setup struct {
	Middleware gin.HandlerFunc
	Shutdown   func(context.Context) error
}

func Init(ctx context.Context, log *zap.Logger) (*Setup, error) {
	enabled := envBool("OTEL_ENABLED", true)
	if !enabled {
		log.Info("otel disabled")
		return &Setup{Middleware: func(c *gin.Context) { c.Next() }, Shutdown: func(context.Context) error { return nil }}, nil
	}

	service := envOr("OTEL_SERVICE_NAME", "ledger-command")
	env := envOr("OTEL_ENV", "local")
	endpoint := envOr("OTEL_EXPORTER_OTLP_ENDPOINT", "localhost:4318")
	insecure := envBool("OTEL_EXPORTER_OTLP_INSECURE", true)

	res, err := resource.New(ctx,
		resource.WithAttributes(
			attribute.String("service.name", service),
			attribute.String("deployment.environment", env),
		),
	)
	if err != nil {
		return nil, err
	}

	traceOpts := []otlptracehttp.Option{otlptracehttp.WithEndpoint(endpoint)}
	if insecure {
		traceOpts = append(traceOpts, otlptracehttp.WithInsecure())
	}
	traceExp, err := otlptracehttp.New(ctx, traceOpts...)
	if err != nil {
		return nil, err
	}

	tp := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(traceExp),
		sdktrace.WithResource(res),
	)
	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))

	metricOpts := []otlpmetrichttp.Option{otlpmetrichttp.WithEndpoint(endpoint)}
	if insecure {
		metricOpts = append(metricOpts, otlpmetrichttp.WithInsecure())
	}
	metricExp, err := otlpmetrichttp.New(ctx, metricOpts...)
	if err != nil {
		return nil, err
	}

	mp := sdkmetric.NewMeterProvider(
		sdkmetric.WithReader(sdkmetric.NewPeriodicReader(metricExp, sdkmetric.WithInterval(10*time.Second))),
		sdkmetric.WithResource(res),
	)
	otel.SetMeterProvider(mp)

	tracer := otel.Tracer("ledger-command/http")
	meter := otel.Meter("ledger-command/http")

	reqCount, err := meter.Int64Counter("http.server.request.count", metric.WithDescription("Total HTTP requests"))
	if err != nil {
		return nil, err
	}
	latencyMs, err := meter.Float64Histogram("http.server.request.latency_ms", metric.WithDescription("HTTP request latency in milliseconds"))
	if err != nil {
		return nil, err
	}

	log.Info("otel enabled",
		zap.String("service", service),
		zap.String("environment", env),
		zap.String("otlp_endpoint", endpoint),
	)

	mw := ginMiddleware(tracer, reqCount, latencyMs)

	shutdown := func(ctx context.Context) error {
		if err := mp.Shutdown(ctx); err != nil {
			return err
		}
		return tp.Shutdown(ctx)
	}

	return &Setup{Middleware: mw, Shutdown: shutdown}, nil
}

func ginMiddleware(tracer trace.Tracer, reqCount metric.Int64Counter, latencyMs metric.Float64Histogram) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		path := c.FullPath()
		if path == "" {
			path = c.Request.URL.Path
		}

		ctx, span := tracer.Start(c.Request.Context(), c.Request.Method+" "+path,
			trace.WithAttributes(
				attribute.String("http.method", c.Request.Method),
				attribute.String("http.route", path),
			),
		)
		defer span.End()

		c.Request = c.Request.WithContext(ctx)
		c.Next()

		status := int64(c.Writer.Status())
		attrs := []attribute.KeyValue{
			attribute.String("http.method", c.Request.Method),
			attribute.String("http.route", path),
			attribute.Int64("http.status_code", status),
		}

		reqCount.Add(ctx, 1, metric.WithAttributes(attrs...))
		latencyMs.Record(ctx, float64(time.Since(start).Milliseconds()), metric.WithAttributes(attrs...))
		span.SetAttributes(attrs...)
		if len(c.Errors) > 0 {
			span.RecordError(c.Errors.Last())
		}
	}
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envBool(key string, def bool) bool {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return def
	}
	return b
}


