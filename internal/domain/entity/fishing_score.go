package entity

import "time"

type ScoreRank string

const (
	ScoreRankExcellent ScoreRank = "excellent"
	ScoreRankGood      ScoreRank = "good"
	ScoreRankFair      ScoreRank = "fair"
	ScoreRankPoor      ScoreRank = "poor"
	ScoreRankBad       ScoreRank = "bad"
)

// ScoreComponent はスコアの3要素の名前。値は Next の bestComponent・worstComponent と同じ。
type ScoreComponent string

const (
	ScoreComponentTide    ScoreComponent = "tide"
	ScoreComponentWeather ScoreComponent = "weather"
	ScoreComponentTime    ScoreComponent = "time"
)

// ScoreComponents は要素ごとの点。潮汐のタイミングが小数なので、float64 のまま持つ。
type ScoreComponents struct {
	Tide    float64 // 0〜40
	Weather float64 // 0〜35
	Time    float64 // 0〜25
}

// FishingScore は Next の FishingScore（src/types/scoring.ts）と同じ中身。計算結果なので DB には保存しない。
type FishingScore struct {
	Score          int // 0〜100
	Rank           ScoreRank
	Components     ScoreComponents
	Explanation    string
	BestComponent  ScoreComponent
	WorstComponent ScoreComponent
	TideName       *string // 当日の潮汐が無ければ nil
	MoonAge        *string
	CalculatedAt   time.Time
}

func GetScoreRank(score int) ScoreRank {
	switch {
	case score >= 80:
		return ScoreRankExcellent
	case score >= 60:
		return ScoreRankGood
	case score >= 40:
		return ScoreRankFair
	case score >= 20:
		return ScoreRankPoor
	default:
		return ScoreRankBad
	}
}
