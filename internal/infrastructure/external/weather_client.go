package external

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/kazumadev619-dev/fishing-api/internal/domain/entity"
)

// WeatherClient は OpenWeatherMap（2.5）のクライアント。
type WeatherClient struct {
	apiKey  string
	baseURL string
	fetch   *fetcher
}

// NewWeatherClient は baseURL につなぐクライアントを返す。空なら本番につなぐ。
func NewWeatherClient(apiKey, baseURL string) *WeatherClient {
	return newWeatherClientWithHTTPClient(apiKey, cmp.Or(baseURL, "https://api.openweathermap.org"), newHTTPClient(baseURL))
}

func newWeatherClientWithHTTPClient(apiKey, baseURL string, httpClient *http.Client) *WeatherClient {
	return &WeatherClient{apiKey: apiKey, baseURL: baseURL, fetch: newFetcher(httpClient)}
}

// owmCurrentResponse は /data/2.5/weather の応答。形は testdata/owm_current.json を正とする。
// 必須の項目は、欠け・null を本物の 0 と見分けられるようポインタで受ける（ADR-014 の4節）。
type owmCurrentResponse struct {
	Coord struct {
		Lat float64 `json:"lat"`
		Lon float64 `json:"lon"`
	} `json:"coord"`
	Weather []struct {
		ID          int     `json:"id"`
		Main        *string `json:"main"`
		Description *string `json:"description"`
		Icon        string  `json:"icon"`
	} `json:"weather"`
	Main struct {
		Temp      *float64 `json:"temp"`
		FeelsLike float64  `json:"feels_like"`
		TempMin   *float64 `json:"temp_min"`
		TempMax   *float64 `json:"temp_max"`
		Pressure  *float64 `json:"pressure"`
		Humidity  *int     `json:"humidity"`
	} `json:"main"`
	Visibility int `json:"visibility"`
	Wind       struct {
		Speed *float64 `json:"speed"`
		Deg   int      `json:"deg"`
		Gust  *float64 `json:"gust"`
	} `json:"wind"`
	Clouds struct {
		All *int `json:"all"`
	} `json:"clouds"`
	Rain *struct {
		OneHour *float64 `json:"1h"`
	} `json:"rain"`
	Snow *struct {
		OneHour *float64 `json:"1h"`
	} `json:"snow"`
	Dt  int64 `json:"dt"`
	Sys struct {
		Country string `json:"country"`
		Sunrise *int64 `json:"sunrise"`
		Sunset  *int64 `json:"sunset"`
	} `json:"sys"`
	Timezone int    `json:"timezone"`
	Name     string `json:"name"`
}

func (c *WeatherClient) url(path string, lat, lon float64, units string) string {
	q := url.Values{
		"lat":   {strconv.FormatFloat(lat, 'f', -1, 64)},
		"lon":   {strconv.FormatFloat(lon, 'f', -1, 64)},
		"units": {units},
		"lang":  {"ja"},
		"appid": {c.apiKey},
	}
	// 注意: URL には API キー（appid）が入るので、ログにもエラーにも含めない（getJSON が外す）。
	return c.baseURL + path + "?" + q.Encode()
}

// missingField は、欠けている必須の項目の名前を返す。そろっていれば空文字。
func (r *owmCurrentResponse) missingField() string {
	switch {
	case r.Wind.Speed == nil:
		return "wind.speed"
	case r.Main.Pressure == nil:
		return "main.pressure"
	case r.Main.Temp == nil:
		return "main.temp"
	case r.Main.Humidity == nil:
		return "main.humidity"
	case len(r.Weather) == 0:
		return "weather"
	case r.Weather[0].Main == nil:
		return "weather[0].main"
	case r.Weather[0].Description == nil:
		return "weather[0].description"
	case r.Sys.Sunrise == nil:
		return "sys.sunrise"
	case r.Sys.Sunset == nil:
		return "sys.sunset"
	case r.Clouds.All == nil:
		return "clouds.all"
	}
	return ""
}

// FetchCurrent は現在の天気を取得する。必須の項目が欠けていれば domain.ErrUpstreamInvalidShape にする。
func (c *WeatherClient) FetchCurrent(ctx context.Context, lat, lon float64, units string) (*entity.WeatherData, error) {
	var raw owmCurrentResponse
	if err := c.fetch.getJSON(ctx, c.url("/data/2.5/weather", lat, lon, units), &raw); err != nil {
		return nil, fmt.Errorf("openweathermap current: %w", err)
	}
	if f := raw.missingField(); f != "" {
		return nil, fmt.Errorf("openweathermap current: %w", missingFieldError(f))
	}

	w := &entity.WeatherData{
		Lat:         raw.Coord.Lat,
		Lon:         raw.Coord.Lon,
		CityName:    raw.Name,
		Country:     raw.Sys.Country,
		Temperature: *raw.Main.Temp,
		FeelsLike:   raw.Main.FeelsLike,
		TempMin:     orDefault(raw.Main.TempMin, *raw.Main.Temp),
		TempMax:     orDefault(raw.Main.TempMax, *raw.Main.Temp),
		Humidity:    *raw.Main.Humidity,
		Pressure:    *raw.Main.Pressure,
		WindSpeed:   *raw.Wind.Speed,
		WindDeg:     raw.Wind.Deg,
		WindGust:    raw.Wind.Gust,
		Cloudiness:  *raw.Clouds.All,
		Visibility:  raw.Visibility,
		Condition: entity.WeatherCondition{
			ID:          raw.Weather[0].ID,
			Main:        *raw.Weather[0].Main,
			Description: *raw.Weather[0].Description,
			Icon:        raw.Weather[0].Icon,
		},
		Sunrise:  time.Unix(*raw.Sys.Sunrise, 0),
		Sunset:   time.Unix(*raw.Sys.Sunset, 0),
		DateTime: time.Unix(raw.Dt, 0),
		Timezone: raw.Timezone,
	}
	if raw.Rain != nil {
		w.Rain = raw.Rain.OneHour
	}
	if raw.Snow != nil {
		w.Snow = raw.Snow.OneHour
	}
	return w, nil
}

// FetchForecast は5日間・3時間ごとの予報を、上流の応答のまま返す（Next も整形せずに返している）。
// 確かめるのは list が配列であることだけで、中身は読まない。
func (c *WeatherClient) FetchForecast(ctx context.Context, lat, lon float64, units string) (json.RawMessage, error) {
	var raw json.RawMessage
	if err := c.fetch.getJSON(ctx, c.url("/data/2.5/forecast", lat, lon, units), &raw); err != nil {
		return nil, fmt.Errorf("openweathermap forecast: %w", err)
	}
	var shape struct {
		List []json.RawMessage `json:"list"`
	}
	if err := decode(raw, &shape); err != nil {
		return nil, fmt.Errorf("openweathermap forecast: %w", err)
	}
	if shape.List == nil {
		return nil, fmt.Errorf("openweathermap forecast: %w", missingFieldError("list"))
	}
	return raw, nil
}

func orDefault(p *float64, def float64) float64 {
	if p == nil {
		return def
	}
	return *p
}
