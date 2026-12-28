package problem

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace"
)

const aboutBlank = "about:blank"

// want は FishingConditionsApp の ADR-014「失敗の種類の一覧」の写し。
var want = map[Kind]row{
	BadRequest:            {400, aboutBlank, "Bad Request", Domain},
	validation:            {422, "/problems/validation", "Validation Failed", Domain},
	FavoritesLimit:        {422, "/problems/favorites-limit", "Favorites Limit Reached", Domain},
	alreadyFavorited:      {409, "/problems/already-favorited", "Already Favorited", Domain},
	NotFound:              {404, aboutBlank, "Not Found", Domain},
	MethodNotAllowed:      {405, aboutBlank, "Method Not Allowed", Domain},
	ContentTooLarge:       {413, aboutBlank, "Request Entity Too Large", Domain},
	RateLimited:           {429, aboutBlank, "Too Many Requests", Domain},
	UpstreamTimeout:       {504, aboutBlank, "Gateway Timeout", Transient},
	UpstreamFailed:        {502, aboutBlank, "Bad Gateway", Transient},
	UpstreamUnreadable:    {502, aboutBlank, "Bad Gateway", Transient},
	UpstreamRateLimited:   {503, aboutBlank, "Service Unavailable", Transient},
	DBUnavailable:         {503, aboutBlank, "Service Unavailable", Transient},
	UpstreamRejected:      {500, aboutBlank, "Internal Server Error", Unexpected},
	UpstreamInvalidShape:  {500, aboutBlank, "Internal Server Error", Unexpected},
	InternalTokenMismatch: {401, aboutBlank, "Unauthorized", Unexpected},
	Internal:              {500, aboutBlank, "Internal Server Error", Unexpected},
}

var (
	locID = uuid.MustParse("22222222-2222-2222-2222-222222222222")
	ctx   = context.Background()
)

func build(k Kind) *Problem {
	switch k {
	case validation:
		return Validation(ctx, FieldError{Parameter: "lat", Detail: "lat is out of range"})
	case alreadyFavorited:
		return AlreadyFavorited(ctx, locID)
	default:
		return New(ctx, k)
	}
}

func write(t *testing.T, p *Problem) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	require.NoError(t, p.Write(w))
	return w
}

func decode(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &m))
	return m
}

func TestTable_ADR014の全行(t *testing.T) {
	require.Len(t, want, int(kindCount), "表の行を足したら want も足す")
	for k, r := range want {
		p := build(k)
		assert.Equal(t, r, table[k], "kind %d", k)
		w := write(t, p)
		m := decode(t, w)
		assert.Equal(t, r.status, w.Code, "kind %d", k)
		assert.EqualValues(t, r.status, m["status"])
		assert.Equal(t, r.typ, m["type"])
		assert.Equal(t, r.title, m["title"])
		assert.Equal(t, "application/problem+json", w.Header().Get("Content-Type"))
	}
}

func TestTitle_about_blankならStatusTextと同じ(t *testing.T) {
	for k, r := range want {
		if r.typ == aboutBlank {
			assert.Equal(t, http.StatusText(r.status), r.title, "kind %d", k)
		}
	}
}

func TestBody_全行がOpenAPIのProblemに合う(t *testing.T) {
	doc, err := openapi3.NewLoader().LoadFromFile("../../../api/openapi.yaml")
	require.NoError(t, err)
	schema := doc.Components.Schemas["Problem"]
	require.NotNil(t, schema)
	for k := range want {
		assert.NoError(t, schema.Value.VisitJSON(decode(t, write(t, build(k)))), "kind %d", k)
	}
}

func TestKind_表の外の値はInternalになる(t *testing.T) {
	for _, k := range []Kind{-1, kindCount, 99, validation, alreadyFavorited} {
		w := write(t, New(ctx, k))
		assert.Equal(t, 500, w.Code, "kind %d", k)
		m := decode(t, w)
		assert.NotContains(t, m, "errors")
		assert.NotContains(t, m, "locationId")
	}
}

