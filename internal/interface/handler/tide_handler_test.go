package handler

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/kazumadev619-dev/fishing-api/internal/domain"
	"github.com/kazumadev619-dev/fishing-api/internal/domain/entity"
	"github.com/kazumadev619-dev/fishing-api/internal/usecase/score"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

type MockTideUsecase struct{ mock.Mock }

func (m *MockTideUsecase) GetTideData(ctx context.Context, prefCode, portCode, date, tideRange string) (*entity.TideData, bool, error) {
	args := m.Called(ctx, prefCode, portCode, date, tideRange)
	if args.Get(0) == nil {
		return nil, false, args.Error(2)
	}
	return args.Get(0).(*entity.TideData), args.Bool(1), args.Error(2)
}

// testNow は、日付を固定したテストで使う時刻（JST の 2026-11-27）。
func testNow() time.Time { return time.Date(2026, 11, 27, 6, 30, 0, 0, jst) }

func serveTide(m *MockTideUsecase, url string) *httptest.ResponseRecorder {
	return serveTideAt(m, testNow, url)
}

func serveTideAt(m *MockTideUsecase, now func() time.Time, url string) *httptest.ResponseRecorder {
	return serveTideContext(context.Background(), m, now, url)
}

func serveTideContext(ctx context.Context, m *MockTideUsecase, now func() time.Time, url string) *httptest.ResponseRecorder {
	gin.SetMode(gin.TestMode)
	th := NewTideHandler(m)
	th.now = now
	r := gin.New()
	RegisterOpenAPI(r, nil, th, nil, nil, nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(ctx, http.MethodGet, url, nil))
	return w
}

// 応答の JSON は Next の /api/conditions/tide と同じキー（data.port / data.tides[].daily / meta）。
func TestTideHandler_Get_ResponseShape(t *testing.T) {
	name := "満月"
	data := &entity.TideData{
		Port: entity.TidePort{PrefectureCode: "13", PortCode: "2", PortName: "芝浦"},
		Days: []entity.DailyTide{{
			Date:  "2026-11-27",
			Sun:   entity.SunInfo{AstroTwilight: []string{"04:58", "17:59"}, RegularTwilight: []string{"06:00", "16:57"}, Rise: "06:28", Midline: "11:29", Set: "16:29"},
			Moon:  entity.MoonInfo{Brightness: "90.9", Age: "17.8", Title: "中潮", Rise: "26日 17:46", Midline: "27日 01:34", Set: "27日 09:19", Name: &name},
			Tide:  []entity.TideEvent{{Time: "00:00", UnixMs: 1795705200000, CM: -13.6}},
			Flood: []entity.TideEvent{{Time: "07:26", UnixMs: 1795731960000, CM: 197.7}},
			Ebb:   []entity.TideEvent{{Time: "00:13", UnixMs: 1795705980000, CM: -14.2}},
		}},
		DataTime: time.Date(2026, 11, 27, 1, 2, 3, 4_000_000, time.UTC),
	}
	m := &MockTideUsecase{}
	m.On("GetTideData", mock.Anything, "13", "2", "2026-11-27", "day").Return(data, true, nil)

	w := serveTide(m, "/api/conditions/tide?prefectureCode=13&portCode=2&date=2026-11-27&range=day")

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "private, max-age=3600", w.Header().Get("Cache-Control"))
	body := w.Body.String()
	assert.Regexp(t, `"fetchedAt":"\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z"`, body)
	assert.JSONEq(t, `{
		"status": 200,
		"data": {
			"port": {"prefecture_code": "13", "port_code": "2", "port_name": "芝浦"},
			"tides": [{
				"date": "2026-11-27",
				"daily": {
					"sun": {"astro_twilight": ["04:58", "17:59"], "regular_twilight": ["06:00", "16:57"], "rise": "06:28", "midline": "11:29", "set": "16:29"},
					"moon": {"brightness": "90.9", "age": "17.8", "title": "中潮", "rise": "26日 17:46", "midline": "27日 01:34", "set": "27日 09:19", "name": "満月"},
					"tide": [{"time": "00:00", "unix": 1795705200000, "cm": -13.6}],
					"flood": [{"time": "07:26", "unix": 1795731960000, "cm": 197.7}],
					"edd": [{"time": "00:13", "unix": 1795705980000, "cm": -14.2}]
				}
			}],
			"dataTime": "2026-11-27T01:02:03.004Z"
		},
		"meta": {"fromCache": true, "fetchedAt": "IGNORED"}
	}`, replaceFetchedAt(body))
	m.AssertExpectations(t)
}

