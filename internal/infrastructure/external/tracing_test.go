package external

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

const sentinel = "not-a-real-value" // API キーの代わり

const dummyTerm = "dummyplace 検索" // 利用者の検索語の代わり。dummyplace はエンコードしても残る

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// record はスパンと slog の出力を取る。
func record(t *testing.T) (*tracetest.SpanRecorder, *bytes.Buffer) {
	t.Helper()
	rec := tracetest.NewSpanRecorder()
	prevTP, prevProp, prevLog := otel.GetTracerProvider(), otel.GetTextMapPropagator(), slog.Default()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	otel.SetTextMapPropagator(propagation.TraceContext{})
	logs := &bytes.Buffer{}
	slog.SetDefault(slog.New(slog.NewJSONHandler(logs, nil)))
	t.Cleanup(func() {
		otel.SetTracerProvider(prevTP)
		otel.SetTextMapPropagator(prevProp)
		slog.SetDefault(prevLog)
	})
	return rec, logs
}

// dump はスパンの名前・属性・イベント・ステータス説明をすべて文字列にする。
func dump(spans []sdktrace.ReadOnlySpan) string {
	var b bytes.Buffer
	for _, s := range spans {
		fmt.Fprintln(&b, s.Name(), s.Status().Description)
		for _, a := range s.Attributes() {
			fmt.Fprintln(&b, a.Key, a.Value.String())
		}
		for _, e := range s.Events() {
			fmt.Fprintln(&b, e.Name)
			for _, a := range e.Attributes {
				fmt.Fprintln(&b, a.Key, a.Value.String())
			}
		}
	}
	return b.String()
}

func TestUpstreamTracingNeverRecordsAPIKey(t *testing.T) {
	calls := map[string]func(base string, hc *http.Client) error{
		"openweathermap": func(base string, hc *http.Client) error {
			c := newWeatherClientWithHTTPClient(sentinel, base, hc)
			c.fetch.backoff = time.Millisecond
			_, err := c.FetchForecast(context.Background(), 35, 139, "metric")
			return err
		},
		"google maps": func(base string, hc *http.Client) error {
			c := newMapsClientWithHTTPClient(sentinel, base, hc)
			c.fetch.backoff = time.Millisecond
			_, err := c.SearchLocations(context.Background(), dummyTerm, 1)
			return err
		},
	}
	// 上流の応答。echo は、URL（キー入り）を本文に書き戻す上流。
	cases := map[string]struct {
		status    int
		transport http.RoundTripper
		down      bool
		body      string // 空なら URL を書き戻す
		wantErr   bool
	}{
		"success":                 {status: http.StatusOK},
		"client error echoes url": {status: http.StatusUnauthorized, wantErr: true},
		"server error echoes url": {status: http.StatusInternalServerError, wantErr: true},
		"connection refused":      {down: true, wantErr: true},
		"error body echoes term":  {status: http.StatusBadRequest, body: "no such place: " + dummyTerm, wantErr: true},
		"transport error with url": {wantErr: true, transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return nil, errors.New("broken: " + r.URL.String())
		})},
	}

	for client, call := range calls {
		for name, tc := range cases {
			if client == "openweathermap" && tc.body != "" {
				continue // 検索語を送らないクライアント
			}
			t.Run(client+"/"+name, func(t *testing.T) {
				rec, logs := record(t)
				var gotQuery, gotTraceparent string
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					gotQuery, gotTraceparent = r.URL.RawQuery, r.Header.Get("Traceparent")
					w.WriteHeader(tc.status)
					if tc.status == http.StatusOK {
						_, _ = w.Write([]byte(`{"status":"OK","results":[]}`))
						return
					}
					body := tc.body
					if body == "" {
						body = "bad request: " + r.URL.String()
					}
					_, _ = w.Write([]byte(body))
				}))
				defer srv.Close()
				if tc.down {
					srv.Close()
				}

				err := call(srv.URL, &http.Client{Transport: tc.transport})
				if tc.wantErr {
					require.Error(t, err)
					slog.Error("API request failed", "error", err) // ハンドラと同じ出し方
					assert.NotContains(t, err.Error(), sentinel)
					assert.NotContains(t, err.Error(), "dummyplace")
				} else {
					require.NoError(t, err)
				}

				spans := rec.Ended()
				require.NotEmpty(t, spans)
				assert.NotContains(t, dump(spans), sentinel)
				assert.NotContains(t, logs.String(), sentinel)
				assert.NotContains(t, dump(spans), "dummyplace")
				assert.NotContains(t, logs.String(), "dummyplace")
				// 緯度経度は上流のエラー文に残す。
				if client == "openweathermap" && tc.body == "" && tc.status >= http.StatusBadRequest {
					assert.Contains(t, logs.String(), "lat=35")
				}
				if tc.status != 0 {
					assert.Contains(t, gotQuery, sentinel, "上流にはキーを送る")
					assert.Contains(t, gotTraceparent, spans[len(spans)-1].SpanContext().TraceID().String())
				}
			})
		}
	}
}

// 200 で返る Geocoding の error_message も、検索語を書き戻しうる。
func TestMapsClient_StatusErrorOmitsSearchTerm(t *testing.T) {
	body := `{"status":"INVALID_REQUEST","error_message":"bad address ` + dummyTerm + `","results":[]}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) }))
	defer srv.Close()

	_, err := newMapsClientWithHTTPClient(sentinel, srv.URL, srv.Client()).SearchLocations(context.Background(), dummyTerm, 1)

	require.ErrorContains(t, err, "INVALID_REQUEST")
	assert.NotContains(t, err.Error(), "dummyplace")
}
