package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers/legacy"
	"github.com/gin-gonic/gin"
	"github.com/kazumadev619-dev/fishing-api/internal/domain"
	"github.com/kazumadev619-dev/fishing-api/internal/domain/entity"
	"github.com/kazumadev619-dev/fishing-api/internal/interface/middleware"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// TestOpenAPI_ResponseConformance は api/openapi.yaml の仕様と実際の HTTP 応答（ステータス・ヘッダー・本文）を照合する。
func TestOpenAPI_ResponseConformance(t *testing.T) {
	ctx := context.Background()
	specPath := filepath.Join("..", "..", "..", "api", "openapi.yaml")

	loader := openapi3.NewLoader()
	doc, err := loader.LoadFromFile(specPath)
	require.NoError(t, err)
	require.NoError(t, doc.Validate(ctx))

	specRouter, err := legacy.NewRouter(doc)
	require.NoError(t, err)

	validate := func(t *testing.T, req *http.Request, w *httptest.ResponseRecorder, wantStatus int) {
		t.Helper()
		require.Equal(t, wantStatus, w.Code, "body: %s", w.Body.String())

		route, pathParams, err := specRouter.FindRoute(req)
		require.NoError(t, err)

		reqInput := &openapi3filter.RequestValidationInput{
			Request:    req,
			PathParams: pathParams,
			Route:      route,
		}
		respInput := &openapi3filter.ResponseValidationInput{
			RequestValidationInput: reqInput,
			Status:                 w.Code,
			Header:                 w.Header(),
			Options: &openapi3filter.Options{
				IncludeResponseStatus: true,
			},
		}
		respInput.SetBodyBytes(w.Body.Bytes())

		assert.NoError(t, openapi3filter.ValidateResponse(ctx, respInput), "body: %s", w.Body.String())
	}

	gust, rain := 1.18, 3.16
	sampleWeather := &entity.WeatherData{
		Lat: 35.68, Lon: 139.69, CityName: "Tokyo", Country: "JP",
		Temperature: 20.5, FeelsLike: 20.0, TempMin: 18.0, TempMax: 22.0,
		Humidity: 60, Pressure: 1013, WindSpeed: 3.2, WindDeg: 180, WindGust: &gust,
		Cloudiness: 20, Visibility: 10000,
		Condition: entity.WeatherCondition{ID: 801, Main: "Clouds", Description: "few clouds", Icon: "02d"},
		Rain:      &rain,
		Sunrise:   time.Unix(1700000000, 0), Sunset: time.Unix(1700040000, 0), DateTime: time.Unix(1700020000, 0),
		Timezone: 32400,
	}

	moonName := "満月"
	sampleTide := &entity.TideData{
		Port: entity.TidePort{PrefectureCode: "13", PortCode: "2", PortName: "芝浦"},
		Days: []entity.DailyTide{{
			Date:  "2026-11-27",
			Sun:   entity.SunInfo{AstroTwilight: []string{"04:58", "17:59"}, RegularTwilight: []string{"06:00", "16:57"}, Rise: "06:28", Midline: "11:29", Set: "16:29"},
			Moon:  entity.MoonInfo{Brightness: "90.9", Age: "17.8", Title: "中潮", Rise: "26日 17:46", Midline: "27日 01:34", Set: "27日 09:19", Name: &moonName},
			Tide:  []entity.TideEvent{{Time: "00:00", UnixMs: 1795705200000, CM: -13.6}},
			Flood: []entity.TideEvent{{Time: "07:26", UnixMs: 1795731960000, CM: 197.7}},
			Ebb:   []entity.TideEvent{{Time: "00:13", UnixMs: 1795705980000, CM: -14.2}},
		}},
		DataTime: time.Date(2026, 11, 27, 1, 2, 3, 4_000_000, time.UTC),
	}

	sampleTideNullMoon := &entity.TideData{
		Port: entity.TidePort{PrefectureCode: "13", PortCode: "2", PortName: "芝浦"},
		Days: []entity.DailyTide{{
			Date:  "2026-11-28",
			Sun:   entity.SunInfo{AstroTwilight: []string{}, RegularTwilight: []string{}, Rise: "06:29", Midline: "11:29", Set: "16:29"},
			Moon:  entity.MoonInfo{Brightness: "80.0", Age: "18.8", Title: "中潮", Rise: "27日 18:46", Midline: "28日 02:34", Set: "28日 10:19", Name: nil},
			Tide:  []entity.TideEvent{},
			Flood: []entity.TideEvent{},
			Ebb:   []entity.TideEvent{},
		}},
		DataTime: time.Date(2026, 11, 28, 1, 2, 3, 4_000_000, time.UTC),
	}

	tests := []struct {
		name         string
		url          string
		setupWeather func(m *MockWeatherUsecase)
		setupTide    func(m *MockTideUsecase)
		setupScore   func(m *MockScoreUsecase)
		ports        stubPortLister
		search       stubSearcher
		wantStatus   int
		noToken      bool // 内部トークンのミドルウェアを通し、ヘッダー無しで呼ぶ
	}{
		{
			name:       "ports 200（null の項目あり）",
			url:        "/api/ports?prefecture_code=13",
			ports:      stubPortLister{ports: []*entity.Port{{Name: "芝浦", PrefectureCode: "13", PortCode: "2"}}},
			wantStatus: http.StatusOK,
		},
		{name: "search 200", url: "/api/locations/search?q=ab", wantStatus: http.StatusOK},
		{name: "search 400（q が無い）", url: "/api/locations/search", wantStatus: http.StatusBadRequest},
		{name: "search 401", url: "/api/locations/search?q=ab", noToken: true, wantStatus: http.StatusUnauthorized},
		{
			name: "search 503（上流の回数の上限）", url: "/api/locations/search?q=ab", wantStatus: http.StatusServiceUnavailable,
			search: stubSearcher{err: &domain.UpstreamError{Kind: domain.UpstreamRateLimited, StatusCode: 429}},
		},
		{name: "ports 401", url: "/api/ports", noToken: true, wantStatus: http.StatusUnauthorized},
		{name: "ports 500", url: "/api/ports", ports: stubPortLister{err: errors.New("boom")}, wantStatus: http.StatusInternalServerError},
		{name: "ports 503", url: "/api/ports", ports: stubPortLister{err: domain.ErrDBUnavailable}, wantStatus: http.StatusServiceUnavailable},
		{
			name:       "weather 401",
			url:        "/api/weather?lat=35.68&lon=139.69",
			noToken:    true,
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "scores 401",
			url:        "/api/scores?lat=35.68&lon=139.69&prefectureCode=13&portCode=2",
			noToken:    true,
			wantStatus: http.StatusUnauthorized,
		},
		{
			name: "scores 200",
			url:  "/api/scores?lat=35.68&lon=139.69&prefectureCode=13&portCode=2&date=2026-11-27",
			setupScore: func(m *MockScoreUsecase) {
				m.On("GetScore", mock.Anything, mock.Anything).Return(sampleScore(), nil)
			},
			wantStatus: http.StatusOK,
		},
		{
			name: "scores 200 (skipCache)",
			url:  "/api/scores?lat=35.68&lon=139.69&prefectureCode=13&portCode=2&date=2026-11-27&skipCache=true",
			setupScore: func(m *MockScoreUsecase) {
				m.On("GetScore", mock.Anything, mock.Anything).Return(sampleScore(), nil)
			},
			wantStatus: http.StatusOK,
		},
		{
			name:       "scores 400 (range error)",
			url:        "/api/scores?lat=999&lon=139.69&prefectureCode=13&portCode=2",
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "scores 400 (wrapper missing param)",
			url:        "/api/scores?lat=35.68&lon=139.69&portCode=2",
			wantStatus: http.StatusBadRequest,
		},
		{
			name: "scores 500",
			url:  "/api/scores?lat=35.68&lon=139.69&prefectureCode=13&portCode=2&date=2026-11-27",
			setupScore: func(m *MockScoreUsecase) {
				m.On("GetScore", mock.Anything, mock.Anything).Return(nil, errors.New("boom"))
			},
			wantStatus: http.StatusInternalServerError,
		},
		{
			name: "scores 502",
			url:  "/api/scores?lat=35.68&lon=139.69&prefectureCode=13&portCode=2&date=2026-11-27",
			setupScore: func(m *MockScoreUsecase) {
				m.On("GetScore", mock.Anything, mock.Anything).
					Return(nil, &domain.UpstreamError{Kind: domain.UpstreamServerError, StatusCode: 503, Retryable: true})
			},
			wantStatus: http.StatusBadGateway,
		},
		{
			name: "scores 503 (DB_UNAVAILABLE)",
			url:  "/api/scores?lat=35.68&lon=139.69&prefectureCode=13&portCode=2&date=2026-11-27",
			setupScore: func(m *MockScoreUsecase) {
				m.On("GetScore", mock.Anything, mock.Anything).Return(nil, domain.ErrDBUnavailable)
			},
			wantStatus: http.StatusServiceUnavailable,
		},
		{
			name: "scores 504",
			url:  "/api/scores?lat=35.68&lon=139.69&prefectureCode=13&portCode=2&date=2026-11-27",
			setupScore: func(m *MockScoreUsecase) {
				m.On("GetScore", mock.Anything, mock.Anything).
					Return(nil, &domain.UpstreamError{Kind: domain.UpstreamTimeout, Retryable: true})
			},
			wantStatus: http.StatusGatewayTimeout,
		},
		{
			name:       "tide 401",
			url:        "/api/conditions/tide?prefectureCode=13&portCode=2",
			noToken:    true,
			wantStatus: http.StatusUnauthorized,
		},
		{
			name: "weather current 200",
			url:  "/api/weather?lat=35.68&lon=139.69",
			setupWeather: func(m *MockWeatherUsecase) {
				m.On("GetCurrent", mock.Anything, 35.68, 139.69, "metric").Return(sampleWeather, false, nil)
			},
			wantStatus: http.StatusOK,
		},
		{
			name: "weather forecast 200",
			url:  "/api/weather?lat=35.68&lon=139.69&type=forecast",
			setupWeather: func(m *MockWeatherUsecase) {
				m.On("GetForecast", mock.Anything, 35.68, 139.69, "metric").
					Return(json.RawMessage(`{"cod":"200","cnt":1,"list":[{"dt":1700020000}]}`), true, nil)
			},
			wantStatus: http.StatusOK,
		},
		{
			name:       "weather 400 (range error)",
			url:        "/api/weather?lat=999&lon=139.69",
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "weather 400 (wrapper parse error)",
			url:        "/api/weather?lat=abc&lon=139.69",
			wantStatus: http.StatusBadRequest,
		},
		{
			name: "weather 500",
			url:  "/api/weather?lat=35.68&lon=139.69",
			setupWeather: func(m *MockWeatherUsecase) {
				m.On("GetCurrent", mock.Anything, 35.68, 139.69, "metric").Return(nil, false, errors.New("boom"))
			},
			wantStatus: http.StatusInternalServerError,
		},
		{
			name: "weather 500 (CLIENT_ERROR)",
			url:  "/api/weather?lat=35.68&lon=139.69",
			setupWeather: func(m *MockWeatherUsecase) {
				m.On("GetCurrent", mock.Anything, 35.68, 139.69, "metric").
					Return(nil, false, &domain.UpstreamError{Kind: domain.UpstreamClientError, StatusCode: 401})
			},
			wantStatus: http.StatusInternalServerError,
		},
		{
			name: "weather 502",
			url:  "/api/weather?lat=35.68&lon=139.69",
			setupWeather: func(m *MockWeatherUsecase) {
				m.On("GetCurrent", mock.Anything, 35.68, 139.69, "metric").
					Return(nil, false, &domain.UpstreamError{Kind: domain.UpstreamServerError, StatusCode: 503, Retryable: true})
			},
			wantStatus: http.StatusBadGateway,
		},
		{
			name: "weather 503 (DB_UNAVAILABLE)",
			url:  "/api/weather?lat=35.68&lon=139.69",
			setupWeather: func(m *MockWeatherUsecase) {
				m.On("GetCurrent", mock.Anything, 35.68, 139.69, "metric").Return(nil, false, domain.ErrDBUnavailable)
			},
			wantStatus: http.StatusServiceUnavailable,
		},
		{
			name: "weather 503 (RATE_LIMITED)",
			url:  "/api/weather?lat=35.68&lon=139.69",
			setupWeather: func(m *MockWeatherUsecase) {
				m.On("GetCurrent", mock.Anything, 35.68, 139.69, "metric").
					Return(nil, false, &domain.UpstreamError{Kind: domain.UpstreamRateLimited, StatusCode: 429})
			},
			wantStatus: http.StatusServiceUnavailable,
		},
		{
			name: "weather 504",
			url:  "/api/weather?lat=35.68&lon=139.69",
			setupWeather: func(m *MockWeatherUsecase) {
				m.On("GetCurrent", mock.Anything, 35.68, 139.69, "metric").
					Return(nil, false, &domain.UpstreamError{Kind: domain.UpstreamTimeout, Retryable: true})
			},
			wantStatus: http.StatusGatewayTimeout,
		},
		{
			name: "tide 200 (cached)",
			url:  "/api/conditions/tide?prefectureCode=13&portCode=2&date=2026-11-27&range=day",
			setupTide: func(m *MockTideUsecase) {
				m.On("GetTideData", mock.Anything, "13", "2", "2026-11-27", "day").Return(sampleTide, true, nil)
			},
			wantStatus: http.StatusOK,
		},
		{
			name: "tide 200 (fresh, moon name null)",
			url:  "/api/conditions/tide?prefectureCode=13&portCode=2&date=2026-11-28&range=week",
			setupTide: func(m *MockTideUsecase) {
				m.On("GetTideData", mock.Anything, "13", "2", "2026-11-28", "week").Return(sampleTideNullMoon, false, nil)
			},
			wantStatus: http.StatusOK,
		},
		{
			name:       "tide 400 (wrapper missing param)",
			url:        "/api/conditions/tide?portCode=2",
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "tide 400 (invalid date)",
			url:        "/api/conditions/tide?prefectureCode=13&portCode=2&date=2026-02-30",
			wantStatus: http.StatusBadRequest,
		},
		{
			name: "tide 422",
			url:  "/api/conditions/tide?prefectureCode=13&portCode=2&date=2026-11-27",
			setupTide: func(m *MockTideUsecase) {
				m.On("GetTideData", mock.Anything, "13", "2", "2026-11-27", "week").Return(nil, false, domain.ErrUnknownPort)
			},
			wantStatus: http.StatusUnprocessableEntity,
		},
		{
			name: "scores 422",
			url:  scoresURL,
			setupScore: func(m *MockScoreUsecase) {
				m.On("GetScore", mock.Anything, mock.Anything).Return(nil, domain.ErrUnknownPort)
			},
			wantStatus: http.StatusUnprocessableEntity,
		},
		{
			name: "tide 500",
			url:  "/api/conditions/tide?prefectureCode=13&portCode=2&date=2026-11-27",
			setupTide: func(m *MockTideUsecase) {
				m.On("GetTideData", mock.Anything, "13", "2", "2026-11-27", "week").Return(nil, false, errors.New("boom"))
			},
			wantStatus: http.StatusInternalServerError,
		},
		{
			name: "tide 502",
			url:  "/api/conditions/tide?prefectureCode=13&portCode=2&date=2026-11-27",
			setupTide: func(m *MockTideUsecase) {
				m.On("GetTideData", mock.Anything, "13", "2", "2026-11-27", "week").
					Return(nil, false, &domain.UpstreamError{Kind: domain.UpstreamServerError, StatusCode: 503, Retryable: true})
			},
			wantStatus: http.StatusBadGateway,
		},
		{
			name: "tide 503",
			url:  "/api/conditions/tide?prefectureCode=13&portCode=2&date=2026-11-27",
			setupTide: func(m *MockTideUsecase) {
				m.On("GetTideData", mock.Anything, "13", "2", "2026-11-27", "week").Return(nil, false, domain.ErrDBUnavailable)
			},
			wantStatus: http.StatusServiceUnavailable,
		},
		{
			name: "tide 504",
			url:  "/api/conditions/tide?prefectureCode=13&portCode=2&date=2026-11-27",
			setupTide: func(m *MockTideUsecase) {
				m.On("GetTideData", mock.Anything, "13", "2", "2026-11-27", "week").
					Return(nil, false, &domain.UpstreamError{Kind: domain.UpstreamTimeout, Retryable: true})
			},
			wantStatus: http.StatusGatewayTimeout,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			mw := &MockWeatherUsecase{}
			mt := &MockTideUsecase{}
			ms := &MockScoreUsecase{}
			if tt.setupScore != nil {
				tt.setupScore(ms)
			}
			if tt.setupWeather != nil {
				tt.setupWeather(mw)
			}
			if tt.setupTide != nil {
				tt.setupTide(mt)
			}

			th, sh := NewTideHandler(mt), NewScoreHandler(ms)
			th.now, sh.now = testNow, testNow
			r := gin.New()
			var routes gin.IRouter = r
			if tt.noToken {
				routes = r.Group("", middleware.InternalToken("test-internal-token-secret-32byte"))
			}
			RegisterOpenAPI(routes, NewWeatherHandler(mw), th, sh, NewPortHandler(&tt.ports), NewLocationHandler(&tt.search))

			req := httptest.NewRequestWithContext(ctx, http.MethodGet, tt.url, nil)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			validate(t, req, w, tt.wantStatus)
			mw.AssertExpectations(t)
			mt.AssertExpectations(t)
			ms.AssertExpectations(t)
		})
	}
}

