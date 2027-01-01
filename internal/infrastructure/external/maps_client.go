package external

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"net/url"

	"github.com/kazumadev619-dev/fishing-api/internal/domain"
	"github.com/kazumadev619-dev/fishing-api/internal/domain/entity"
)

type MapsClient struct {
	apiKey  string
	baseURL string
	fetch   *fetcher
}

// NewMapsClient は baseURL につなぐクライアントを返す。空なら本番につなぐ。
func NewMapsClient(apiKey, baseURL string) *MapsClient {
	return newMapsClientWithHTTPClient(apiKey, cmp.Or(baseURL, "https://maps.googleapis.com"), newHTTPClient(baseURL))
}

func newMapsClientWithHTTPClient(apiKey, baseURL string, httpClient *http.Client) *MapsClient {
	return &MapsClient{apiKey: apiKey, baseURL: baseURL, fetch: newFetcher(httpClient)}
}

type geocodeResponse struct {
	Results []struct {
		PlaceID          *string `json:"place_id"`
		Name             string  `json:"name"`
		FormattedAddress *string `json:"formatted_address"`
		Geometry         struct {
			Location struct {
				Lat *float64 `json:"lat"`
				Lng *float64 `json:"lng"`
			} `json:"location"`
			LocationType string `json:"location_type"`
		} `json:"geometry"`
		AddressComponents []struct {
			LongName  string   `json:"long_name"`
			ShortName string   `json:"short_name"`
			Types     []string `json:"types"`
		} `json:"address_components"`
	} `json:"results"`
	Status *string `json:"status"`
}

// check は status と、返す limit 件までの必須の項目を確かめる（ADR-014 の4節）。返さない件は確かめない。
func (d *geocodeResponse) check(limit int) error {
	if d.Status == nil {
		return missingFieldError("status")
	}
	switch *d.Status {
	case "OK":
		if d.Results == nil {
			return missingFieldError("results")
		}
	case "ZERO_RESULTS": // results は無くてもよい。あれば下で確かめる
	default:
		return geocodeError(*d.Status)
	}
	for _, r := range d.Results[:min(len(d.Results), limit)] {
		switch {
		case r.PlaceID == nil:
			return missingFieldError("results.place_id")
		case r.FormattedAddress == nil:
			return missingFieldError("results.formatted_address")
		case r.Geometry.Location.Lat == nil:
			return missingFieldError("results.geometry.location.lat")
		case r.Geometry.Location.Lng == nil:
			return missingFieldError("results.geometry.location.lng")
		}
	}
	return nil
}

func (c *MapsClient) SearchLocations(ctx context.Context, query string, limit int) ([]*entity.LocationSearchResult, error) {
	params := url.Values{}
	params.Set("address", query)
	params.Set("key", c.apiKey)
	params.Set("language", "ja")

	apiURL := fmt.Sprintf("%s/maps/api/geocode/json?%s", c.baseURL, params.Encode())

	// 注意: URL には API キー (`key=...`) と検索語 (`address=...`) が入るので、ログにもエラーにも含めない（getJSON が外す）。
	var data geocodeResponse
	if err := c.fetch.getJSON(ctx, apiURL, &data); err != nil {
		return nil, fmt.Errorf("maps API: %w", err)
	}

	if err := data.check(limit); err != nil {
		return nil, fmt.Errorf("maps API: %w", err)
	}

	returned := data.Results[:min(len(data.Results), limit)] // check で確かめた件だけ
	results := make([]*entity.LocationSearchResult, 0, len(returned))
	for _, r := range returned {
		result := &entity.LocationSearchResult{
			PlaceID:          *r.PlaceID,
			Name:             r.Name,
			FormattedAddress: *r.FormattedAddress,
			Latitude:         *r.Geometry.Location.Lat,
			Longitude:        *r.Geometry.Location.Lng,
			LocationType:     r.Geometry.LocationType,
		}
		a := &result.AddressComponents
		for _, comp := range r.AddressComponents {
			for _, t := range comp.Types {
				switch t {
				case "country":
					a.Country = comp.ShortName
				case "administrative_area_level_1":
					a.Prefecture = comp.LongName
				case "locality", "administrative_area_level_2":
					a.City = comp.LongName
				case "route", "street_address":
					a.Street = comp.LongName
				}
			}
		}
		results = append(results, result)
	}
	return results, nil
}

// geocodeError は Geocoding の status を分類する（Next の createGeocodingApiError と同じ）。
// OVER_QUERY_LIMIT と OVER_DAILY_LIMIT は、回数の上限のほか、キーや課金の誤りでも返り、status では見分けられない（https://developers.google.com/maps/faq）。
// error_message は検索語を含みうるので、読まない。
func geocodeError(status string) *domain.UpstreamError {
	err := fmt.Errorf("geocoding status %s", status)
	switch status {
	case "OVER_QUERY_LIMIT", "OVER_DAILY_LIMIT":
		return &domain.UpstreamError{Kind: domain.UpstreamRateLimited, Err: err}
	case "REQUEST_DENIED", "INVALID_REQUEST":
		return &domain.UpstreamError{Kind: domain.UpstreamClientError, Err: err}
	default:
		return domain.NewInvalidUpstreamResponse("%w", err)
	}
}
