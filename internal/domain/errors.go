package domain

import (
	"errors"
	"fmt"
)

var (
	ErrNotFound         = errors.New("not found")
	ErrAlreadyExists    = errors.New("already exists")
	ErrUnauthorized     = errors.New("unauthorized")
	ErrInvalidToken     = errors.New("invalid or expired token")
	ErrEmailNotVerified = errors.New("email not verified")
	// ErrDBUnavailable は DB に繋がらない・応答しないときのエラー。ハンドラは 503 にする。
	ErrDBUnavailable = errors.New("database unavailable")
	// ErrUpstreamInvalidShape は、外部 API の応答が JSON だが、必須の項目が無いか型が違うときのエラー（ADR-014 の4節）。
	// UpstreamError にしないので、ハンドラは分類できないエラーとして 500 にする。
	ErrUpstreamInvalidShape = errors.New("upstream response has an invalid shape")
	// ErrUnknownPort は、潮汐のサービスに無い港を指定されたときのエラー。ハンドラは 422 にする。
	ErrUnknownPort = errors.New("unknown port")
)

// UpstreamErrorKind は外部 API の失敗の種別。値は Next の ApiErrorType と同じ文字列で、応答の code に出る。
type UpstreamErrorKind string

const (
	UpstreamTimeout      UpstreamErrorKind = "TIMEOUT"
	UpstreamRateLimited  UpstreamErrorKind = "RATE_LIMITED" // 回数の上限（1分・1日）。時間がたてば直る
	UpstreamServerError  UpstreamErrorKind = "SERVER_ERROR"
	UpstreamClientError  UpstreamErrorKind = "CLIENT_ERROR" // API キーや送り方を断られた。開発者の対応が要る
	UpstreamNetworkError UpstreamErrorKind = "NETWORK_ERROR"
)

// UpstreamError は外部 API の失敗。ハンドラはタイムアウトを 504、回数の上限を 503、API キーや送り方を断られたときを 500、それ以外を 502 にする。
// Err には上流の本文などが入りうるので、応答には出さずログにだけ残す。
type UpstreamError struct {
	Kind       UpstreamErrorKind
	StatusCode int // 上流の HTTP ステータス。無いときは 0。上流が 200 で、JSON として読めない・大きすぎる・故障を知らせたときは 502（Next と同じ）
	Retryable  bool
	Err        error
}

func (e *UpstreamError) Error() string {
	return fmt.Sprintf("upstream %s (status %d): %v", e.Kind, e.StatusCode, e.Err)
}

func (e *UpstreamError) Unwrap() error { return e.Err }

// NewInvalidUpstreamResponse は、上流が 200 を返したが、JSON として読めない・大きすぎる・故障を知らせたときのエラー（Next の createApiError(502, …) と同じ扱い）。
func NewInvalidUpstreamResponse(format string, args ...any) *UpstreamError {
	return &UpstreamError{Kind: UpstreamServerError, StatusCode: 502, Retryable: true, Err: fmt.Errorf(format, args...)}
}
