package external

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/kazumadev619-dev/fishing-api/internal/domain"
	"github.com/kazumadev619-dev/fishing-api/internal/domain/entity"
)

// TideClient は tide736.net の潮位 API（get_tide.php）のクライアント。
type TideClient struct {
	baseURL string
	fetch   *fetcher
}

// NewTideClient は baseURL につなぐクライアントを返す。空なら本番につなぐ。
func NewTideClient(baseURL string) *TideClient {
	return newTideClientWithHTTPClient(cmp.Or(baseURL, "https://tide736.net"), newHTTPClient(baseURL))
}

func newTideClientWithHTTPClient(baseURL string, httpClient *http.Client) *TideClient {
	return &TideClient{baseURL: baseURL, fetch: newFetcher(httpClient)}
}

// tide736Response は get_tide.php の応答。形は testdata/tide736_week.json を正とする。
type tide736Response struct {
	Status  *int   `json:"status"` // 0: 異常終了、1: 正常終了
	Message string `json:"message"`
	Tide    struct {
		Port struct {
			PrefectureCode json.Number `json:"prefecture_code"`
			HarborCode     harborCode  `json:"harbor_code"`
			HarborNameJ    string      `json:"harbor_namej"`
		} `json:"port"`
		Chart map[string]tide736Daily `json:"chart"`
	} `json:"tide"`
}

// harborCode は、キーが無い（形の違い）と null（存在しない港）を見分けて受ける。
type harborCode struct {
	present bool
	value   *json.Number
}

func (h *harborCode) UnmarshalJSON(b []byte) error {
	h.present = true
	if err := json.Unmarshal(b, &h.value); err != nil {
		return fmt.Errorf("harbor_code: %w", err)
	}
	return nil
}

type tide736Daily struct {
	Sun struct {
		AstroTwilight   []string `json:"astro_twilight"`
		RegularTwilight []string `json:"regular_twilight"`
		Rise            string   `json:"rise"`
		Midline         string   `json:"midline"`
		Set             string   `json:"set"`
	} `json:"sun"`
	Moon struct {
		Brightness string  `json:"brightness"`
		Age        *string `json:"age"`
		Title      *string `json:"title"`
		Rise       string  `json:"rise"`
		Midline    string  `json:"midline"`
		Set        string  `json:"set"`
		Name       *string `json:"name"`
	} `json:"moon"`
	Tide  []tide736Event `json:"tide"`
	Flood []tide736Event `json:"flood"`
	Edd   []tide736Event `json:"edd"`
}

type tide736Event struct {
	Time *string  `json:"time"`
	Unix int64    `json:"unix"`
	CM   *float64 `json:"cm"`
}

// FetchTideData は date（YYYY-MM-DD）から tideRange（day / week / month）の範囲の潮汐を取得する。
func (c *TideClient) FetchTideData(ctx context.Context, prefCode, portCode, date, tideRange string) (*entity.TideData, error) {
	ymd := strings.Split(date, "-")
	if len(ymd) != 3 {
		return nil, fmt.Errorf("invalid date %q", date)
	}
	q := url.Values{
		"pc": {prefCode}, "hc": {portCode},
		"yr": {ymd[0]}, "mn": {ymd[1]}, "dy": {ymd[2]},
		"rg": {tideRange},
	}

	var raw tide736Response
	if err := c.fetch.getJSON(ctx, c.baseURL+"/api/get_tide.php?"+q.Encode(), &raw); err != nil {
		return nil, fmt.Errorf("tide736: %w", err)
	}
	if err := raw.check(); err != nil {
		return nil, fmt.Errorf("tide736: %w", err)
	}
	return toTideData(&raw), nil
}

// check は、status、港の番号、ほかの必須の項目の順に確かめる（ADR-014 の4節）。
func (r *tide736Response) check() error {
	code := r.Tide.Port.HarborCode
	switch {
	case r.Status == nil:
		return missingFieldError("status")
	case *r.Status != 1:
		return domain.NewInvalidUpstreamResponse("tide736 API error: %s", r.Message) //nolint:wrapcheck // 呼び出し元が包む
	case !code.present:
		return missingFieldError("tide.port.harbor_code")
	// 存在しない港でほかの項目がどう返るかは記録が無いので、指定の誤りが 500 にならないように先に判定する。
	case code.value == nil:
		return domain.ErrUnknownPort
	case len(r.Tide.Chart) == 0:
		return missingFieldError("tide.chart")
	}
	for _, day := range r.Tide.Chart {
		if f := day.missingField(); f != "" {
			return missingFieldError("tide.chart." + f)
		}
	}
	return nil
}

// missingField は、欠けている必須の項目の名前を返す。そろっていれば空文字。flood と edd は空の一覧なら正常。
func (d *tide736Daily) missingField() string {
	switch {
	case d.Moon.Title == nil:
		return "moon.title"
	case d.Moon.Age == nil:
		return "moon.age"
	case d.Flood == nil:
		return "flood"
	case d.Edd == nil:
		return "edd"
	}
	for _, list := range []struct {
		name   string
		events []tide736Event
	}{{"tide", d.Tide}, {"flood", d.Flood}, {"edd", d.Edd}} {
		for _, e := range list.events {
			if e.Time == nil {
				return list.name + ".time"
			}
			if e.CM == nil {
				return list.name + ".cm"
			}
		}
	}
	return ""
}

func toTideData(raw *tide736Response) *entity.TideData {
	dates := slices.Sorted(maps.Keys(raw.Tide.Chart)) // YYYY-MM-DD なので文字列の順が日付の順

	days := make([]entity.DailyTide, 0, len(dates))
	for _, d := range dates {
		r := raw.Tide.Chart[d]
		days = append(days, entity.DailyTide{
			Date: d,
			Sun: entity.SunInfo{
				AstroTwilight:   r.Sun.AstroTwilight,
				RegularTwilight: r.Sun.RegularTwilight,
				Rise:            r.Sun.Rise,
				Midline:         r.Sun.Midline,
				Set:             r.Sun.Set,
			},
			Moon: entity.MoonInfo{
				Brightness: r.Moon.Brightness,
				Age:        *r.Moon.Age,
				Title:      *r.Moon.Title,
				Rise:       r.Moon.Rise,
				Midline:    r.Moon.Midline,
				Set:        r.Moon.Set,
				Name:       r.Moon.Name,
			},
			Tide:  toTideEvents(r.Tide),
			Flood: toTideEvents(r.Flood),
			Ebb:   toTideEvents(r.Edd),
		})
	}

	return &entity.TideData{
		Port: entity.TidePort{
			PrefectureCode: raw.Tide.Port.PrefectureCode.String(),
			PortCode:       raw.Tide.Port.HarborCode.value.String(),
			PortName:       raw.Tide.Port.HarborNameJ,
		},
		Days:     days,
		DataTime: time.Now(),
	}
}

func toTideEvents(in []tide736Event) []entity.TideEvent {
	out := make([]entity.TideEvent, len(in))
	for i, e := range in {
		out[i] = entity.TideEvent{Time: *e.Time, UnixMs: e.Unix, CM: *e.CM}
	}
	return out
}
