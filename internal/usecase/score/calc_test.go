package score

import (
	"fmt"
	"testing"
	"time"

	"github.com/kazumadev619-dev/fishing-api/internal/domain/entity"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 期待値は Next の src/lib/scoring/ の式（FishingConditionsApp の docs/reference/scoring-algorithm.md）から手で出したもの。

func at(h, m int) time.Time { return time.Date(2026, 11, 27, h, m, 0, 0, jst) }

func weatherOf(wind float64, main string, pressure float64) *entity.WeatherData {
	return &entity.WeatherData{
		WindSpeed: wind, Pressure: pressure, Condition: entity.WeatherCondition{Main: main},
		Sunrise: at(6, 28), Sunset: at(16, 29),
	}
}

func tideOf(flood, edd string, floodCM, eddCM float64) *entity.TideData {
	ev := func(t string, cm float64) []entity.TideEvent {
		if t == "" {
			return nil
		}
		return []entity.TideEvent{{Time: t, CM: cm}}
	}
	return &entity.TideData{Days: []entity.DailyTide{{
		Date:  "2026-11-27",
		Moon:  entity.MoonInfo{Title: "中潮", Age: "17.8"},
		Flood: ev(flood, floodCM),
		Ebb:   ev(edd, eddCM),
	}}}
}

func TestCalculate_Full(t *testing.T) {
	s := Calculate(tideOf("07:26", "00:13", 197.7, -14.2), weatherOf(3.2, "Clouds", 1013), at(6, 30))

	assert.Equal(t, 85, s.Score)
	assert.Equal(t, entity.ScoreRankExcellent, s.Rank)
	assert.InDelta(t, 34.1666667, s.Components.Tide, 1e-6) // タイミング 25-56/60*6.25 + 大きさ 15
	assert.InDelta(t, 26, s.Components.Weather, 1e-9)
	assert.InDelta(t, 25, s.Components.Time, 1e-9)
	assert.Equal(t, entity.ScoreComponentTide, s.BestComponent)
	assert.Equal(t, entity.ScoreComponentTime, s.WorstComponent)
	assert.Equal(t, "絶好調！釣りに最適な条件です。\n最も良い条件は潮汐です。\n本日は中潮です（月齢：17.8）。", s.Explanation)
	require.NotNil(t, s.TideName)
	assert.Equal(t, "中潮", *s.TideName)
	assert.Equal(t, "17.8", *s.MoonAge)
	assert.Equal(t, at(6, 30), s.CalculatedAt)
}

func TestCalculate_RoundsHalfUp(t *testing.T) {
	// 潮汐 22.5+15=37.5、天気 15+0+4=19、時間帯 0 → 56.5 → 57
	w := weatherOf(1, "Snow", 1040)
	w.Sunrise, w.Sunset = at(6, 0), at(18, 0)
	s := Calculate(tideOf("12:24", "06:00", 200, 0), w, at(12, 0))
	assert.InDelta(t, 37.5, s.Components.Tide, 1e-9)
	assert.Equal(t, 57, s.Score)
	assert.Equal(t, entity.ScoreRankFair, s.Rank)
}

func TestCalculate_NoTideDay(t *testing.T) {
	tide := tideOf("07:26", "00:13", 197.7, -14.2)
	tide.Days[0].Date = "2026-11-28"
	s := Calculate(tide, weatherOf(1, "Clear", 1013), at(6, 30))
	assert.InDelta(t, 20, s.Components.Tide, 1e-9)
	assert.Nil(t, s.TideName)
	assert.Nil(t, s.MoonAge)
	assert.NotContains(t, s.Explanation, "本日は")
}

func TestCalculate_BestAndWorst(t *testing.T) {
	noExtremes := tideOf("", "", 0, 0) // 潮汐 20
	tests := []struct {
		name        string
		weather     *entity.WeatherData
		now         time.Time
		best, worst entity.ScoreComponent
	}{
		{
			// 潮汐 20、天気 35、時間帯 0
			"最大と最小が別",
			func() *entity.WeatherData {
				w := weatherOf(1, "Clear", 1013)
				w.Sunrise, w.Sunset = at(0, 0), at(23, 0)
				return w
			}(), at(12, 0), entity.ScoreComponentWeather, entity.ScoreComponentTime,
		},
		{
			// 潮汐 20、天気 20（風 4・Rain・1013）、時間帯 0。最大は同点で先頭の tide
			"最大が同点なら先頭",
			func() *entity.WeatherData {
				w := weatherOf(4, "Rain", 1013)
				w.Sunrise, w.Sunset = at(0, 0), at(23, 0)
				return w
			}(), at(12, 0), entity.ScoreComponentTide, entity.ScoreComponentTime,
		},
		{
			// 潮汐 20、天気 20、時間帯 25。最小は同点で先頭の tide
			"最小が同点なら先頭",
			weatherOf(4, "Rain", 1013), at(6, 28), entity.ScoreComponentTime, entity.ScoreComponentTide,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := Calculate(noExtremes, tt.weather, tt.now)
			assert.Equal(t, tt.best, s.BestComponent)
			assert.Equal(t, tt.worst, s.WorstComponent)
		})
	}
}

