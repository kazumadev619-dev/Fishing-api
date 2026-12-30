package external

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/kazumadev619-dev/fishing-api/internal/domain"
	"github.com/kazumadev619-dev/fishing-api/internal/domain/entity"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const lastDay = "2026-12-03" // testdata の7日分の最後

// tideWith は本物の応答の一部だけを差し替える。
func tideWith(t *testing.T, mutate func(m map[string]any)) []byte {
	t.Helper()
	body, err := os.ReadFile("testdata/tide736_week.json")
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, json.Unmarshal(body, &m))
	mutate(m)
	out, err := json.Marshal(m)
	require.NoError(t, err)
	return out
}

func fetchTide(t *testing.T, body []byte) (*entity.TideData, error) {
	t.Helper()
	srv, calls := countingServer(t, body)
	data, err := newTideClientWithHTTPClient(srv.URL, srv.Client()).FetchTideData(t.Context(), "13", "2", "2026-11-27", "week")
	assert.Equal(t, int32(1), calls.Load())
	return data, err
}

func assertMissingTide(t *testing.T, body []byte, field string) {
	t.Helper()
	data, err := fetchTide(t, body)

	assert.Nil(t, data)
	assertInvalidShape(t, err)
	assert.ErrorContains(t, err, "missing "+field)
	assert.NotErrorIs(t, err, domain.ErrUnknownPort)
}

func dayPath(day string, rest ...string) []string {
	return append([]string{"tide", "chart", day}, rest...)
}

func TestTideClient_必須の項目が欠けた応答は500の側(t *testing.T) {
	fields := []struct {
		name string
		path []string
	}{
		{"status", []string{"status"}},
		{"tide.port.harbor_code", []string{"tide", "port", "harbor_code"}},
		{"tide.chart", []string{"tide", "chart"}},
		{"tide.chart.moon.title", dayPath(lastDay, "moon", "title")},
		{"tide.chart.moon.age", dayPath(lastDay, "moon", "age")},
		{"tide.chart.moon.title", dayPath(lastDay, "moon")},
		{"tide.chart.flood", dayPath(lastDay, "flood")},
		{"tide.chart.edd", dayPath(lastDay, "edd")},
		{"tide.chart.flood.time", dayPath(lastDay, "flood", "1", "time")},
		{"tide.chart.flood.cm", dayPath(lastDay, "flood", "1", "cm")},
		{"tide.chart.edd.time", dayPath(lastDay, "edd", "1", "time")},
		{"tide.chart.edd.cm", dayPath(lastDay, "edd", "1", "cm")},
		{"tide.chart.tide.time", dayPath(lastDay, "tide", "1", "time")},
		{"tide.chart.tide.cm", dayPath(lastDay, "tide", "1", "cm")},
		{"tide.chart.flood.time", dayPath(lastDay, "flood", "1")},
		// 最初の日だけ、最初の要素だけが壊れた場合
		{"tide.chart.moon.title", dayPath("2026-11-27", "moon", "title")},
		{"tide.chart.flood.time", dayPath(lastDay, "flood", "0", "time")},
		{"tide.chart.tide.cm", dayPath(lastDay, "tide", "0", "cm")},
	}
	for _, f := range fields {
		for _, mode := range []string{"無い", "null"} {
			if f.name == "tide.port.harbor_code" && mode == "null" {
				continue // null は存在しない港（判定の順のテスト）
			}
			t.Run(strings.Join(f.path, ".")+" が"+mode, func(t *testing.T) {
				assertMissingTide(t, tideWith(t, func(m map[string]any) { breakField(m, f.path, mode == "無い") }), f.name)
			})
		}
	}
	t.Run("日が null", func(t *testing.T) {
		assertMissingTide(t, tideWith(t, func(m map[string]any) { breakField(m, dayPath(lastDay), false) }), "tide.chart.moon.title")
	})
	t.Run("chart が0日", func(t *testing.T) {
		body := tideWith(t, func(m map[string]any) { m["tide"].(map[string]any)["chart"] = map[string]any{} })
		assertMissingTide(t, body, "tide.chart")
	})
	// 港の番号のキーごと無いのは、存在しない港ではなく形の違い。
	for _, path := range [][]string{{"tide"}, {"tide", "port"}} {
		for _, mode := range []string{"無い", "null"} {
			t.Run(strings.Join(path, ".")+" が"+mode, func(t *testing.T) {
				assertMissingTide(t, tideWith(t, func(m map[string]any) { breakField(m, path, mode == "無い") }), "tide.port.harbor_code")
			})
		}
	}
	for _, body := range []string{`null`, `{}`} {
		t.Run("本文が "+body, func(t *testing.T) { assertMissingTide(t, []byte(body), "status") })
	}
}

