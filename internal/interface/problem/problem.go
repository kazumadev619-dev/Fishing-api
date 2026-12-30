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
)

type row struct {
	status int
	typ    string
	title  string
	class  Class
}

// table は ADR-014 の「失敗の種類の一覧」。行の抜けは lint（exhaustive）が止める。
var table = map[Kind]row{
	BadRequest: {
		status: http.StatusBadRequest,
		typ:    "about:blank",
		title:  "Bad Request",
		class:  Domain,
	},
	validation: {
		status: http.StatusUnprocessableEntity,
		typ:    "/problems/validation",
		title:  "Validation Failed",
		class:  Domain,
	},
	FavoritesLimit: {
		status: http.StatusUnprocessableEntity,
		typ:    "/problems/favorites-limit",
		title:  "Favorites Limit Reached",
		class:  Domain,
	},
	alreadyFavorited: {
		status: http.StatusConflict,
		typ:    "/problems/already-favorited",
		title:  "Already Favorited",
		class:  Domain,
	},
	NotFound: {
		status: http.StatusNotFound,
		typ:    "about:blank",
		title:  "Not Found",
		class:  Domain,
	},
	MethodNotAllowed: {
		status: http.StatusMethodNotAllowed,
		typ:    "about:blank",
		title:  "Method Not Allowed",
		class:  Domain,
	},
	ContentTooLarge: {
		status: http.StatusRequestEntityTooLarge,
		typ:    "about:blank",
		title:  "Request Entity Too Large",
		class:  Domain,
	},
	RateLimited: {
		status: http.StatusTooManyRequests,
		typ:    "about:blank",
		title:  "Too Many Requests",
		class:  Domain,
	},
	UpstreamTimeout: {
		status: http.StatusGatewayTimeout,
		typ:    "about:blank",
		title:  "Gateway Timeout",
		class:  Transient,
	},
	UpstreamFailed: {
		status: http.StatusBadGateway,
		typ:    "about:blank",
		title:  "Bad Gateway",
		class:  Transient,
	},
	UpstreamUnreadable: {
		status: http.StatusBadGateway,
		typ:    "about:blank",
		title:  "Bad Gateway",
		class:  Transient,
	},
	UpstreamRateLimited: {
		status: http.StatusServiceUnavailable,
		typ:    "about:blank",
		title:  "Service Unavailable",
		class:  Transient,
	},
	DBUnavailable: {
		status: http.StatusServiceUnavailable,
		typ:    "about:blank",
		title:  "Service Unavailable",
		class:  Transient,
	},
	UpstreamRejected: {
		status: http.StatusInternalServerError,
		typ:    "about:blank",
		title:  "Internal Server Error",
		class:  Unexpected,
	},
	UpstreamInvalidShape: {
		status: http.StatusInternalServerError,
		typ:    "about:blank",
		title:  "Internal Server Error",
		class:  Unexpected,
	},
	InternalTokenMismatch: {
		status: http.StatusUnauthorized,
		typ:    "about:blank",
		title:  "Unauthorized",
		class:  Unexpected,
	},
	Internal: {
		status: http.StatusInternalServerError,
		typ:    "about:blank",
		title:  "Internal Server Error",
		class:  Unexpected,
	},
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
	return &Problem{kind: k, instance: newInstance(sc.TraceID())}
}

// newInstance は問い合わせ用の番号を作る。trace_id が無ければ乱数にする。
func newInstance(tid trace.TraceID) string {
	if !tid.IsValid() {
		_, _ = rand.Read(tid[:]) // Go 1.24 以降は失敗しない
	}
	return "/errors/" + tid.String()
}

// Instance は応答に入る問い合わせ用の番号。ログに残して、番号から引けるようにする。
func (p *Problem) Instance() string { return p.instance }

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
// 後ろのハンドラは止めないので、ミドルウェアでは c.Abort() も呼ぶ。
func (p *Problem) Write(w http.ResponseWriter) error {
	if p.instance == "" { // New などを通さずに作られた Problem
		p.instance = newInstance(trace.TraceID{})
	}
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