func TestCalculate_MaxIs100(t *testing.T) {
	// 取りうる最大は 40+35+25 = 100。上限を超えない。
	w := weatherOf(0, "Clear", 1013)
	w.Sunrise = at(12, 0)
	s := Calculate(tideOf("12:00", "06:00", 200, 0), w, at(12, 0))
	assert.Equal(t, 100, s.Score)
	assert.Equal(t, entity.ScoreRankExcellent, s.Rank)
}

func TestCalculateTideScore_Timing(t *testing.T) {
	// 極値は 12:00 の満潮と 06:00 の干潮（潮位差 2m → 大きさ 15 点）
	tide := tideOf("12:00", "06:00", 200, 0)
	tests := []struct {
		name string
		now  time.Time
		want float64
	}{
		{"極値と同時刻は 25", at(12, 0), 25 + 15},
		{"1 時間後は 25-6.25", at(13, 0), 18.75 + 15},
		{"満潮の 2 時間前ちょうどは 12.5", at(10, 0), 12.5 + 15},
		{"干潮から 2 時間後は 12.5", at(8, 0), 12.5 + 15},
		{"極値から 3 時間（9:00 は両方から 3 時間）は 6.25", at(9, 0), 6.25 + 15},
		{"4 時間ちょうどは 0", at(16, 0), 0 + 15},
		{"4 時間より離れると 0", at(16, 1), 0 + 15},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.InDelta(t, tt.want, calculateTideScore(tide, tt.now), 1e-9)
		})
	}
}

func TestCalculateTideScore_Size(t *testing.T) {
	tests := []struct {
		cm   float64
		want float64
	}{{150, 15}, {149.9, 12}, {100, 12}, {99.9, 8}, {50, 8}, {49.9, 5}, {-10, 5}}
	for _, tt := range tests {
		t.Run(fmt.Sprint(tt.cm), func(t *testing.T) {
			// 12:00 の満潮は tt.cm、干潮は 0。基準時刻も 12:00 なのでタイミングは 25。
			assert.InDelta(t, 25+tt.want, calculateTideScore(tideOf("12:00", "11:00", tt.cm, 0), at(12, 0)), 1e-9)
		})
	}
}

func TestCalculateTideScore_NearestExtremeTie(t *testing.T) {
	// 10:00 と 14:00 の満潮が 12:00 から等距離。先にある 10:00（100cm）を選ぶ → 差 1m → 12 点
	tide := tideOf("10:00", "12:00", 100, 0)
	tide.Days[0].Flood = append(tide.Days[0].Flood, entity.TideEvent{Time: "14:00", CM: 300})
	assert.InDelta(t, 25+12, calculateTideScore(tide, at(12, 0)), 1e-9)
}

func TestCalculateTideScore_Missing(t *testing.T) {
	tests := []struct {
		name string
		tide *entity.TideData
	}{
		{"満潮なし", tideOf("", "06:00", 0, 0)},
		{"干潮なし", tideOf("12:00", "", 0, 0)},
		{"日なし", &entity.TideData{}},
		{"読めない時刻だけ", tideOf("xx", "yy", 0, 0)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.InDelta(t, 20, calculateTideScore(tt.tide, at(12, 0)), 1e-9)
		})
	}
}

func TestCalculateTideScore_UsesJST(t *testing.T) {
	// 2026-11-26T15:30Z は JST の 11-27 00:30。UTC のままなら前日の潮汐を引いてしまう。
	utc := time.Date(2026, 11, 26, 15, 30, 0, 0, time.UTC)
	// 干潮 00:30 と同時刻 → タイミング 25、潮位差 1m → 12
	assert.InDelta(t, 25+12, calculateTideScore(tideOf("01:00", "00:30", 100, 0), utc), 1e-9)
}