// 既定値：range は week、date は JST の今日。キャッシュに無ければ max-age=300。
func TestTideHandler_Get_Defaults(t *testing.T) {
	m := &MockTideUsecase{}
	m.On("GetTideData", mock.Anything, "13", "2", "2026-11-27", "week").Return(&entity.TideData{}, false, nil)

	w := serveTide(m, "/api/conditions/tide?prefectureCode=13&portCode=2")

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "private, max-age=300", w.Header().Get("Cache-Control"))
	assert.Contains(t, w.Body.String(), `"tides":[]`, "日が無くても null でなく空の配列")
	m.AssertExpectations(t)
}

func TestTideHandler_Get_Errors(t *testing.T) {
	tests := []struct {
		name       string
		url        string
		ucErr      error
		wantStatus int
		wantBody   string
	}{
		{
			"prefectureCode なし", "/api/conditions/tide?portCode=2", nil, 400,
			`{"error":"Missing required parameter: prefectureCode","status":400}`,
		},
		{
			"portCode なし", "/api/conditions/tide?prefectureCode=13", nil, 400,
			`{"error":"Missing required parameter: portCode","status":400}`,
		},
		{
			"prefectureCode の形が不正", "/api/conditions/tide?prefectureCode=abc&portCode=2", nil, 400,
			`{"error":"Invalid prefectureCode format","status":400}`,
		},
		{
			"portCode の形が不正", "/api/conditions/tide?prefectureCode=13&portCode=a-b", nil, 400,
			`{"error":"Invalid portCode format","status":400}`,
		},
		{
			"存在しない日付", "/api/conditions/tide?prefectureCode=13&portCode=2&date=2026-02-30", nil, 400,
			`{"error":"Invalid date. Use an existing date in YYYY-MM-DD format","status":400}`,
		},
		{
			"range が不正", "/api/conditions/tide?prefectureCode=13&portCode=2&range=year", nil, 400,
			`{"error":"Invalid range. Must be one of: day, week, month","status":400}`,
		},
		{
			"上流の失敗は 502", "/api/conditions/tide?prefectureCode=13&portCode=2&date=2026-11-27",
			domain.NewInvalidUpstreamResponse("status 0"), 502,
			`{"error":"サーバーで問題が発生しました。サポートに連絡してください。","code":"SERVER_ERROR","retryable":true}`,
		},
		{
			"上流のタイムアウトは 504", "/api/conditions/tide?prefectureCode=13&portCode=2&date=2026-11-27",
			&domain.UpstreamError{Kind: domain.UpstreamTimeout, Retryable: true}, 504,
			`{"error":"通信がタイムアウトしました。インターネット接続を確認して、もう一度お試しください。","code":"TIMEOUT","retryable":true}`,
		},
		{
			"想定外は 500", "/api/conditions/tide?prefectureCode=13&portCode=2&date=2026-11-27",
			errors.New("boom"), 500, `{"error":"Failed to fetch tide data","status":500}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := &MockTideUsecase{}
			if tt.ucErr != nil {
				m.On("GetTideData", mock.Anything, "13", "2", "2026-11-27", "week").Return(nil, false, tt.ucErr)
			}

			w := serveTide(m, tt.url)

			assert.Equal(t, tt.wantStatus, w.Code)
			assert.JSONEq(t, tt.wantBody, w.Body.String())
			m.AssertExpectations(t)
		})
	}
}

var fetchedAtRe = regexp.MustCompile(`"fetchedAt":"[^"]*"`)

// replaceFetchedAt は毎回変わる fetchedAt を比べられる固定値にする（形は別に確かめる）。
func replaceFetchedAt(body string) string {
	return fetchedAtRe.ReplaceAllString(body, `"fetchedAt":"IGNORED"`)
}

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
