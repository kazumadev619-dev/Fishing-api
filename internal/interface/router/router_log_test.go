package router

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"syscall"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestNew_LogsOmitQuery(t *testing.T) {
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

			r := buildRouter()
			r.GET("/broken-pipe", func(*gin.Context) { panic(syscall.EPIPE) })
			gin.SetMode(gin.DebugMode) // GIN_MODE を指定しないときの既定で、出力がいちばん多い

			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, tt.target, nil))

			assert.Equal(t, tt.wantStatus, w.Code)
			assert.Contains(t, logs.String(), tt.wantLog)
			assert.NotContains(t, logs.String(), dummy)
		})
	}
}