func TestCalculateWeatherScore(t *testing.T) {
	tests := []struct {
		name     string
		wind     float64
		main     string
		pressure float64
		want     float64
	}{
		{"風 2 以下は 15", 2, "Clear", 1013, 15 + 12 + 8},
		{"風 2 超は 10", 2.1, "Clear", 1013, 10 + 12 + 8},
		{"風 4 ちょうどは 10", 4, "Clear", 1013, 10 + 12 + 8},
		{"風 4 超は 5", 4.1, "Clear", 1013, 5 + 12 + 8},
		{"風 6 ちょうどは 5", 6, "Clear", 1013, 5 + 12 + 8},
		{"風 6 超は 0", 6.1, "Clear", 1013, 0 + 12 + 8},
		{"Sunny", 0, "Sunny", 1013, 35},
		{"晴れ", 0, "晴れ", 1013, 35},
		{"Clouds", 0, "Clouds", 1013, 15 + 8 + 8},
		{"曇り", 0, "曇り", 1013, 15 + 8 + 8},
		{"Drizzle", 0, "Drizzle", 1013, 15 + 4 + 8},
		{"Mist", 0, "Mist", 1013, 15 + 4 + 8},
		{"小雨", 0, "小雨", 1013, 15 + 4 + 8},
		{"Rain", 0, "Rain", 1013, 15 + 2 + 8},
		{"雨", 0, "雨", 1013, 15 + 2 + 8},
		{"Thunderstorm", 0, "Thunderstorm", 1013, 15 + 0 + 8},
		{"Snow", 0, "Snow", 1013, 15 + 0 + 8},
		{"嵐", 0, "嵐", 1013, 15 + 0 + 8},
		{"雪", 0, "雪", 1013, 15 + 0 + 8},
		{"上記以外（Fog）は 5", 0, "Fog", 1013, 15 + 5 + 8},
		{"大文字小文字は完全一致", 0, "clear", 1013, 15 + 5 + 8},
		{"気圧 990 は 8", 0, "Clear", 990, 35},
		{"気圧 989.9 は 4", 0, "Clear", 989.9, 15 + 12 + 4},
		{"気圧 1030 は 8", 0, "Clear", 1030, 35},
		{"気圧 1030.1 は 4", 0, "Clear", 1030.1, 15 + 12 + 4},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.InDelta(t, tt.want, calculateWeatherScore(weatherOf(tt.wind, tt.main, tt.pressure)), 1e-9)
		})
	}
}

func TestCalculateTimeScore(t *testing.T) {
	w := weatherOf(0, "Clear", 1013) // 日の出 06:28、日の入り 16:29
	tests := []struct {
		name string
		now  time.Time
		want float64
	}{
		{"日の出ちょうど", at(6, 28), 25},
		{"日の出の 1 時間後ちょうど", at(7, 28), 25},
		{"1 時間超", at(7, 29), 15},
		{"2 時間ちょうど", at(8, 28), 15},
		{"2 時間超", at(8, 29), 5},
		{"3 時間ちょうど（日の出の前）", at(3, 28), 5},
		{"3 時間超は 0", at(3, 27), 0},
		{"日の入りの近く", at(17, 0), 25},
		{"日の入りの 3 時間後", at(19, 29), 5},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.InDelta(t, tt.want, calculateTimeScore(w, tt.now), 1e-9)
		})
	}
}

func TestExplain(t *testing.T) {
	tide := tideOf("07:26", "00:13", 1, 0)
	tide.Days[0].Moon.Age = "abc"
	got := explain(entity.ScoreRankBad, entity.ScoreComponentWeather, weatherOf(6.1, "Rain", 1013), tide, at(6, 30))
	assert.Equal(t, "非常に悪い条件です。釣りをお勧めできません。\n最も良い条件は天気です。\n本日は中潮です（月齢：NaN）。\n風が強いため注意が必要です。", got)

	for rank, msg := range rankMessages {
		t.Run(string(rank), func(t *testing.T) {
			assert.Contains(t, explain(rank, entity.ScoreComponentTime, weatherOf(0, "", 0), &entity.TideData{}, at(6, 30)), msg)
		})
	}
}