// 存在しない港の応答の実測（2026-12-05、rg=day）: status 1、chart は1日分、港の項目は全部 null、満潮と干潮は空、潮位は 0。
func unknownPort(m map[string]any) {
	tide := m["tide"].(map[string]any)
	port := tide["port"].(map[string]any)
	for k := range port {
		port[k] = nil
	}
	day := tide["chart"].(map[string]any)["2026-11-27"].(map[string]any)
	day["flood"], day["edd"] = []any{}, []any{}
	day["tide"] = []any{map[string]any{"time": "00:00", "cm": 0}}
	tide["chart"] = map[string]any{"2026-11-27": day}
}

func TestTideClient_判定の順(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(m map[string]any)
		want   error // nil は 502 の上流の失敗
	}{
		{"存在しない港", unknownPort, domain.ErrUnknownPort},
		{"港の番号だけ null", func(m map[string]any) { breakField(m, []string{"tide", "port", "harbor_code"}, false) }, domain.ErrUnknownPort},
		{"存在しない港で月齢なども無い", func(m map[string]any) {
			unknownPort(m)
			for _, k := range []string{"moon", "flood", "edd"} {
				breakField(m, dayPath("2026-11-27", k), true)
			}
		}, domain.ErrUnknownPort},
		{"存在しない港で chart も無い", func(m map[string]any) {
			unknownPort(m)
			breakField(m, []string{"tide", "chart"}, true)
		}, domain.ErrUnknownPort},
		{"status が無ければ港より先に形の違い", func(m map[string]any) {
			unknownPort(m)
			delete(m, "status")
		}, domain.ErrUpstreamInvalidShape},
		{"status が 2 なら上流の失敗", func(m map[string]any) { m["status"] = 2 }, nil},
		{"status が 0 なら港より先に上流の失敗", func(m map[string]any) {
			unknownPort(m)
			m["status"] = 0
		}, nil},
		{"status が 0 で港の番号のキーも無い", func(m map[string]any) {
			delete(m, "tide")
			m["status"] = 0
		}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data, err := fetchTide(t, tideWith(t, tt.mutate))

			assert.Nil(t, data)
			var ue *domain.UpstreamError
			if tt.want == nil {
				require.ErrorAs(t, err, &ue)
				assert.Equal(t, 502, ue.StatusCode)
				return
			}
			require.ErrorIs(t, err, tt.want)
			assert.NotErrorAs(t, err, &ue)
		})
	}
}

func TestTideClient_本物の0と空の一覧は通す(t *testing.T) {
	body := tideWith(t, func(m map[string]any) {
		day := m["tide"].(map[string]any)["chart"].(map[string]any)["2026-11-27"].(map[string]any)
		day["flood"] = []any{map[string]any{"time": "", "cm": 0}}
		day["tide"] = []any{map[string]any{"time": "", "cm": 0}}
		day["edd"] = []any{}
		day["moon"] = map[string]any{"title": "", "age": ""}
	})

	data, err := fetchTide(t, body)

	require.NoError(t, err)
	assert.Equal(t, []entity.TideEvent{{}}, data.Days[0].Flood)
	assert.Equal(t, []entity.TideEvent{{}}, data.Days[0].Tide)
	assert.Empty(t, data.Days[0].Ebb)
}

// 満潮の無い日もそのまま通す。
func TestTideClient_空のfloodは通す(t *testing.T) {
	data, err := fetchTide(t, tideWith(t, func(m map[string]any) {
		m["tide"].(map[string]any)["chart"].(map[string]any)["2026-11-27"].(map[string]any)["flood"] = []any{}
	}))

	require.NoError(t, err)
	assert.Empty(t, data.Days[0].Flood)
}