// 同じクエリキーが複数あるときは、段2と同じく先頭の値を使う。
func TestRegisterOpenAPI_DuplicateQueryKeys(t *testing.T) {
	tests := []struct {
		name  string
		url   string
		setup func(w *MockWeatherUsecase, tide *MockTideUsecase)
	}{
		{
			name: "weather",
			url:  "/api/weather?lat=35.68&lat=abc&lon=139.69&lon=999&type=current&type=x&units=imperial&units=x",
			setup: func(w *MockWeatherUsecase, _ *MockTideUsecase) {
				w.On("GetCurrent", mock.Anything, 35.68, 139.69, "imperial").Return(&entity.WeatherData{}, false, nil)
			},
		},
		{
			// ADR 0008: 空の type と units は既定値（current・metric）にする。
			name: "weather の空の type と units",
			url:  "/api/weather?lat=35.68&lon=139.69&type=&units=",
			setup: func(w *MockWeatherUsecase, _ *MockTideUsecase) {
				w.On("GetCurrent", mock.Anything, 35.68, 139.69, "metric").Return(&entity.WeatherData{}, false, nil)
			},
		},
		{
			name: "weather の先頭が空の重複キー",
			url:  "/api/weather?lat=35.68&lon=139.69&type=&type=forecast&units=&units=imperial",
			setup: func(w *MockWeatherUsecase, _ *MockTideUsecase) {
				w.On("GetCurrent", mock.Anything, 35.68, 139.69, "metric").Return(&entity.WeatherData{}, false, nil)
			},
		},
		{
			name: "tide",
			url: "/api/conditions/tide?prefectureCode=13&prefectureCode=x&portCode=2&portCode=-" +
				"&date=2026-11-27&date=x&range=day&range=x",
			setup: func(_ *MockWeatherUsecase, tide *MockTideUsecase) {
				tide.On("GetTideData", mock.Anything, "13", "2", "2026-11-27", "day").Return(&entity.TideData{}, false, nil)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			mw := &MockWeatherUsecase{}
			mt := &MockTideUsecase{}
			tt.setup(mw, mt)

			th := NewTideHandler(mt)
			th.now = testNow
			r := gin.New()
			RegisterOpenAPI(r, NewWeatherHandler(mw), th, nil, nil, nil)

			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), http.MethodGet, tt.url, nil))

			assert.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
			mw.AssertExpectations(t)
			mt.AssertExpectations(t)
		})
	}
}

