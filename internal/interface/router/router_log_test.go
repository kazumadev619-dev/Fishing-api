package router

import (
	"bytes"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"syscall"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

func TestNew_LogsAndSpansOmitQuery(t *testing.T) {
	const dummy = "dummy-query-value"

	tests := []struct {
		name, target, wantLog string
		wantStatus            int
	}{
		// usecase が nil なので、token を読んだあとで panic する
		{"panic", "/api/auth/verify-email?token=" + dummy, "panic recovered", http.StatusInternalServerError},
		{"broken pipe", "/broken-pipe?token=" + dummy, "/broken-pipe", http.StatusOK},
		{"trailing slash", "/api/auth/verify-email/?token=" + dummy, "/api/auth/verify-email/", http.StatusNotFound},
		{"unknown path", "/nope?other=" + dummy, "/nope", http.StatusNotFound},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			out, errOut, logger := gin.DefaultWriter, gin.DefaultErrorWriter, slog.Default()
			t.Cleanup(func() {
				gin.DefaultWriter, gin.DefaultErrorWriter = out, errOut
				slog.SetDefault(logger)
				gin.SetMode(gin.TestMode)
			})
			gin.DefaultWriter, gin.DefaultErrorWriter = &logs, &logs
			slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))

			spans, tp := tracetest.NewSpanRecorder(), otel.GetTracerProvider()
			t.Cleanup(func() { otel.SetTracerProvider(tp) })
			otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans)))

			r := buildRouter() // otelgin は組み立てるときの TracerProvider を使う
			r.GET("/broken-pipe", func(*gin.Context) { panic(syscall.EPIPE) })
			gin.SetMode(gin.DebugMode) // GIN_MODE を指定しないときの既定で、出力がいちばん多い

			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, tt.target, nil))

			assert.Equal(t, tt.wantStatus, w.Code)
			assert.Contains(t, logs.String(), tt.wantLog)
			assert.NotContains(t, logs.String(), dummy)

			ended := spans.Ended()
			require.Len(t, ended, 1)
			assert.NotContains(t, fmt.Sprint(ended[0].Name(), ended[0].Events(), ended[0].Status()), dummy)
			for _, a := range ended[0].Attributes() {
				assert.NotContains(t, a.Value.String(), dummy)
			}
		})
	}
}

func TestNew_AccessLogTraceID(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		t.Run(fmt.Sprintf("otel enabled=%t", enabled), func(t *testing.T) {
			var logs bytes.Buffer
			out := gin.DefaultWriter
			t.Cleanup(func() { gin.DefaultWriter = out })
			gin.DefaultWriter = &logs

			spans, prev := tracetest.NewSpanRecorder(), otel.GetTracerProvider()
			t.Cleanup(func() { otel.SetTracerProvider(prev) })
			// 無効のときは setupTelemetry が何も設定しない。他のテストの設定が残るので、既定と同じ noop にする。
			var tp trace.TracerProvider = noop.NewTracerProvider()
			if enabled {
				tp = sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans))
			}
			otel.SetTracerProvider(tp)

			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/health?q=dummyplace", nil)
			req.Header.Set("Traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
			buildRouter().ServeHTTP(httptest.NewRecorder(), req)

			line := logs.String()
			assert.NotContains(t, line, "dummyplace")
			if !enabled {
				assert.Regexp(t, `^\[GIN\] .*"/health"\n$`, line)
				return
			}
			require.Len(t, spans.Ended(), 1)
			assert.Regexp(t, `^\[GIN\] .*"/health" trace_id=`+spans.Ended()[0].SpanContext().TraceID().String()+`\n$`, line)
		})
	}
}
