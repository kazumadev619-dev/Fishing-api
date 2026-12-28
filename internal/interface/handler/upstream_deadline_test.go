package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/kazumadev619-dev/fishing-api/internal/domain"
	"github.com/kazumadev619-dev/fishing-api/internal/domain/entity"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
)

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
