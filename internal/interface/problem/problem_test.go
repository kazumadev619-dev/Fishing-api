package problem

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/token"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace"
)

const (
	aboutBlank   = "about:blank"
	wantInstance = "/errors/0102030405060708090a0b0c0d0e0f10"
	instanceRe   = `^/errors/[0-9a-f]{32}$`
)

var locID = uuid.MustParse("22222222-2222-2222-2222-222222222222")

// tracedContext は instance が wantInstance になる ctx を返す。
func tracedContext(t *testing.T) context.Context {
	t.Helper()
	return trace.ContextWithSpanContext(t.Context(), trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: trace.TraceID{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16},
		SpanID:  trace.SpanID{1},
	}))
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

// 期待値は FishingConditionsApp の ADR-014「失敗の種類の一覧」の写し。
func TestNew(t *testing.T) {
	tests := []struct {
		name   string
		kind   Kind
		status int
		typ    string
		title  string
	}{
		{"入力を読み取れない", BadRequest, 400, aboutBlank, "Bad Request"},
		{"お気に入りの件数の上限", FavoritesLimit, 422, "/problems/favorites-limit", "Favorites Limit Reached"},
		{"見つからない", NotFound, 404, aboutBlank, "Not Found"},
		{"使えないメソッド", MethodNotAllowed, 405, aboutBlank, "Method Not Allowed"},
		{"大きすぎる", ContentTooLarge, 413, aboutBlank, "Request Entity Too Large"},
		{"このアプリの回数制限", RateLimited, 429, aboutBlank, "Too Many Requests"},
		{"外部サービスの時間切れ", UpstreamTimeout, 504, aboutBlank, "Gateway Timeout"},
		{"外部サービスの故障", UpstreamFailed, 502, aboutBlank, "Bad Gateway"},
		{"外部サービスの応答を読めない", UpstreamUnreadable, 502, aboutBlank, "Bad Gateway"},
		{"外部サービスの回数の上限", UpstreamRateLimited, 503, aboutBlank, "Service Unavailable"},
		{"DB につながらない", DBUnavailable, 503, aboutBlank, "Service Unavailable"},
		{"外部サービスに断られた", UpstreamRejected, 500, aboutBlank, "Internal Server Error"},
		{"外部サービスの JSON の形が違う", UpstreamInvalidShape, 500, aboutBlank, "Internal Server Error"},
		{"内部トークンの食い違い", InternalTokenMismatch, 401, aboutBlank, "Unauthorized"},
		{"バグ", Internal, 500, aboutBlank, "Internal Server Error"},
	}
	require.Len(t, tests, len(table)-2, "Validation と AlreadyFavorited のほかは、全部 New で作れる")

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := write(t, New(tracedContext(t), tt.kind))

			assert.Equal(t, tt.status, w.Code)
			assert.JSONEq(t, fmt.Sprintf(`{"type":%q,"title":%q,"status":%d,"instance":%q}`,
				tt.typ, tt.title, tt.status, wantInstance), w.Body.String())
		})
	}
}

func TestNew_選べない種類は500になる(t *testing.T) {
	tests := []struct {
		name string
		kind Kind
	}{
		{"入れ忘れ", Kind(0)},
		{"負の値", -1},
		{"表に無い値", alreadyFavorited + 1},
		{"Validation で作る種類", validation},
		{"AlreadyFavorited で作る種類", alreadyFavorited},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := write(t, New(tracedContext(t), tt.kind))

			assert.Equal(t, 500, w.Code)
			assert.JSONEq(t, `{"type":"about:blank","title":"Internal Server Error","status":500,"instance":"`+wantInstance+`"}`, w.Body.String())
		})
	}
}

func TestValidation(t *testing.T) {
	w := write(t, Validation(tracedContext(t),
		FieldError{Parameter: "lat", Detail: "lat is out of range"},
		FieldError{Parameter: "lon", Detail: "lon is out of range"},
	))

	assert.Equal(t, 422, w.Code)
	assert.JSONEq(t, `{
		"type": "/problems/validation",
		"title": "Validation Failed",
		"status": 422,
		"instance": "`+wantInstance+`",
		"errors": [
			{"parameter": "lat", "detail": "lat is out of range"},
			{"parameter": "lon", "detail": "lon is out of range"}
		]
	}`, w.Body.String())
}

func TestAlreadyFavorited(t *testing.T) {
	w := write(t, AlreadyFavorited(tracedContext(t), locID))

	assert.Equal(t, 409, w.Code)
	assert.JSONEq(t, `{
		"type": "/problems/already-favorited",
		"title": "Already Favorited",
		"status": 409,
		"instance": "`+wantInstance+`",
		"locationId": "22222222-2222-2222-2222-222222222222"
	}`, w.Body.String())
}

func TestWithDetail(t *testing.T) {
	w := write(t, New(t.Context(), BadRequest).WithDetail("Invalid prefectureCode format"))

	assert.Equal(t, "Invalid prefectureCode format", decode(t, w)["detail"])
}

