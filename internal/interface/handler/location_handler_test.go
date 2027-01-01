package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/kazumadev619-dev/fishing-api/internal/domain"
	"github.com/kazumadev619-dev/fishing-api/internal/domain/entity"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubSearcher struct {
	results   []*entity.LocationSearchResult
	fromCache bool
	err       error
	query     string
	limit     int
	deadline  time.Time // Search が受け取った ctx の期限
}

func (s *stubSearcher) Search(ctx context.Context, query string, limit int) ([]*entity.LocationSearchResult, bool, error) {
	s.deadline, _ = ctx.Deadline()
	s.query, s.limit = query, limit
	return s.results, s.fromCache, s.err
}

func serveSearch(t *testing.T, uc *stubSearcher, rawQuery string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	RegisterOpenAPI(r, nil, nil, nil, nil, NewLocationHandler(uc))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/locations/search"+rawQuery, nil))
	assert.True(t, strings.HasPrefix(w.Header().Get("Server-Timing"), "locations-search;dur="))
	return w
}

// 期待する本文とヘッダーは Next の src/app/api/locations/search/route.ts のもの。
func TestLocationHandler_Success(t *testing.T) {
	for _, tt := range []struct {
		name         string
		fromCache    bool
		cacheControl string
	}{
		{"上流から取得", false, "private, max-age=300"},
		{"キャッシュから取得", true, "private, max-age=3600"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			uc := &stubSearcher{fromCache: tt.fromCache, results: []*entity.LocationSearchResult{{
				PlaceID: "p1", FormattedAddress: "静岡県", Latitude: 34.5, Longitude: 138.5, LocationType: "APPROXIMATE",
				AddressComponents: entity.AddressComponents{Country: "JP", Prefecture: "静岡県"},
			}}}
			w := serveSearch(t, uc, "?q="+url.QueryEscape(" 静岡,清水 "))

			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			assert.Equal(t, tt.cacheControl, w.Header().Get("Cache-Control"))
			var body map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
			meta, ok := body["meta"].(map[string]any)
			require.True(t, ok)
			assert.NotEmpty(t, meta["fetchedAt"])
			delete(meta, "fetchedAt")
			got, err := json.Marshal(body)
			require.NoError(t, err)
			fromCache, err := json.Marshal(tt.fromCache)
			require.NoError(t, err)
			assert.JSONEq(t, `{"status":200,"data":[{"place_id":"p1","formatted_address":"静岡県","latitude":34.5,"longitude":138.5,
				"address_components":{"country":"JP","prefecture":"静岡県"},"location_type":"APPROXIMATE"}],
				"meta":{"query":" 静岡,清水 ","count":1,"fromCache":`+string(fromCache)+`}}`, string(got))
			assert.Equal(t, " 静岡,清水 ", uc.query)
			assert.Equal(t, 10, uc.limit)
		})
	}
}

func TestLocationHandler_Limit(t *testing.T) {
	for raw, want := range map[string]int{
		"": 10, "&limit=": 10, "&limit=1": 1, "&limit=50": 50, "&limit=51": 50,
		"&limit=99999999999999999999": 50, "&limit=007": 7, "&limit=3&limit=4": 3,
	} {
		name := raw
		if name == "" {
			name = "default"
		}
		t.Run(name, func(t *testing.T) {
			uc := &stubSearcher{}
			w := serveSearch(t, uc, "?q=ab"+raw)
			assert.Equal(t, http.StatusOK, w.Code)
			assert.Equal(t, want, uc.limit)
			assert.Contains(t, w.Body.String(), `"data":[]`)
		})
	}
}

// 文字数は JavaScript の length と同じ UTF-16 の単位で数える（𠮷 は2）。
func TestLocationHandler_QueryLength(t *testing.T) {
	for name, q := range map[string]string{
		"サロゲートペア1文字": "𠮷", "日本語200文字": strings.Repeat("海", 200), "サロゲートペア100文字": strings.Repeat("𠮷", 100),
	} {
		t.Run(name, func(t *testing.T) {
			w := serveSearch(t, &stubSearcher{}, "?q="+url.QueryEscape(q))
			assert.Equal(t, http.StatusOK, w.Code)
		})
	}
}

func TestLocationHandler_BadRequest(t *testing.T) {
	const tooShort, tooLong = "Search query must be at least 2 characters", "Search query must be less than 200 characters"
	const badChar, badLimit = "Search query contains invalid characters", "Invalid limit parameter. Must be a positive number."
	tests := []struct {
		name string
		raw  string
		want string
	}{
		{"qなし", "", "Missing required parameter: q"},
		{"qが空", "?q=", "Missing required parameter: q"},
		{"ASCII1文字", "?q=a", tooShort},
		{"日本語1文字", "?q=%E6%B5%B7", tooShort},
		{"ASCII201文字", "?q=" + strings.Repeat("a", 201), tooLong},
		{"サロゲートペア101文字", "?q=" + url.QueryEscape(strings.Repeat("𠮷", 101)), tooLong},
		{"NUL文字", "?q=ab%00", badChar},
		{"改行文字", "?q=ab%0A", badChar},
		{"DEL文字", "?q=ab%7F", badChar},
		{"limit非数字", "?q=ab&limit=abc", badLimit},
		{"limit負数", "?q=ab&limit=-1", badLimit},
		{"limit符号付き", "?q=ab&limit=%2B1", badLimit},
		{"limit0", "?q=ab&limit=0", "Limit must be at least 1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := serveSearch(t, &stubSearcher{}, tt.raw)
			assert.Equal(t, http.StatusBadRequest, w.Code)
			body, err := json.Marshal(map[string]any{"error": tt.want, "status": 400})
			require.NoError(t, err)
			assert.JSONEq(t, string(body), w.Body.String())
		})
	}
}

func TestLocationHandler_Failures(t *testing.T) {
	for _, tt := range []struct {
		name   string
		err    error
		status int
		body   string
	}{
		{"想定外エラーは500", errors.New("secret detail"), http.StatusInternalServerError, `{"error":"Failed to search locations","status":500}`},
		{
			"上流にキーや送り方を断られたら500",
			&domain.UpstreamError{Kind: domain.UpstreamClientError}, http.StatusInternalServerError,
			`{"error":"一時的に利用できません。時間をおいて再度お試しください。","code":"CLIENT_ERROR","retryable":false}`,
		},
		{
			"タイムアウトは504",
			&domain.UpstreamError{Kind: domain.UpstreamTimeout, Retryable: true}, http.StatusGatewayTimeout,
			`{"error":"通信がタイムアウトしました。インターネット接続を確認して、もう一度お試しください。","code":"TIMEOUT","retryable":true}`,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := serveSearch(t, &stubSearcher{err: tt.err}, "?q=ab")
			assert.Equal(t, tt.status, w.Code)
			assert.JSONEq(t, tt.body, w.Body.String())
			assert.Empty(t, w.Header().Get("Cache-Control"))
		})
	}
}