// 外部サービスを呼ぶルートは、1要求ぶんの期限（10秒）を掛けた ctx を使い方に渡す。
func hasRequestDeadline(ctx context.Context) bool {
	dl, ok := ctx.Deadline()
	left := time.Until(dl)
	return ok && left > domain.UpstreamRequestTimeout-time.Second && left <= domain.UpstreamRequestTimeout
}

func TestUpstreamRoutes_要求に10秒の期限を掛ける(t *testing.T) {
	t.Run("weather current", func(t *testing.T) {
		m := &MockWeatherUsecase{}
		m.On("GetCurrent", mock.MatchedBy(hasRequestDeadline), 35.0, 139.0, "metric").Return(&entity.WeatherData{}, false, nil)
		assert.Equal(t, http.StatusOK, serveWeather(m, "/api/weather?lat=35&lon=139").Code)
		m.AssertExpectations(t)
	})
	t.Run("weather forecast", func(t *testing.T) {
		m := &MockWeatherUsecase{}
		m.On("GetForecast", mock.MatchedBy(hasRequestDeadline), 35.0, 139.0, "metric").Return(json.RawMessage(`{}`), false, nil)
		assert.Equal(t, http.StatusOK, serveWeather(m, "/api/weather?lat=35&lon=139&type=forecast").Code)
		m.AssertExpectations(t)
	})
	t.Run("tide", func(t *testing.T) {
		m := &MockTideUsecase{}
		m.On("GetTideData", mock.MatchedBy(hasRequestDeadline), "13", "2", "2026-11-27", "week").Return(&entity.TideData{}, false, nil)
		assert.Equal(t, http.StatusOK, serveTide(m, "/api/conditions/tide?prefectureCode=13&portCode=2").Code)
		m.AssertExpectations(t)
	})
	t.Run("locations search", func(t *testing.T) {
		uc := &stubSearcher{}
		serveSearch(t, uc, "?q=tokyo")
		dl := time.Until(uc.deadline)
		assert.Greater(t, dl, domain.UpstreamRequestTimeout-time.Second)
		assert.LessOrEqual(t, dl, domain.UpstreamRequestTimeout)
	})
}
