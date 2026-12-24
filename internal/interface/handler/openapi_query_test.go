package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/kazumadev619-dev/fishing-api/internal/domain/entity"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
)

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