// 外から名前を書けない型で受けるので、err.Error() の変数を渡せない。string や公開の型に変えると渡せてしまう。
func TestDetail_文字列の変数を渡せない型で受ける(t *testing.T) {
	field, ok := reflect.TypeFor[FieldError]().FieldByName("Detail")
	require.True(t, ok)
	tests := []struct {
		name string
		typ  reflect.Type
	}{
		{"FieldError.Detail", field.Type},
		{"WithDetail の引数", reflect.TypeOf((*Problem).WithDetail).In(1)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.NotEmpty(t, tt.typ.PkgPath(), "このパッケージで作った型")
			assert.False(t, token.IsExported(tt.typ.Name()), "公開しない型")
		})
	}
}

func TestInstance(t *testing.T) {
	t.Run("gin.Context を渡しても要求の trace_id を使う", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequestWithContext(tracedContext(t), http.MethodGet, "/", nil)

		assert.Equal(t, wantInstance, decode(t, write(t, New(c, Internal)))["instance"])
	})

	t.Run("要求の無い gin.Context でも番号を作る", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())

		assert.Regexp(t, instanceRe, decode(t, write(t, New(c, Internal)))["instance"])
	})

	t.Run("スパンが無ければ毎回ちがう番号を作る", func(t *testing.T) {
		a := decode(t, write(t, New(t.Context(), Internal)))["instance"]
		b := decode(t, write(t, New(t.Context(), Internal)))["instance"]

		assert.Regexp(t, instanceRe, a)
		assert.NotEqual(t, a, b)
	})

	t.Run("New を通さない Problem でも番号を作る", func(t *testing.T) {
		w := write(t, &Problem{})

		assert.Equal(t, 500, w.Code)
		assert.Regexp(t, instanceRe, decode(t, w)["instance"])
	})
}

func TestWrite_RetryAfter(t *testing.T) {
	tests := []struct {
		name string
		kind Kind
		wait time.Duration
		want string
	}{
		{"429 は秒に切り上げる", RateLimited, 1100 * time.Millisecond, "2"},
		{"時間が無ければ付かない", DBUnavailable, 0, ""},
		{"負の時間なら付かない", DBUnavailable, -time.Second, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := write(t, New(t.Context(), tt.kind).WithRetryAfter(tt.wait))

			assert.Equal(t, tt.want, w.Result().Header.Get("Retry-After"))
		})
	}
}

// w.Header() は送ったあとの変更も見えてしまうので、実際に送られた w.Result() を比べる。
func TestWrite_種類ごとに送るヘッダー(t *testing.T) {
	for k := range table {
		t.Run(fmt.Sprintf("kind=%d", k), func(t *testing.T) {
			want := http.Header{"Content-Type": {"application/problem+json"}}
			switch k {
			case RateLimited, UpstreamRateLimited, DBUnavailable:
				want.Set("Retry-After", "1")
			case InternalTokenMismatch:
				want.Set("WWW-Authenticate", `InternalToken realm="fishing-api"`)
			default:
			}

			w := write(t, (&Problem{kind: k}).WithRetryAfter(time.Second))

			assert.Equal(t, want, w.Result().Header)
		})
	}
}

func TestWrite_既にあるヘッダーを消さない(t *testing.T) {
	w := httptest.NewRecorder()
	w.Header().Set("Allow", "GET")

	require.NoError(t, New(t.Context(), MethodNotAllowed).Write(w))

	assert.Equal(t, "GET", w.Result().Header.Get("Allow"))
}

var errBroken = errors.New("broken")

type brokenWriter struct{ *httptest.ResponseRecorder }

func (brokenWriter) Write([]byte) (int, error) { return 0, errBroken }

func TestWrite_本文の書き込みの失敗を返す(t *testing.T) {
	err := New(t.Context(), Internal).Write(brokenWriter{httptest.NewRecorder()})

	assert.ErrorIs(t, err, errBroken)
}

func TestWrite_本文がOpenAPIのProblemに合う(t *testing.T) {
	doc, err := openapi3.NewLoader().LoadFromFile("../../../api/openapi.yaml")
	require.NoError(t, err)
	schema := doc.Components.Schemas["Problem"]
	require.NotNil(t, schema)

	tests := []struct {
		name string
		p    *Problem
	}{
		{"必須の項目だけ", New(t.Context(), Internal)},
		{"detail がある", New(t.Context(), BadRequest).WithDetail("Invalid prefectureCode format")},
		{"errors がある", Validation(t.Context(), FieldError{Parameter: "lat", Detail: "lat is out of range"})},
		{"locationId がある", AlreadyFavorited(t.Context(), locID)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.NoError(t, schema.Value.VisitJSON(decode(t, write(t, tt.p))))
		})
	}
}

// 分類は応答に出ないので、表を直接見る。種類の抜けは lint（exhaustive）が止める。
func TestClass(t *testing.T) {
	want := map[Kind]Class{
		BadRequest:            Domain,
		validation:            Domain,
		FavoritesLimit:        Domain,
		alreadyFavorited:      Domain,
		NotFound:              Domain,
		MethodNotAllowed:      Domain,
		ContentTooLarge:       Domain,
		RateLimited:           Domain,
		UpstreamTimeout:       Transient,
		UpstreamFailed:        Transient,
		UpstreamUnreadable:    Transient,
		UpstreamRateLimited:   Transient,
		DBUnavailable:         Transient,
		UpstreamRejected:      Unexpected,
		UpstreamInvalidShape:  Unexpected,
		InternalTokenMismatch: Unexpected,
		Internal:              Unexpected,
	}
	for k, class := range want {
		assert.Equal(t, class, table[k].class, "kind %d", k)
	}
}
