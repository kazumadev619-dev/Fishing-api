package external

import (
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

func NewMapsClient(apiKey string) *MapsClient {
	return &MapsClient{
		apiKey:  apiKey,
		baseURL: "https://maps.googleapis.com",
		fetch:   newFetcher(&http.Client{}),
	}
}

func newMapsClientWithHTTPClient(apiKey, baseURL string, httpClient *http.Client) *MapsClient {
	return &MapsClient{apiKey: apiKey, baseURL: baseURL, fetch: newFetcher(httpClient)}
}

type geocodeResponse struct {
	Results []struct {
		PlaceID          string `json:"place_id"`
		Name             string `json:"name"`
		FormattedAddress string `json:"formatted_address"`
		Geometry         struct {
			Location struct {
				Lat float64 `json:"lat"`
				Lng float64 `json:"lng"`
			} `json:"location"`
			LocationType string `json:"location_type"`
		} `json:"geometry"`
		AddressComponents []struct {
			LongName  string   `json:"long_name"`
			ShortName string   `json:"short_name"`
			Types     []string `json:"types"`
		} `json:"address_components"`
	} `json:"results"`
	Status       string `json:"status"`
	ErrorMessage string `json:"error_message"`
}

func (c *MapsClient) SearchLocations(ctx context.Context, query string, limit int) ([]*entity.LocationSearchResult, error) {
	params := url.Values{}
	params.Set("address", query)
	params.Set("key", c.apiKey)
	params.Set("language", "ja")

	apiURL := fmt.Sprintf("%s/maps/api/geocode/json?%s", c.baseURL, params.Encode())

	// 注意: URL には API キー (`key=...`) が入るので、ログにもエラーにも含めない（getJSON が外す）。
	var data geocodeResponse
	if err := c.fetch.getJSON(ctx, apiURL, &data); err != nil {
		return nil, fmt.Errorf("maps API: %w", err)
	}

	if data.Status != "OK" && data.Status != "ZERO_RESULTS" {
		return nil, fmt.Errorf("maps API: %w", geocodeError(data.Status, data.ErrorMessage))
	}

	results := make([]*entity.LocationSearchResult, 0, min(len(data.Results), limit))
	for _, r := range data.Results[:min(len(data.Results), limit)] {
		result := &entity.LocationSearchResult{
			PlaceID:          r.PlaceID,
			Name:             r.Name,
			FormattedAddress: r.FormattedAddress,
			Latitude:         r.Geometry.Location.Lat,
			Longitude:        r.Geometry.Location.Lng,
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
func geocodeError(status, message string) *domain.UpstreamError {
	err := fmt.Errorf("geocoding status %s: %s", status, message)
	switch status {
	case "OVER_QUERY_LIMIT":
		return &domain.UpstreamError{Kind: domain.UpstreamRateLimited, Err: err}
	case "REQUEST_DENIED", "INVALID_REQUEST":
		return &domain.UpstreamError{Kind: domain.UpstreamClientError, Err: err}
	default:
		return domain.NewInvalidUpstreamResponse("%w", err)
	}
}
