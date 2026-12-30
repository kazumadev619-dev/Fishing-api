package external

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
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
			assert.True(t, ue.Retryable)
			assert.NotErrorIs(t, err, domain.ErrUpstreamInvalidShape)
			assert.Equal(t, int32(1), calls.Load())
		})
	}
}

// エラーはログに出るので、直すのに要る項目の名前は入れ、応答の本文のほかの文字列は入れない。
func TestWeatherClient_型違いのエラーは項目の名前だけを出す(t *testing.T) {
	srv, _ := countingServer(t, []byte(`{"name":"body-text","wind":{"speed":"speed-text"}}`))

	_, err := newWeatherClientWithHTTPClient("k", srv.URL, srv.Client()).FetchCurrent(t.Context(), 35, 139, "metric")

	assert.ErrorContains(t, err, "wind.speed")
	assert.NotContains(t, err.Error(), "body-text")
	assert.NotContains(t, err.Error(), "speed-text")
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
	// 本物の例の1項目だけを差し替える。型の誤りを見落とすと 0 が入って成功するので、ほかの項目はそろえる。
	current := func(object, field string, v any) string {
		return string(owmCurrentWith(t, func(m map[string]any) { m[object].(map[string]any)[field] = v }))
	}
	harbor := func(v any) string {
		return string(tideWith(t, func(m map[string]any) { m["tide"].(map[string]any)["port"].(map[string]any)["harbor_code"] = v }))
	}
	tests := []struct {
		name  string
		fetch func(*testing.T, *httptest.Server) error
		body  string
	}{
		{"天気: 本文が配列", weather, `[]`},
		{"天気: 本文が文字列", weather, `"x"`},
		// #414 相当：風速・気圧が数でない応答は 0 にせず失敗にする。
		{"天気: speed が文字列", weather, current("wind", "speed", "5")},
		{"天気: speed が true", weather, current("wind", "speed", true)},
		{"天気: pressure が文字列", weather, current("main", "pressure", "1013")},
		{"天気: pressure が配列", weather, current("main", "pressure", []int{1013})},
		{"天気: 配列がオブジェクト", weather, `{"weather":{}}`},
		{"天気: 整数に小数", weather, `{"main":{"humidity":64.5}}`},
		{"天気: 大きすぎる数値", weather, `{"main":{"temp":1e400}}`},
		{"潮汐: chart が配列", tide, `{"status":1,"tide":{"chart":[]}}`},
		{"潮汐: harbor_code が数字でない", tide, `{"status":1,"tide":{"port":{"harbor_code":"a"}}}`},
		{"潮汐: harbor_code が abc", tide, harbor("abc")},
		{"潮汐: harbor_code が true", tide, harbor(true)},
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

// 必須の項目が無いことと null は同じ扱いで、0 や空文字にせず 500 の側にする。
func TestWeatherClient_必須の項目が欠けた応答は500の側(t *testing.T) {
	fields := []struct {
		name string   // エラーに入る項目の名前
		path []string // 応答の中の場所。"0" は配列の先頭
	}{
		{"wind.speed", []string{"wind", "speed"}},
		{"main.pressure", []string{"main", "pressure"}},
		{"main.temp", []string{"main", "temp"}},
		{"main.humidity", []string{"main", "humidity"}},
		{"weather", []string{"weather"}},
		{"weather[0].main", []string{"weather", "0", "main"}},
		{"weather[0].description", []string{"weather", "0", "description"}},
		{"sys.sunrise", []string{"sys", "sunrise"}},
		{"sys.sunset", []string{"sys", "sunset"}},
		{"clouds.all", []string{"clouds", "all"}},
		// 親が丸ごと欠けたとき
		{"wind.speed", []string{"wind"}},
		{"main.pressure", []string{"main"}},
		{"sys.sunrise", []string{"sys"}},
		{"clouds.all", []string{"clouds"}},
		{"weather[0].main", []string{"weather", "0"}},
	}
	for _, f := range fields {
		for _, mode := range []string{"無い", "null"} {
			t.Run(strings.Join(f.path, ".")+" が"+mode, func(t *testing.T) {
				body := owmCurrentWith(t, func(m map[string]any) { breakField(m, f.path, mode == "無い") })

				assertMissing(t, body, f.name)
			})
		}
	}
	t.Run("weather が空", func(t *testing.T) {
		assertMissing(t, owmCurrentWith(t, func(m map[string]any) { m["weather"] = []any{} }), "weather")
	})
	for _, body := range []string{`null`, `{}`} {
		t.Run("本文が "+body, func(t *testing.T) { assertMissing(t, []byte(body), "wind.speed") })
	}
}

// breakField は path の項目を消すか null にする。配列の要素そのものは、消す代わりに空のオブジェクトにする。
// path の書き間違いは、何も壊さずにテストが通らないように panic にする。
func breakField(m map[string]any, path []string, remove bool) {
	var cur any = m
	for i, k := range path {
		isLast := i == len(path)-1
		switch c := cur.(type) {
		case []any:
			n, err := strconv.Atoi(k)
			if err != nil {
				panic(fmt.Sprintf("breakField %v: %v", path, err))
			}
			cur = c[n]
			if isLast && remove {
				c[n] = map[string]any{}
			} else if isLast {
				c[n] = nil
			}
		case map[string]any:
			next, ok := c[k]
			if !ok {
				panic(fmt.Sprintf("breakField %v: %q が無い", path, k))
			}
			cur = next
			if isLast && remove {
				delete(c, k)
			} else if isLast {
				c[k] = nil
			}
		default:
			panic(fmt.Sprintf("breakField %v: %q の親がオブジェクトでも配列でもない", path, k))
		}
	}
}

func assertMissing(t *testing.T, body []byte, field string) {
	t.Helper()
	srv, calls := countingServer(t, body)

	w, err := newWeatherClientWithHTTPClient("k", srv.URL, srv.Client()).FetchCurrent(t.Context(), 35, 139, "metric")

	assert.Nil(t, w)
	assertInvalidShape(t, err)
	assert.ErrorContains(t, err, "missing "+field)
	assert.Equal(t, int32(1), calls.Load())
}

func TestWeatherClient_必須の項目が0でも成功(t *testing.T) {
	body := owmCurrentWith(t, func(m map[string]any) {
		m["wind"] = map[string]any{"speed": 0}
		m["main"] = map[string]any{"temp": 0, "pressure": 0, "humidity": 0}
		m["clouds"] = map[string]any{"all": 0}
		m["sys"] = map[string]any{"sunrise": 0, "sunset": 0}
		m["weather"] = []any{map[string]any{"main": "", "description": ""}}
	})
	srv, _ := countingServer(t, body)

	w, err := newWeatherClientWithHTTPClient("k", srv.URL, srv.Client()).FetchCurrent(t.Context(), 35, 139, "metric")

	require.NoError(t, err)
	assert.Zero(t, w.WindSpeed)
	assert.Zero(t, w.Temperature)
}

// 欠けてよい項目で、天気と点数を止めない。
func TestWeatherClient_任意の項目が無くても成功(t *testing.T) {
	paths := [][]string{
		{"visibility"},
		{"wind", "deg"},
		{"wind", "gust"},
		{"rain"},
		{"snow"},
		{"name"},
		{"sys", "country"},
		{"coord"},
		{"dt"},
		{"timezone"},
		{"main", "feels_like"},
		{"main", "temp_min"},
		{"main", "temp_max"},
		{"weather", "0", "id"},
		{"weather", "0", "icon"},
	}
	for _, path := range paths {
		for _, mode := range []string{"無い", "null"} {
			t.Run(strings.Join(path, ".")+" が"+mode, func(t *testing.T) {
				srv, _ := countingServer(t, owmCurrentWith(t, func(m map[string]any) {
					m["snow"] = map[string]any{"1h": 1.5} // testdata は雨の日で、雪が無い
					breakField(m, path, mode == "無い")
				}))

				w, err := newWeatherClientWithHTTPClient("k", srv.URL, srv.Client()).FetchCurrent(t.Context(), 35, 139, "metric")

				require.NoError(t, err)
				switch strings.Join(path, ".") {
				case "main.temp_min":
					assert.Equal(t, w.Temperature, w.TempMin)
				case "main.temp_max":
					assert.Equal(t, w.Temperature, w.TempMax)
				case "wind.deg":
					assert.Zero(t, w.WindDeg)
				case "visibility":
					assert.Zero(t, w.Visibility)
				}
			})
		}
	}
}

// 予報は list が配列であることだけを確かめる。
func TestWeatherClient_FetchForecast_形(t *testing.T) {
	fetch := func(t *testing.T, body string) (json.RawMessage, error) {
		srv, calls := countingServer(t, []byte(body))
		raw, err := newWeatherClientWithHTTPClient("k", srv.URL, srv.Client()).FetchForecast(t.Context(), 35, 139, "metric")
		assert.Equal(t, int32(1), calls.Load())
		return raw, err
	}
	for _, body := range []string{`null`, `{}`, `[]`, `"x"`, `{"list":null}`, `{"list":{}}`, `{"list":"a"}`, `{"list":[1],"list":{}}`, `{"list":{},"list":[1]}`} {
		t.Run(body, func(t *testing.T) {
			raw, err := fetch(t, body)

			assert.Nil(t, raw)
			assertInvalidShape(t, err)
		})
	}
	for _, body := range []string{`{"list":[]}`, `{"cod":"200","list":[null,1,{"x":"y"}],"z":1.5}`} {
		t.Run("通す "+body, func(t *testing.T) {
			raw, err := fetch(t, body)

			require.NoError(t, err)
			assert.Equal(t, body, string(raw))
		})
	}
	t.Run("読めない", func(t *testing.T) {
		_, err := fetch(t, `{"list":[`)

		var ue *domain.UpstreamError
		require.ErrorAs(t, err, &ue)
		assert.Equal(t, 502, ue.StatusCode)
	})
}
