package external

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/kazumadev619-dev/fishing-api/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// countingServer は body を 200 で返し、呼ばれた回数を数える。
func countingServer(t *testing.T, body []byte) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	calls := &atomic.Int32{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv, calls
}

// assertInvalidShape は 500 の側（UpstreamError ではない）であることを確かめる。
func assertInvalidShape(t *testing.T, err error) {
	t.Helper()
	require.ErrorIs(t, err, domain.ErrUpstreamInvalidShape)
	var ue *domain.UpstreamError
	assert.NotErrorAs(t, err, &ue, "502 の上流の失敗にしない")
}

// JSON として読めない応答は、時間がたてば直りうる故障なので 502。自動ではやり直さない。
func TestWeatherClient_JSONとして読めない応答は502(t *testing.T) {
	bodies := map[string]string{
		"空":           "",
		"HTML":        "<html><body>Bad Gateway</body></html>",
		"途中で切れた":      `{"wind":{"speed":1`,
		"余分な文字":       `{} x`,
		"先頭に BOM":     "\ufeff{}",
		"型が違って途中で切れる": `{"wind":{"speed":"1"}`,
	}
	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			srv, calls := countingServer(t, []byte(body))
			c := newWeatherClientWithHTTPClient("k", srv.URL, srv.Client())

			_, err := c.FetchCurrent(t.Context(), 35, 139, "metric")

			var ue *domain.UpstreamError
			require.ErrorAs(t, err, &ue)
			assert.Equal(t, domain.UpstreamServerError, ue.Kind)
			assert.Equal(t, 502, ue.StatusCode)
			assert.NotErrorIs(t, err, domain.ErrUpstreamInvalidShape)
			assert.Equal(t, int32(1), calls.Load())
		})
	}
}

// JSON だが型が違う応答は、待っても直らないので 500 の側。型を分ける所は共通なので、潮汐と地図も同じ。
func TestUpstreamClients_型が違う応答は500の側(t *testing.T) {
	weather := func(t *testing.T, srv *httptest.Server) error {
		_, err := newWeatherClientWithHTTPClient("k", srv.URL, srv.Client()).FetchCurrent(t.Context(), 35, 139, "metric")
		return err
	}
	tide := func(t *testing.T, srv *httptest.Server) error {
		_, err := newTideClientWithHTTPClient(srv.URL, srv.Client()).FetchTideData(t.Context(), "13", "2", "2026-11-27", "week")
		return err
	}
	search := func(t *testing.T, srv *httptest.Server) error {
		_, err := newMapsClientWithHTTPClient("k", srv.URL, srv.Client()).SearchLocations(t.Context(), "q", 1)
		return err
	}
	tests := []struct {
		name  string
		fetch func(*testing.T, *httptest.Server) error
		body  string
	}{
		{"天気: 本文が配列", weather, `[]`},
		{"天気: 本文が文字列", weather, `"x"`},
		{"天気: 数値が文字列", weather, `{"wind":{"speed":"5"}}`},
		{"天気: 配列がオブジェクト", weather, `{"weather":{}}`},
		{"天気: 整数に小数", weather, `{"main":{"humidity":64.5}}`},
		{"天気: 大きすぎる数値", weather, `{"main":{"temp":1e400}}`},
		{"潮汐: chart が配列", tide, `{"status":1,"tide":{"chart":[]}}`},
		{"潮汐: harbor_code が数字でない", tide, `{"status":1,"tide":{"port":{"harbor_code":"a"}}}`},
		{"地図: results がオブジェクト", search, `{"status":"OK","results":{}}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, calls := countingServer(t, []byte(tt.body))

			assertInvalidShape(t, tt.fetch(t, srv))
			assert.Equal(t, int32(1), calls.Load())
		})
	}
}
