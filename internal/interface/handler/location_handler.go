package handler

import (
	"context"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/kazumadev619-dev/fishing-api/internal/domain/entity"
	"github.com/kazumadev619-dev/fishing-api/internal/interface/openapi"
)

type LocationSearcher interface {
	Search(ctx context.Context, query string, limit int) ([]*entity.LocationSearchResult, bool, error)
}

type LocationHandler struct {
	usecase       LocationSearcher
	apiConfigured bool // Google Maps のキーが設定されているか
}

func NewLocationHandler(uc LocationSearcher, apiConfigured bool) *LocationHandler {
	return &LocationHandler{usecase: uc, apiConfigured: apiConfigured}
}

const (
	defaultSearchLimit = 10
	maxSearchLimit     = 50
)

var limitRegex = regexp.MustCompile(`^[0-9]+$`)

func searchBadRequest(msg string) openapi.SearchLocations400JSONResponse {
	status := http.StatusBadRequest
	return openapi.SearchLocations400JSONResponse{ErrorJSONResponse: openapi.ErrorJSONResponse{Error: msg, Status: &status}}
}

func searchNotConfigured(ctx context.Context) openapi.SearchLocations503JSONResponse {
	slog.ErrorContext(ctx, "GOOGLE_MAPS_API_KEY is not configured")
	code := openapi.APINOTCONFIGURED
	status := http.StatusServiceUnavailable
	return openapi.SearchLocations503JSONResponse{Error: "Location search is not configured", Code: &code, Status: &status}
}

// searchQuery は q と limit を Next と同じ順と文言で確かめる。正しければ errMsg は空。
func searchQuery(q, limitParam string) (limit int, errMsg string) {
	// JavaScript の length と同じく UTF-16 の単位で数える。
	length := len(utf16.Encode([]rune(q)))
	switch {
	case q == "":
		return 0, "Missing required parameter: q"
	case length < 2:
		return 0, "Search query must be at least 2 characters"
	case length > 200:
		return 0, "Search query must be less than 200 characters"
	case strings.ContainsFunc(q, func(r rune) bool { return r < 0x20 || r == 0x7f }):
		return 0, "Search query contains invalid characters"
	case limitParam == "":
		return defaultSearchLimit, ""
	case !limitRegex.MatchString(limitParam):
		return 0, "Invalid limit parameter. Must be a positive number."
	}
	// 数字だけなので、失敗は桁あふれだけで、そのとき Atoi は int の最大値を返す。
	n, _ := strconv.Atoi(limitParam) //nolint:errcheck // 上の行のとおり
	if n < 1 {
		return 0, "Limit must be at least 1"
	}
	return min(n, maxSearchLimit), ""
}

func (h *LocationHandler) SearchLocations(ctx context.Context, req openapi.SearchLocationsRequestObject) (openapi.SearchLocationsResponseObject, error) {
	reqCtx, path := requestContext(ctx)

	// Next と同じく、クエリの検証より前に確かめる。
	if !h.apiConfigured {
		return searchNotConfigured(reqCtx), nil
	}

	var limitParam string
	if req.Params.Limit != nil {
		limitParam = *req.Params.Limit
	}
	limit, errMsg := searchQuery(req.Params.Q, limitParam)
	if errMsg != "" {
		return searchBadRequest(errMsg), nil
	}

	results, fromCache, err := h.usecase.Search(reqCtx, req.Params.Q, limit)
	if err != nil {
		return searchError(reqCtx, path, err), nil
	}

	// private にする。認証が要るルートなので、共有キャッシュに保存させない（Next と同じ）。
	cacheControl := "private, max-age=300"
	if fromCache {
		cacheControl = "private, max-age=3600"
	}
	data := make([]openapi.LocationSearchResult, len(results))
	for i, r := range results {
		data[i] = toLocationSearchResult(r)
	}
	return openapi.SearchLocations200JSONResponse{
		Body: openapi.LocationSearchResponse{
			Status: openapi.LocationSearchResponseStatusN200,
			Data:   data,
			Meta: openapi.LocationSearchMeta{
				Query: req.Params.Q, Count: len(data), FromCache: fromCache, FetchedAt: isoTime(time.Now()),
			},
		},
		Headers: openapi.SearchLocations200ResponseHeaders{CacheControl: cacheControl},
	}, nil
}

func searchError(ctx context.Context, path string, err error) openapi.SearchLocationsResponseObject {
	if status, resp, ok := classifyError(ctx, path, err); ok {
		if status == http.StatusGatewayTimeout {
			return openapi.SearchLocations504JSONResponse(resp)
		}
		return openapi.SearchLocations502JSONResponse(resp)
	}
	slog.ErrorContext(ctx, "Location search API error", "error", err)
	status := http.StatusInternalServerError
	return openapi.SearchLocations500JSONResponse{Error: "Failed to search locations", Status: &status}
}

func toLocationSearchResult(r *entity.LocationSearchResult) openapi.LocationSearchResult {
	a := r.AddressComponents
	return openapi.LocationSearchResult{
		PlaceId:          r.PlaceID,
		Name:             nonEmpty(r.Name),
		FormattedAddress: r.FormattedAddress,
		Latitude:         r.Latitude,
		Longitude:        r.Longitude,
		AddressComponents: openapi.LocationAddressComponents{
			Country: nonEmpty(a.Country), Prefecture: nonEmpty(a.Prefecture), City: nonEmpty(a.City), Street: nonEmpty(a.Street),
		},
		LocationType: r.LocationType,
	}
}

// nonEmpty は空の項目をキーごと落とすために nil にする。
func nonEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
