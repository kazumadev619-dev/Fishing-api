package handler

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/kazumadev619-dev/fishing-api/internal/domain/entity"
	"github.com/kazumadev619-dev/fishing-api/internal/usecase/score"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// /api/conditions/tide と /api/scores は、同じ形の番号と日付だけを受け付ける。
// 期待値の正は FishingConditionsApp の src/app/api/tideParams.test.ts（PR #621）。

// paramsSpy は usecase の代わりに、ハンドラが渡した入力を覚える。
type paramsSpy struct {
	calls                 int
	pref, port, date, rng string
}

func (s *paramsSpy) GetTideData(_ context.Context, pref, port, date, rng string) (*entity.TideData, bool, error) {
	s.calls++
	s.pref, s.port, s.date, s.rng = pref, port, date, rng
	return &entity.TideData{}, false, nil
}

func (s *paramsSpy) GetScore(_ context.Context, q score.Query) (*score.Result, error) {
	s.calls++
	s.pref, s.port, s.date = q.PrefectureCode, q.PortCode, q.Date
	return sampleScore(), nil
}

var paramRoutes = []struct{ name, base string }{
	{"tide", "/api/conditions/tide?"},
	{"scores", "/api/scores?lat=35.6&lon=139.7&"},
}

func forEachParamRoute(t *testing.T, f func(t *testing.T, base string)) {
	t.Helper()
	for _, r := range paramRoutes {
		t.Run(r.name, func(t *testing.T) { f(t, r.base) })
	}
}

func serveParams(now func() time.Time, target string) (*httptest.ResponseRecorder, *paramsSpy) {
	gin.SetMode(gin.TestMode)
	spy := &paramsSpy{}
	th, sh := NewTideHandler(spy), NewScoreHandler(spy)
	th.now, sh.now = now, now
	r := gin.New()
	RegisterOpenAPI(r, nil, th, sh, nil, nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), http.MethodGet, target, nil))
	return w, spy
}

func clockAt(t *testing.T, rfc3339 string) func() time.Time {
	t.Helper()
	now, err := time.Parse(time.RFC3339Nano, rfc3339)
	require.NoError(t, err)
	return func() time.Time { return now }
}

// params は正しい番号に kv を上書きしたクエリを作る。
func params(kv ...string) string {
	q := url.Values{"prefectureCode": {"13"}, "portCode": {"2"}}
	for i := 0; i < len(kv); i += 2 {
		q.Set(kv[i], kv[i+1])
	}
	return q.Encode()
}

