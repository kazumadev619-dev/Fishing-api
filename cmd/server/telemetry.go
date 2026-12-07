package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

// setupTelemetry はトレースを OTLP で送る設定をし、残りのスパンを送り切る関数を返す。
// 送り先が無ければ何もしない（Next の src/instrumentation.ts と同じ）。送り先などは OTEL_* を SDK が読む。
func setupTelemetry(ctx context.Context) (func(context.Context) error, error) {
	if os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") == "" {
		return func(context.Context) error { return nil }, nil
	}
	exporter, err := otlptracehttp.New(ctx)
	if err != nil {
		return nil, fmt.Errorf("creating trace exporter: %w", err)
	}
	// 後に書いた WithFromEnv（OTEL_SERVICE_NAME など）が既定の名前に勝つ。
	res, err := resource.New(ctx,
		resource.WithAttributes(attribute.String("service.name", "fishing-api")),
		resource.WithTelemetrySDK(),
		resource.WithFromEnv(),
	)
	if err != nil {
		return nil, fmt.Errorf("creating trace resource: %w", err)
	}
	tp := sdktrace.NewTracerProvider(sdktrace.WithBatcher(exporter), sdktrace.WithResource(res))
	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagation.TraceContext{})
	return tp.Shutdown, nil
}

// telemetryFlushTimeout は終了時の送信を待つ上限。shutdownTimeout と preStop の残り（5 秒）に収める。
const telemetryFlushTimeout = 3 * time.Second

func flushTelemetry(ctx context.Context, shutdown func(context.Context) error) {
	// ctx は終了の合図で取り消し済みなので、取り消しだけを外す。
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), telemetryFlushTimeout)
	defer cancel()
	if err := shutdown(fctx); err != nil {
		slog.Error("failed to flush telemetry", "error", err)
	}
}

// traceHandler は ctx にスパンがあるログに trace_id と span_id を足す。
type traceHandler struct{ slog.Handler }

func (h traceHandler) Handle(ctx context.Context, r slog.Record) error {
	if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
		r.AddAttrs(slog.String("trace_id", sc.TraceID().String()), slog.String("span_id", sc.SpanID().String()))
	}
	return h.Handler.Handle(ctx, r) //nolint:wrapcheck // slog.Handler はエラーをそのまま返す
}

func (h traceHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return traceHandler{h.Handler.WithAttrs(attrs)}
}

func (h traceHandler) WithGroup(name string) slog.Handler {
	return traceHandler{h.Handler.WithGroup(name)}
}
