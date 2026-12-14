// Package signals adds metrics and OpenTelemetry log records to a service's
// traces, for the few services that export more than traces, such as the voice
// worker. It is its own package so the services that export only traces don't
// carry the metric and log exporters.
package signals

import (
	"context"
	"errors"
	"fmt"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/log/global"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"github.com/tactenai/t10-modkit/telemetry"
)

// Options says which signals besides traces to export.
type Options struct {
	Metrics, Logs bool
}

// Setup is telemetry.SetupConfig, then the metric and log exporters at the
// endpoint's /v1/metrics and /v1/logs. With no endpoint, or a bad one, none
// start, and metrics and logs stay on OpenTelemetry's no-op providers. The
// shutdown flushes all of them.
func Setup(ctx context.Context, cfg telemetry.Config, opts Options, options ...sdktrace.TracerProviderOption) (func(context.Context) error, error) {
	traces, err := telemetry.SetupConfig(ctx, cfg, options...)
	if err != nil {
		return nil, err
	}
	shutdowns := []func(context.Context) error{traces}
	shutdown := func(ctx context.Context) error {
		var errs []error
		for _, s := range shutdowns {
			errs = append(errs, s(ctx))
		}
		return errors.Join(errs...)
	}
	target, ok := telemetry.EndpointURL(cfg.Endpoint)
	if !ok || (!opts.Metrics && !opts.Logs) {
		return shutdown, nil
	}
	res, err := telemetry.Resource(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if opts.Metrics {
		exp, err := otlpmetrichttp.New(ctx, otlpmetrichttp.WithEndpointURL(target.JoinPath("v1/metrics").String()))
		if err != nil {
			return nil, fmt.Errorf("start otlp metric exporter at %q: %w", cfg.Endpoint, err)
		}
		mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(sdkmetric.NewPeriodicReader(exp)), sdkmetric.WithResource(res))
		otel.SetMeterProvider(mp)
		shutdowns = append(shutdowns, mp.Shutdown)
	}
	if opts.Logs {
		exp, err := otlploghttp.New(ctx, otlploghttp.WithEndpointURL(target.JoinPath("v1/logs").String()))
		if err != nil {
			return nil, fmt.Errorf("start otlp log exporter at %q: %w", cfg.Endpoint, err)
		}
		lp := sdklog.NewLoggerProvider(sdklog.WithProcessor(sdklog.NewBatchProcessor(exp)), sdklog.WithResource(res))
		global.SetLoggerProvider(lp)
		shutdowns = append(shutdowns, lp.Shutdown)
	}
	return shutdown, nil
}
