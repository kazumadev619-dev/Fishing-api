package score

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/kazumadev619-dev/fishing-api/internal/domain/entity"
)

// 式は Next の src/lib/scoring/（FishingConditionsApp の docs/reference/scoring-algorithm.md）と同じ。
// 日時はすべて JST で扱う（tide736 の日付と HH:mm が JST のため）。
var jst = time.FixedZone("JST", 9*60*60)

const (
	maxTide    = 40.0
	maxWeather = 35.0

	// windZeroPointAbove を超える風は風の点が 0 点で、説明文にも注意を出す。
	windZeroPointAbove = 6.0
	// tideMissingScore は当日の潮汐が無い、または満潮か干潮のどちらかが無いときの潮汐スコア。
	tideMissingScore = 20.0
)

// Calculate は潮汐・天気・時刻から FishingScore を算出する。Next の calculateFishingScore と同じ。
func Calculate(tide *entity.TideData, weather *entity.WeatherData, now time.Time) *entity.FishingScore {
	tideScore := calculateTideScore(tide, now)
	weatherScore := calculateWeatherScore(weather)
	timeScore := calculateTimeScore(weather, now)

	// JS の Math.round は .5 を切り上げる。値は 0 以上なので Floor(x+0.5) と同じ。
	total := int(math.Max(0, math.Min(100, math.Floor(tideScore+weatherScore+timeScore+0.5))))

	components := entity.ScoreComponents{Tide: tideScore, Weather: weatherScore, Time: timeScore}
	// 同点は tide → weather → time の先頭を選ぶ（Next の reduce と同じ）。
	best, worst := entity.ScoreComponentTide, entity.ScoreComponentTide
	bestVal, worstVal := tideScore, tideScore
	for _, c := range []struct {
		name entity.ScoreComponent
		val  float64
	}{{entity.ScoreComponentWeather, weatherScore}, {entity.ScoreComponentTime, timeScore}} {
		if c.val > bestVal {
			best, bestVal = c.name, c.val
		}
		if c.val < worstVal {
			worst, worstVal = c.name, c.val
		}
	}

	rank := entity.GetScoreRank(total)
	result := &entity.FishingScore{
		Score:          total,
		Rank:           rank,
		Components:     components,
		Explanation:    explain(rank, best, weather, tide, now),
		BestComponent:  best,
		WorstComponent: worst,
		CalculatedAt:   now,
	}
	if day := todayTide(tide, now); day != nil {
		name, age := day.Moon.Title, day.Moon.Age
		result.TideName, result.MoonAge = &name, &age
	}
	return result
}

func todayTide(tide *entity.TideData, now time.Time) *entity.DailyTide {
	today := now.In(jst).Format("2006-01-02")
	for i := range tide.Days {
		if tide.Days[i].Date == today {
			return &tide.Days[i]
		}
	}
	return nil
}

// minutesOfDay は JST の 0 時からの分。
func minutesOfDay(t time.Time) float64 {
	j := t.In(jst)
	return float64(j.Hour()*60 + j.Minute())
}

type extreme struct {
	minutes float64
	cm      float64
}

// parseExtremes は HH:mm の極値を分に直す。読めないものは捨てる。
func parseExtremes(events []entity.TideEvent) []extreme {
	out := make([]extreme, 0, len(events))
	for _, e := range events {
		h, m, ok := strings.Cut(e.Time, ":")
		hh, err1 := strconv.Atoi(h)
		mm, err2 := strconv.Atoi(m)
		if !ok || err1 != nil || err2 != nil {
			continue
		}
		out = append(out, extreme{minutes: float64(hh*60 + mm), cm: e.CM})
	}
	return out
}

// nearest は now に最も近い極値。同じ近さなら先にあるものを残す。
func nearest(xs []extreme, now float64) extreme {
	best := xs[0]
	for _, x := range xs[1:] {
		if math.Abs(x.minutes-now) < math.Abs(best.minutes-now) {
			best = x
		}
	}
	return best
}

