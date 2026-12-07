package middleware_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/kazumadev619-dev/fishing-api/internal/interface/middleware"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

func TestTracing(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	prevTP, prevProp := otel.GetTracerProvider(), otel.GetTextMapPropagator()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() {
		otel.SetTracerProvider(prevTP)
		otel.SetTextMapPropagator(prevProp)
	})

	var token, rawQuery, traceID string
	r := gin.New()
	r.Use(middleware.Tracing()...)
	r.GET("/verify", func(c *gin.Context) {
		token, rawQuery = c.Query("token"), c.Request.URL.RawQuery
		traceID = trace.SpanContextFromContext(c.Request.Context()).TraceID().String()
		c.Status(http.StatusOK)
	})

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/verify?token=not-a-real-value", nil)
	req.Header.Set("traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	r.ServeHTTP(httptest.NewRecorder(), req)

	assert.Equal(t, "not-a-real-value", token, "ハンドラはクエリを読める")
	assert.Equal(t, "token=not-a-real-value", rawQuery)
	assert.Equal(t, "4bf92f3577b34da6a3ce929d0e0e4736", traceID, "呼び出し元の trace を引き継ぐ")

	spans := rec.Ended()
	require.Len(t, spans, 1)
	assert.NotContains(t, fmt.Sprint(spans[0].Attributes(), spans[0].Events(), spans[0].Status(), spans[0].Name()), "not-a-real-value")
	for _, a := range spans[0].Attributes() {
		assert.NotContains(t, a.Value.String(), "not-a-real-value")
	}
}