func requireRejected(t *testing.T, w *httptest.ResponseRecorder, spy *paramsSpy, want string) {
	t.Helper()
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	var body struct {
		Error string `json:"error"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, want, body.Error)
	assert.Zero(t, spy.calls, "usecase は呼ばない")
}

const noon = "2026-10-12T12:00:00+09:00"

func TestTideParams_Codes(t *testing.T) {
	tests := []struct {
		param, wantErr string
		ok, ng         []string
	}{
		{
			"prefectureCode", "Invalid prefectureCode format",
			[]string{"0", "1", "47", "99"},
			[]string{"02", "00", "013", "100", "1a", "-1", "+13", " 13", "13 ", "1.0", "１３", "13\n"},
		},
		{
			"portCode", "Invalid portCode format",
			[]string{"0", "88", "100", "9999"},
			[]string{"02", "00", "0002", "0123", "10000", "11111111111111111111", "2a", "abc", "-1", " 2", "2 ", "1e2", "２", "2\n"},
		},
	}
	forEachParamRoute(t, func(t *testing.T, base string) {
		for _, tt := range tests {
			for _, v := range tt.ok {
				t.Run(tt.param+"="+v, func(t *testing.T) {
					w, _ := serveParams(clockAt(t, noon), base+params(tt.param, v))
					assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
				})
			}
			for _, v := range tt.ng {
				t.Run(tt.param+"="+v, func(t *testing.T) {
					w, spy := serveParams(clockAt(t, noon), base+params(tt.param, v))
					requireRejected(t, w, spy, tt.wantErr)
				})
			}
		}
	})
}

// testdata/ports.csv は FishingConditionsApp の code.csv（efa8941）から、都道府県コードと港コードの2列だけを写したもの。
func TestTideParams_AllKnownPorts(t *testing.T) {
	f, err := os.Open("testdata/ports.csv")
	require.NoError(t, err)
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	require.NoError(t, err)
	ports := rows[1:]
	require.Len(t, ports, 736)

	forEachParamRoute(t, func(t *testing.T, base string) {
		for _, p := range ports {
			w, spy := serveParams(clockAt(t, noon), base+params("prefectureCode", p[0], "portCode", p[1]))
			require.Equal(t, http.StatusOK, w.Code, "%v: %s", p, w.Body.String())
			assert.Equal(t, p, []string{spy.pref, spy.port})
		}
	})
}

const (
	dateFormatErr = "Invalid date. Use an existing date in YYYY-MM-DD format"
	dateRangeErr  = "Invalid date. Must be from today to 7 days ahead (JST)"
)

func TestTideParams_DateRange(t *testing.T) {
	tests := []struct {
		name, now                          string
		yesterday, today, last, beyondLast string
	}{
		{"JST の 0:00:00（UTC は前日）", "2026-10-12T00:00:00+09:00", "2026-10-11", "2026-10-12", "2026-10-19", "2026-10-20"},
		{"JST の 0 時の 1ms 前", "2026-10-11T23:59:59.999+09:00", "2026-10-10", "2026-10-11", "2026-10-18", "2026-10-19"},
		{"JST の 8:59:59（UTC は前日）", "2026-10-12T08:59:59+09:00", "2026-10-11", "2026-10-12", "2026-10-19", "2026-10-20"},
		{"JST の 9:00:00（UTC も同じ日）", "2026-10-12T09:00:00+09:00", "2026-10-11", "2026-10-12", "2026-10-19", "2026-10-20"},
		{"JST の 23:59:59", "2026-10-12T23:59:59+09:00", "2026-10-11", "2026-10-12", "2026-10-19", "2026-10-20"},
		{"月末をまたぐ", "2026-10-28T03:00:00+09:00", "2026-10-27", "2026-10-28", "2026-11-04", "2026-11-05"},
		{"年末をまたぐ", "2026-12-28T03:00:00+09:00", "2026-12-27", "2026-12-28", "2027-01-04", "2027-01-05"},
		{"元日", "2027-01-01T00:00:00+09:00", "2026-12-31", "2027-01-01", "2027-01-08", "2027-01-09"},
		{"平年の2月末", "2026-02-25T00:00:00+09:00", "2026-02-24", "2026-02-25", "2026-03-04", "2026-03-05"},
		{"うるう年の2月末", "2028-02-25T00:00:00+09:00", "2028-02-24", "2028-02-25", "2028-03-03", "2028-03-04"},
	}
	forEachParamRoute(t, func(t *testing.T, base string) {
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				for _, date := range []string{tt.today, tt.last} {
					// サーバーのタイムゾーンによらず、UTC の時計でも同じになる
					now := clockAt(t, tt.now)().UTC()
					w, spy := serveParams(func() time.Time { return now }, base+params("date", date))
					require.Equal(t, http.StatusOK, w.Code, "%s: %s", date, w.Body.String())
					assert.Equal(t, date, spy.date)
				}
				for _, date := range []string{tt.yesterday, tt.beyondLast} {
					w, spy := serveParams(clockAt(t, tt.now), base+params("date", date))
					requireRejected(t, w, spy, dateRangeErr)
				}
				for _, omitted := range []string{params(), params("date", "")} {
					w, spy := serveParams(clockAt(t, tt.now), base+omitted)
					require.Equal(t, http.StatusOK, w.Code, w.Body.String())
					assert.Equal(t, tt.today, spy.date, "省略と空は今日")
				}
			})
		}
	})
}

// 時計は読むたびに進む。日付を補うときと範囲を確かめるときに読み直すと、0 時をまたいで昨日が 400 になる。
func TestTideParams_OmittedDateAcrossMidnight(t *testing.T) {
	forEachParamRoute(t, func(t *testing.T, base string) {
		now := clockAt(t, "2026-10-11T23:59:59.999+09:00")()
		reads := 0
		w, spy := serveParams(func() time.Time {
			reads++
			return now.Add(time.Duration(reads-1) * time.Millisecond)
		}, base+params())

		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.Equal(t, "2026-10-11", spy.date)
		assert.Equal(t, 1, reads)
	})
}

func TestTideParams_DateFormat(t *testing.T) {
	dates := []string{
		"2026-02-30", "2026-02-29", "2026-04-31", "2026-10-32", "2026-13-01", "2026-00-10",
		"2026-1-05", "2026-10-5", "2026/10/12", "2026-10-12T00:00:00Z", " 2026-10-12", "2026-10-12 ", "2026-10-12\n",
	}
	forEachParamRoute(t, func(t *testing.T, base string) {
		for _, date := range dates {
			t.Run(date, func(t *testing.T) {
				w, spy := serveParams(clockAt(t, noon), base+params("date", date))
				requireRejected(t, w, spy, dateFormatErr)
			})
		}
	})
}

// 同じパラメータが重なったら、先頭の値だけを確かめて使う。
func TestTideParams_DuplicatesUseFirst(t *testing.T) {
	tests := []struct{ param, ok, ng, wantErr string }{
		{"prefectureCode", "13", "02", "Invalid prefectureCode format"},
		{"portCode", "2", "02", "Invalid portCode format"},
		{"date", "2026-10-13", "2026-10-11", dateRangeErr},
	}
	forEachParamRoute(t, func(t *testing.T, base string) {
		for _, tt := range tests {
			t.Run(tt.param, func(t *testing.T) {
				w, spy := serveParams(clockAt(t, noon), base+params(tt.param, tt.ng)+"&"+tt.param+"="+tt.ok)
				requireRejected(t, w, spy, tt.wantErr)

				w, spy = serveParams(clockAt(t, noon), base+params(tt.param, tt.ok)+"&"+tt.param+"="+tt.ng)
				require.Equal(t, http.StatusOK, w.Code, w.Body.String())
				got := map[string]string{"prefectureCode": spy.pref, "portCode": spy.port, "date": spy.date}
				assert.Equal(t, tt.ok, got[tt.param])
			})
		}
	})
}

// 確かめる順: 番号の有無 → 都道府県の形 → 港の形 → 日付の形 → 日付の範囲 →（tide だけ）range。空の番号は、無いのと同じ。
func TestTideParams_ErrorOrder(t *testing.T) {
	tests := []struct{ name, query, wantTide, wantScores string }{
		{"都道府県が空", params("prefectureCode", "", "portCode", "02"), "Missing required parameter: prefectureCode", "Missing required parameters: prefectureCode, portCode"},
		{"港が空", params("prefectureCode", "02", "portCode", ""), "Missing required parameter: portCode", "Missing required parameters: prefectureCode, portCode"},
		{"都道府県の形が先", params("prefectureCode", "02", "portCode", "02", "date", "x"), "Invalid prefectureCode format", "Invalid prefectureCode format"},
		{"港の形が日付より先", params("portCode", "02", "date", "2026-10-11"), "Invalid portCode format", "Invalid portCode format"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w, spy := serveParams(clockAt(t, noon), paramRoutes[0].base+tt.query)
			requireRejected(t, w, spy, tt.wantTide)
			w, spy = serveParams(clockAt(t, noon), paramRoutes[1].base+tt.query)
			requireRejected(t, w, spy, tt.wantScores)
		})
	}

	t.Run("tide: 日付の範囲が range より先", func(t *testing.T) {
		for _, rng := range []string{"week", "month", "year"} {
			w, spy := serveParams(clockAt(t, noon), paramRoutes[0].base+params("date", "2026-10-11", "range", rng))
			requireRejected(t, w, spy, dateRangeErr)
		}
	})
	t.Run("scores: 座標が番号より先", func(t *testing.T) {
		w, spy := serveParams(clockAt(t, noon), "/api/scores?lat=999&lon=139&"+params("prefectureCode", "02"))
		requireRejected(t, w, spy, "lat must be between -90 and 90")
	})
	t.Run("scores: skipCache=true でも範囲を確かめる", func(t *testing.T) {
		w, spy := serveParams(clockAt(t, noon), paramRoutes[1].base+params("date", "2026-10-20", "skipCache", "true"))
		requireRejected(t, w, spy, dateRangeErr)
	})
}

// 絞るのは基準の日付だけ。range はそのまま渡し、応答に含まれる過去の日も落とさない。
func TestTideParams_RangeUnchanged(t *testing.T) {
	for _, tt := range []struct{ rng, want string }{{"", "week"}, {"day", "day"}, {"week", "week"}, {"month", "month"}} {
		t.Run(tt.want+"/"+tt.rng, func(t *testing.T) {
			m := &MockTideUsecase{}
			m.On("GetTideData", mock.Anything, "13", "2", "2026-10-12", tt.want).Return(&entity.TideData{
				Days: []entity.DailyTide{{Date: "2026-10-01"}, {Date: "2026-10-12"}, {Date: "2026-10-31"}},
			}, false, nil)

			w := serveTideAt(m, clockAt(t, noon), paramRoutes[0].base+params("date", "2026-10-12", "range", tt.rng))

			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			for _, day := range []string{"2026-10-01", "2026-10-12", "2026-10-31"} {
				assert.Contains(t, w.Body.String(), `"date":"`+day+`"`)
			}
			m.AssertExpectations(t)
		})
	}
}

type okWeather struct{}

func (okWeather) GetCurrent(context.Context, float64, float64, string) (*entity.WeatherData, bool, error) {
	return &entity.WeatherData{}, false, nil
}

// 日付・基準時刻・キャッシュの枠は、ハンドラが1回だけ読んだ時刻から決める。usecase まで通して確かめる。
func TestScoreParams_ScoreTimeUsesRequestClock(t *testing.T) {
	tests := []struct{ name, query, want string }{
		{"省略（今日）は、日付を補ったときの時刻", params(), "2026-10-11T14:59:59.999Z"},
		{"今日より後は JST 9:00", params("date", "2026-10-18"), "2026-10-18T00:00:00.000Z"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sh := NewScoreHandler(score.NewScoreUsecase(okWeather{}, &paramsSpy{}, noCache{}, time.Minute))
			sh.now = clockAt(t, "2026-10-11T23:59:59.999+09:00")
			gin.SetMode(gin.TestMode)
			r := gin.New()
			RegisterOpenAPI(r, nil, nil, sh, nil, nil)
			w := httptest.NewRecorder()

			r.ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), http.MethodGet, paramRoutes[1].base+tt.query, nil))

			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), `"calculatedAt":"`+tt.want+`"`)
		})
	}
}