func TestInstance_スパンがあればそのtrace_id(t *testing.T) {
	tid := trace.TraceID{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
	sc := trace.NewSpanContext(trace.SpanContextConfig{TraceID: tid, SpanID: trace.SpanID{1}, TraceFlags: trace.FlagsSampled})
	c := trace.ContextWithSpanContext(ctx, sc)
	assert.Equal(t, "/errors/"+tid.String(), decode(t, write(t, New(c, Internal)))["instance"])
}

func TestInstance_スパンが無くても番号を作る(t *testing.T) {
	re := regexp.MustCompile(`^/errors/[0-9a-f]{32}$`)
	a := decode(t, write(t, New(ctx, Internal)))["instance"].(string)
	b := decode(t, write(t, New(ctx, Internal)))["instance"].(string)
	assert.Regexp(t, re, a)
	assert.NotEqual(t, a, b)
}

func TestInstance_ginのContextを渡しても要求のスパンを読む(t *testing.T) {
	tid := trace.TraceID{9, 9, 9, 9, 9, 9, 9, 9, 9, 9, 9, 9, 9, 9, 9, 9}
	sc := trace.NewSpanContext(trace.SpanContextConfig{TraceID: tid, SpanID: trace.SpanID{1}, TraceFlags: trace.FlagsSampled})
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequestWithContext(trace.ContextWithSpanContext(ctx, sc), http.MethodGet, "/", nil)
	assert.Equal(t, "/errors/"+tid.String(), decode(t, write(t, New(c, Internal)))["instance"])
}

func TestWWWAuthenticate_401の行だけに付く(t *testing.T) {
	for k, r := range want {
		got := write(t, build(k)).Header().Get("WWW-Authenticate")
		if r.status == 401 {
			assert.Equal(t, `InternalToken realm="fishing-api"`, got)
		} else {
			assert.Empty(t, got, "kind %d", k)
		}
	}
}

func TestRetryAfter_429と503で時間を渡したときだけ付く(t *testing.T) {
	assert.Equal(t, "2", write(t, New(ctx, RateLimited).WithRetryAfter(1500*time.Millisecond)).Header().Get("Retry-After"))
	assert.Equal(t, "30", write(t, New(ctx, UpstreamRateLimited).WithRetryAfter(30*time.Second)).Header().Get("Retry-After"))
	assert.Empty(t, write(t, New(ctx, DBUnavailable)).Header().Get("Retry-After"))
	assert.Empty(t, write(t, New(ctx, Internal).WithRetryAfter(time.Second)).Header().Get("Retry-After"))
}

func TestAllow_既にあるAllowを消さない(t *testing.T) {
	w := httptest.NewRecorder()
	w.Header().Set("Allow", "GET")
	require.NoError(t, New(ctx, MethodNotAllowed).Write(w))
	assert.Equal(t, "GET", w.Header().Get("Allow"))
}

func TestDetail_渡さなければ本文に無い(t *testing.T) {
	assert.NotContains(t, decode(t, write(t, New(ctx, BadRequest))), "detail")
}

func TestDetail_定数を渡せば出る(t *testing.T) {
	assert.Equal(t, "Invalid prefectureCode format", decode(t, write(t, New(ctx, BadRequest).WithDetail("Invalid prefectureCode format")))["detail"])
}

func TestErrors_validationだけに出て複数を入れられる(t *testing.T) {
	p := Validation(ctx, FieldError{"lat", "lat is out of range"}, FieldError{"lon", "lon is out of range"})
	assert.Equal(t, []any{
		map[string]any{"parameter": "lat", "detail": "lat is out of range"},
		map[string]any{"parameter": "lon", "detail": "lon is out of range"},
	}, decode(t, write(t, p))["errors"])
	for k := range want {
		if k != validation {
			assert.NotContains(t, decode(t, write(t, build(k))), "errors", "kind %d", k)
		}
	}
}

func TestLocationId_already_favoritedだけに出る(t *testing.T) {
	assert.Equal(t, locID.String(), decode(t, write(t, AlreadyFavorited(ctx, locID)))["locationId"])
	for k := range want {
		if k != alreadyFavorited {
			assert.NotContains(t, decode(t, write(t, build(k))), "locationId", "kind %d", k)
		}
	}
}

func TestZeroValue_入れ忘れは500のInternalになる(t *testing.T) {
	var k Kind
	w := write(t, New(ctx, k))
	assert.Equal(t, 500, w.Code)
	assert.EqualValues(t, want[Internal].status, decode(t, w)["status"])
	w = write(t, &Problem{})
	assert.Equal(t, 500, w.Code)
	assert.Equal(t, want[Internal].title, decode(t, w)["title"])
}