func TestTideClient_任意の項目が無くても成功(t *testing.T) {
	paths := [][]string{
		{"message"},
		{"tide", "port", "prefecture_code"},
		{"tide", "port", "harbor_namej"},
		dayPath(lastDay, "sun"),
		dayPath(lastDay, "moon", "name"),
		dayPath(lastDay, "moon", "brightness"),
		dayPath(lastDay, "tide"),
		dayPath(lastDay, "flood", "0", "unix"),
	}
	for _, path := range paths {
		for _, mode := range []string{"無い", "null"} {
			t.Run(strings.Join(path, ".")+" が"+mode, func(t *testing.T) {
				data, err := fetchTide(t, tideWith(t, func(m map[string]any) { breakField(m, path, mode == "無い") }))

				require.NoError(t, err)
				assert.Len(t, data.Days, 7)
			})
		}
	}
}

// geocodeWith は2件の検索結果の一部だけを差し替える。
func geocodeWith(t *testing.T, mutate func(m map[string]any)) string {
	t.Helper()
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(geocodeOKBody), &m))
	mutate(m)
	out, err := json.Marshal(m)
	require.NoError(t, err)
	return string(out)
}

func searchMaps(t *testing.T, body string, limit int) ([]*entity.LocationSearchResult, error) {
	t.Helper()
	srv, calls := countingServer(t, []byte(body))
	results, err := newMapsClientWithHTTPClient("k", srv.URL, srv.Client()).SearchLocations(t.Context(), "q", limit)
	assert.Equal(t, int32(1), calls.Load())
	return results, err
}

func TestMapsClient_必須の項目が欠けた応答は500の側(t *testing.T) {
	fields := []struct {
		name string
		path []string
	}{
		{"status", []string{"status"}},
		{"results", []string{"results"}},
		{"results.place_id", []string{"results", "1", "place_id"}},
		{"results.formatted_address", []string{"results", "1", "formatted_address"}},
		{"results.geometry.location.lat", []string{"results", "1", "geometry", "location", "lat"}},
		{"results.geometry.location.lng", []string{"results", "1", "geometry", "location", "lng"}},
		{"results.geometry.location.lat", []string{"results", "1", "geometry", "location"}},
		{"results.geometry.location.lat", []string{"results", "1", "geometry"}},
		{"results.place_id", []string{"results", "1"}},
		{"results.place_id", []string{"results", "0", "place_id"}},
	}
	for _, f := range fields {
		for _, mode := range []string{"無い", "null"} {
			t.Run(strings.Join(f.path, ".")+" が"+mode, func(t *testing.T) {
				results, err := searchMaps(t, geocodeWith(t, func(m map[string]any) { breakField(m, f.path, mode == "無い") }), 10)

				assert.Nil(t, results)
				assertInvalidShape(t, err)
				assert.ErrorContains(t, err, "missing "+f.name)
			})
		}
	}
}

// limit ちょうどの件まで確かめる。
func TestMapsClient_返す最後の件が欠けた応答は500の側(t *testing.T) {
	_, err := searchMaps(t, geocodeWith(t, func(m map[string]any) {
		breakField(m, []string{"results", "1", "place_id"}, true)
	}), 2)

	assertInvalidShape(t, err)
}

func TestMapsClient_ZERO_RESULTSでも返す件が欠けた応答は500の側(t *testing.T) {
	_, err := searchMaps(t, geocodeWith(t, func(m map[string]any) {
		m["status"] = "ZERO_RESULTS"
		breakField(m, []string{"results", "1", "place_id"}, true)
	}), 2)

	assertInvalidShape(t, err)
}

func TestMapsClient_通す応答(t *testing.T) {
	tests := []struct {
		name  string
		body  string
		limit int
		count int
	}{
		{"ZERO_RESULTS で results が無い", `{"status":"ZERO_RESULTS"}`, 10, 0},
		{"OK で results が空", `{"status":"OK","results":[]}`, 10, 0},
		{
			"緯度と経度が 0、任意の項目が無い",
			`{"status":"OK","results":[{"place_id":"","formatted_address":"","geometry":{"location":{"lat":0,"lng":0}}}]}`, 10, 1,
		},
		{"返さない件より後は確かめない", geocodeWith(t, func(m map[string]any) {
			breakField(m, []string{"results", "1", "place_id"}, true)
		}), 1, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			results, err := searchMaps(t, tt.body, tt.limit)

			require.NoError(t, err)
			assert.Len(t, results, tt.count)
		})
	}
}
