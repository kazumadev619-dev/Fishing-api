package external

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kazumadev619-dev/fishing-api/internal/domain"
	"github.com/kazumadev619-dev/fishing-api/internal/domain/entity"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const geocodeOKBody = `{"status":"OK","results":[
 {"place_id":"p1","formatted_address":"日本、静岡県静岡市","geometry":{"location":{"lat":34.9769,"lng":138.3831},"location_type":"APPROXIMATE"},
  "address_components":[
   {"long_name":"追手町","short_name":"追手町","types":["route"]},
   {"long_name":"静岡市","short_name":"静岡市","types":["locality","political"]},
   {"long_name":"静岡県","short_name":"静岡県","types":["administrative_area_level_1","political"]},
   {"long_name":"日本","short_name":"JP","types":["country","political"]}]},
 {"place_id":"p2","formatted_address":"2件目","geometry":{"location":{"lat":1,"lng":2},"location_type":"ROOFTOP"},"address_components":[]}]}`

func mapsClientFor(t *testing.T, body string) *MapsClient {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/maps/api/geocode/json", r.URL.Path)
		// Next と同じクエリ（address・language・key）だけを送る。
		assert.Equal(t, "address=%E9%9D%99%E5%B2%A1&key=test-key&language=ja", r.URL.RawQuery)
		_, err := io.WriteString(w, body)
		assert.NoError(t, err)
	}))
	t.Cleanup(server.Close)
	return newMapsClientWithHTTPClient("test-key", server.URL, &http.Client{})
}

func TestMapsClient_SearchLocations(t *testing.T) {
	results, err := mapsClientFor(t, geocodeOKBody).SearchLocations(context.Background(), "静岡", 1)
	require.NoError(t, err)
	assert.Equal(t, []*entity.LocationSearchResult{{
		PlaceID: "p1", FormattedAddress: "日本、静岡県静岡市", Latitude: 34.9769, Longitude: 138.3831, LocationType: "APPROXIMATE",
		AddressComponents: entity.AddressComponents{Country: "JP", Prefecture: "静岡県", City: "静岡市", Street: "追手町"},
	}}, results)

	empty, err := mapsClientFor(t, `{"status":"ZERO_RESULTS","results":[]}`).SearchLocations(context.Background(), "静岡", 10)
	require.NoError(t, err)
	assert.NotNil(t, empty)
	assert.Empty(t, empty)
}

// 200 の本文の status で来る失敗。どれもやり直さず、ログで見分けられるよう status の名前をエラー文に残す。
func TestMapsClient_StatusErrors(t *testing.T) {
	tests := []struct {
		status    string
		kind      domain.UpstreamErrorKind
		retryable bool
	}{
		{"OVER_QUERY_LIMIT", domain.UpstreamRateLimited, false},
		{"REQUEST_DENIED", domain.UpstreamClientError, false},
		{"INVALID_REQUEST", domain.UpstreamClientError, false},
		{"OVER_DAILY_LIMIT", domain.UpstreamClientError, false},
		{"UNKNOWN_ERROR", domain.UpstreamServerError, true},
	}
	for _, tt := range tests {
		t.Run(tt.status, func(t *testing.T) {
			_, err := mapsClientFor(t, `{"status":"`+tt.status+`","results":[]}`).SearchLocations(context.Background(), "静岡", 10)
			var ue *domain.UpstreamError
			require.ErrorAs(t, err, &ue)
			assert.Equal(t, tt.kind, ue.Kind)
			assert.Equal(t, tt.retryable, ue.Retryable)
			assert.ErrorContains(t, err, "maps API: ")
			assert.ErrorContains(t, err, "geocoding status "+tt.status)
		})
	}
}
