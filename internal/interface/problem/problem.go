// Package problem は、エラーの応答（RFC 9457）を作る唯一の場所。
// 決まりは FishingConditionsApp の ADR-014 にある。
// https://github.com/kazumadev619-dev/FishingConditionsApp/blob/develop/docs/adr/014-error-response-contract.md
package problem

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel/trace"
)

// Class は ADR-014 の3分類。
type Class int

const (
	Domain     Class = iota // ① 利用者が直せる
	Transient               // ② 時間がたてば回復する
	Unexpected              // ③ 開発者の対応が要る
)

// Kind は失敗の種類で、ADR-014 の表の1行にあたる。
// 呼ぶ側はステータス・type・題名を渡せず、Kind だけを選ぶ。
// 「未ログイン」の 401 は表に無い。認証を Go に移すときに、値と一緒に足す。
type Kind int

const (
	Internal Kind = iota // 0 の値。種類の入れ忘れが 400 ではなく、③ の 500 になる
	BadRequest
	FavoritesLimit
	NotFound
	MethodNotAllowed
	ContentTooLarge
	RateLimited
	UpstreamTimeout
	UpstreamFailed
	UpstreamUnreadable
	UpstreamRateLimited
	DBUnavailable
	UpstreamRejected
	UpstreamInvalidShape
	InternalTokenMismatch
	// 以下は専用の欄が要るので、Validation・AlreadyFavorited からだけ作る。
	validation
	alreadyFavorited
	kindCount
)

type row struct {
	status int
	typ    string
	title  string
	class  Class
}

// table は ADR-014 の「失敗の種類の一覧」。添字が Kind。
var table = [kindCount]row{
	BadRequest:            {http.StatusBadRequest, "about:blank", "Bad Request", Domain},
	validation:            {http.StatusUnprocessableEntity, "/problems/validation", "Validation Failed", Domain},
	FavoritesLimit:        {http.StatusUnprocessableEntity, "/problems/favorites-limit", "Favorites Limit Reached", Domain},
	alreadyFavorited:      {http.StatusConflict, "/problems/already-favorited", "Already Favorited", Domain},
	NotFound:              {http.StatusNotFound, "about:blank", "Not Found", Domain},
	MethodNotAllowed:      {http.StatusMethodNotAllowed, "about:blank", "Method Not Allowed", Domain},
	ContentTooLarge:       {http.StatusRequestEntityTooLarge, "about:blank", "Request Entity Too Large", Domain},
	RateLimited:           {http.StatusTooManyRequests, "about:blank", "Too Many Requests", Domain},
	UpstreamTimeout:       {http.StatusGatewayTimeout, "about:blank", "Gateway Timeout", Transient},
	UpstreamFailed:        {http.StatusBadGateway, "about:blank", "Bad Gateway", Transient},
	UpstreamUnreadable:    {http.StatusBadGateway, "about:blank", "Bad Gateway", Transient},
	UpstreamRateLimited:   {http.StatusServiceUnavailable, "about:blank", "Service Unavailable", Transient},
	DBUnavailable:         {http.StatusServiceUnavailable, "about:blank", "Service Unavailable", Transient},
	UpstreamRejected:      {http.StatusInternalServerError, "about:blank", "Internal Server Error", Unexpected},
	UpstreamInvalidShape:  {http.StatusInternalServerError, "about:blank", "Internal Server Error", Unexpected},
	InternalTokenMismatch: {http.StatusUnauthorized, "about:blank", "Unauthorized", Unexpected},
	Internal:              {http.StatusInternalServerError, "about:blank", "Internal Server Error", Unexpected},
}

// detail は外のパッケージから名前を書けない型。err.Error() の変数をうっかり渡すことを型で防ぐ。
type detail string

// FieldError は入力の項目ごとの誤り。Parameter は要求で使う項目の名前（lat など）をそのまま入れる。
// Detail は開発者向けの定数の文で、画面には出さない。利用者が送った値そのものは入れない。
type FieldError struct {
	Parameter string `json:"parameter"`
	Detail    detail `json:"detail"`
}

// Problem は応答1つ分。New・Validation・AlreadyFavorited で作る。
type Problem struct {
	kind       Kind
	detail     detail
	instance   string
	retryAfter time.Duration
	errors     []FieldError
	locationID string
}

// New は専用の欄が要らない失敗の Problem を作る。表の外の Kind は Internal になる。
func New(ctx context.Context, k Kind) *Problem {
	if k < 0 || k >= validation {
		k = Internal
	}
	return newProblem(ctx, k)
}

// Validation は 422 の入力の誤り。誤りを1つ以上、必ず渡す。
func Validation(ctx context.Context, first FieldError, rest ...FieldError) *Problem {
	p := newProblem(ctx, validation)
	p.errors = append([]FieldError{first}, rest...)
	return p
}

// AlreadyFavorited は 409 のお気に入りの重複。
func AlreadyFavorited(ctx context.Context, locationID uuid.UUID) *Problem {
	p := newProblem(ctx, alreadyFavorited)
	p.locationID = locationID.String()
	return p
}

func newProblem(ctx context.Context, k Kind) *Problem {
	// strict の応答の書き出しは ctx を受け取らないので、instance はここで決める。
	sc := trace.SpanContextFromContext(ctx)
	if c, ok := ctx.(*gin.Context); ok && c.Request != nil {
		sc = trace.SpanContextFromContext(c.Request.Context()) //nolint:contextcheck // gin.Context は要求の ctx を別に持つ
	}
	tid := sc.TraceID()
	if !tid.IsValid() {
		_, _ = rand.Read(tid[:]) // Go 1.24 以降は失敗しない
	}
	id := tid.String()
	return &Problem{kind: k, instance: "/errors/" + id}
}

// WithDetail は補足の文を足す。文字列の定数だけを渡せる。
func (p *Problem) WithDetail(d detail) *Problem {
	p.detail = d
	return p
}

// WithRetryAfter は 429・503 のときだけ Retry-After になる。
func (p *Problem) WithRetryAfter(d time.Duration) *Problem {
	p.retryAfter = d
	return p
}

// Write は応答を書く。Allow など、すでにあるヘッダーは消さない。
func (p *Problem) Write(w http.ResponseWriter) error {
	r := table[p.kind]
	body := struct {
		Type       string       `json:"type"`
		Title      string       `json:"title"`
		Status     int          `json:"status"`
		Detail     detail       `json:"detail,omitempty"`
		Instance   string       `json:"instance"`
		Errors     []FieldError `json:"errors,omitempty"`
		LocationID string       `json:"locationId,omitempty"`
	}{r.typ, r.title, r.status, p.detail, p.instance, p.errors, p.locationID}
	b, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("marshaling problem: %w", err)
	}
	h := w.Header()
	h.Set("Content-Type", "application/problem+json")
	if r.status == http.StatusUnauthorized {
		h.Set("WWW-Authenticate", `InternalToken realm="fishing-api"`)
	}
	if p.retryAfter > 0 && (r.status == http.StatusTooManyRequests || r.status == http.StatusServiceUnavailable) {
		h.Set("Retry-After", strconv.Itoa(int(math.Ceil(p.retryAfter.Seconds()))))
	}
	w.WriteHeader(r.status)
	if _, err := w.Write(b); err != nil {
		return fmt.Errorf("writing problem: %w", err)
	}
	return nil
}