// calculateTideScore は潮汐スコア（0〜40）。タイミング（0〜25）と潮の大きさ（0〜15）の和。
func calculateTideScore(tide *entity.TideData, now time.Time) float64 {
	day := todayTide(tide, now)
	if day == nil {
		return tideMissingScore
	}
	floods, edds := parseExtremes(day.Flood), parseExtremes(day.Ebb)
	if len(floods) == 0 || len(edds) == 0 {
		return tideMissingScore
	}

	cur := minutesOfDay(now)
	minDiff := math.Inf(1)
	for _, e := range append(append([]extreme{}, floods...), edds...) {
		minDiff = math.Min(minDiff, math.Abs(e.minutes-cur))
	}

	hours := minDiff / 60
	var timing float64
	switch {
	case hours <= 2:
		timing = 25 - hours*6.25
	case hours <= 4:
		timing = 12.5 - (hours-2)*6.25
	}

	tideRange := (nearest(floods, cur).cm - nearest(edds, cur).cm) / 100
	var size float64
	switch {
	case tideRange >= 1.5:
		size = 15
	case tideRange >= 1.0:
		size = 12
	case tideRange >= 0.5:
		size = 8
	default:
		size = 5
	}
	return math.Min(maxTide, timing+size)
}

// calculateWeatherScore は天気スコア（0〜35）。風速（0〜15）・天候（0〜12）・気圧（0〜8）の和。
func calculateWeatherScore(w *entity.WeatherData) float64 {
	var wind float64
	switch {
	case w.WindSpeed <= 2:
		wind = 15
	case w.WindSpeed <= 4:
		wind = 10
	case w.WindSpeed <= windZeroPointAbove:
		wind = 5
	}

	var condition float64
	switch w.Condition.Main {
	case "Clear", "Sunny", "晴れ":
		condition = 12
	case "Clouds", "曇り":
		condition = 8
	case "Drizzle", "Mist", "小雨":
		condition = 4
	case "Rain", "雨":
		condition = 2
	case "Thunderstorm", "Snow", "嵐", "雪":
		condition = 0
	default:
		condition = 5
	}

	pressure := 8.0
	if w.Pressure < 990 || w.Pressure > 1030 {
		pressure = 4
	}
	return math.Min(maxWeather, wind+condition+pressure)
}

// calculateTimeScore は時間帯スコア（0〜25）。日の出・日の入りに近いほど高い。
func calculateTimeScore(w *entity.WeatherData, now time.Time) float64 {
	cur := minutesOfDay(now)
	diff := math.Min(math.Abs(cur-minutesOfDay(w.Sunrise)), math.Abs(cur-minutesOfDay(w.Sunset)))
	switch hours := diff / 60; {
	case hours <= 1:
		return 25
	case hours <= 2:
		return 15
	case hours <= 3:
		return 5
	}
	return 0
}

var componentLabels = map[entity.ScoreComponent]string{
	entity.ScoreComponentTide:    "潮汐",
	entity.ScoreComponentWeather: "天気",
	entity.ScoreComponentTime:    "時間帯",
}

var rankMessages = map[entity.ScoreRank]string{
	entity.ScoreRankExcellent: "絶好調！釣りに最適な条件です。",
	entity.ScoreRankGood:      "好調です。釣りに良い条件です。",
	entity.ScoreRankFair:      "普通です。釣れる可能性があります。",
	entity.ScoreRankPoor:      "厳しい条件です。釣りには不向きです。",
	entity.ScoreRankBad:       "非常に悪い条件です。釣りをお勧めできません。",
}

// explain は説明文。Next の generateExplanation と同じ文面。
func explain(rank entity.ScoreRank, best entity.ScoreComponent, w *entity.WeatherData, tide *entity.TideData, now time.Time) string {
	var b strings.Builder
	b.WriteString(rankMessages[rank])
	fmt.Fprintf(&b, "\n最も良い条件は%sです。", componentLabels[best])
	if day := todayTide(tide, now); day != nil {
		// JS の parseFloat(...).toFixed(1)。読めなければ NaN。
		age := "NaN"
		if f, err := strconv.ParseFloat(day.Moon.Age, 64); err == nil {
			age = fmt.Sprintf("%.1f", f)
		}
		fmt.Fprintf(&b, "\n本日は%sです（月齢：%s）。", day.Moon.Title, age)
	}
	if w.WindSpeed > windZeroPointAbove {
		b.WriteString("\n風が強いため注意が必要です。")
	}
	return b.String()
}
