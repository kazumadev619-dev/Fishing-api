package external

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/kazumadev619-dev/fishing-api/internal/domain"
)

// 1回の時間・回数・待ちは domain/upstream.go（ADR-014 の5節）。
const (
	maxErrorBody = 512 // ログに残す上流のエラー本文の長さ（バイト）

	// 上流の応答本文の上限（展開後のバイト数）。3つの上流で共通。
	// 一番大きいのは潮汐の month。testdata/tide736_week.json（7日分で 51,114 バイト）から約 212 KB と見積もり、約10倍にした。
	// 見積もりは、日ごとのデータ 約 6,700 バイト × 31 日 + 共通部分 4,211 バイト。
	maxResponseBody = 2 << 20
)

// やり直すのは 500・502・503・504 だけ。501・505 などは、やり直しても結果が変わらないので対象にしない（前からの扱い）。
// 429 は、絞られている上流を叩き直すと呼び出しが増えるだけ（Next #317）。408 などの 4xx も、ADR-014 の5節でやり直さない。
var retryableStatuses = []int{
	http.StatusInternalServerError,
	http.StatusBadGateway,
	http.StatusServiceUnavailable,
	http.StatusGatewayTimeout,
}

// fetcher は外部 API に GET して JSON を読む。通信の失敗は *domain.UpstreamError に分類し、対象ならリトライする。
type fetcher struct {
	client         *http.Client
	attemptTimeout time.Duration
	delays         [domain.UpstreamMaxAttempts - 1]time.Duration // 1回目と2回目の前の待ち（ばらつきを足す前）
	maxBody        int64
}

func newFetcher(c *http.Client) *fetcher {
	traced := *c
	traced.Transport = tracedTransport(c.Transport)
	return &fetcher{client: &traced, attemptTimeout: domain.UpstreamAttemptTimeout, delays: [...]time.Duration{domain.UpstreamFirstBackoff, domain.UpstreamSecondBackoff}, maxBody: maxResponseBody}
}

// getJSON は rawURL を GET し、本文を out に読む。
// rawURL には API キーと検索語が入りうるので、エラーにもログにも URL を含めない。
func (f *fetcher) getJSON(ctx context.Context, rawURL string, out any) error {
	var lastErr *domain.UpstreamError
	for attempt := 0; attempt < domain.UpstreamMaxAttempts; attempt++ {
		if ctx.Err() != nil {
			return ctxError(ctx)
		}
		if attempt > 0 {
			delay := withJitter(f.delays[attempt-1])
			// 残り時間より長く待つなら、待たずに時間切れにする（ctx の期限はまだ来ていないので、直前の失敗を原因に残す）。
			if dl, ok := ctx.Deadline(); ok && time.Until(dl) <= delay {
				return timeoutError(fmt.Errorf("not enough time left to retry: %w", lastErr))
			}
			slog.WarnContext(ctx, "retrying upstream request", "attempt", attempt, "maxAttempts", domain.UpstreamMaxAttempts, "delay", delay, "kind", lastErr.Kind, "status", lastErr.StatusCode)
			select {
			case <-time.After(delay):
			case <-ctx.Done():
				return ctxError(ctx)
			}
		}

		body, err := f.attempt(ctx, rawURL)
		if err == nil {
			return decode(body, out)
		}
		if !errors.As(err, &lastErr) {
			return err // 呼び出し元の取り消しなど、上流の失敗ではないもの
		}
		if !lastErr.Retryable {
			return lastErr
		}
	}
	return lastErr
}

// decode は本文を out に読む。JSON として読めなければ 502、読めるが型が違えば 500 の側のエラーにする（ADR-014 の4節）。
func decode(body []byte, out any) error {
	err := json.Unmarshal(body, out)
	var syntaxErr *json.SyntaxError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &syntaxErr): // Unmarshal は先に全体の構文を確かめるので、型の誤りより先に出る
		return fmt.Errorf("decoding upstream response: %w", domain.NewInvalidUpstreamResponse("%w", err))
	default:
		return fmt.Errorf("decoding upstream response: %w: %w", domain.ErrUpstreamInvalidShape, err)
	}
}

func missingFieldError(name string) error {
	return fmt.Errorf("%w: missing %s", domain.ErrUpstreamInvalidShape, name)
}

// withJitter は d に ±20% のばらつきを足す。
func withJitter(d time.Duration) time.Duration {
	return d + time.Duration((rand.Float64()*2-1)*domain.UpstreamJitter*float64(d)) //nolint:gosec // 待ち時間のばらつきで、暗号の乱数は要らない
}

// ctxError は ctx が終わった理由をエラーにする。全体の期限切れは時間切れ（504）、取り消しは上流の失敗にしない。
func ctxError(ctx context.Context) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return timeoutError(fmt.Errorf("request deadline exceeded: %w", ctx.Err()))
	}
	return fmt.Errorf("upstream request canceled: %w", ctx.Err())
}

func timeoutError(cause error) error {
	return &domain.UpstreamError{Kind: domain.UpstreamTimeout, Retryable: true, Err: cause}
}

// attempt は1回分の GET。1回ごとに期限を掛ける（全体に掛けると、遅い1回で残りのリトライが無くなる）。
func (f *fetcher) attempt(ctx context.Context, rawURL string) ([]byte, error) {
	actx, cancel := context.WithTimeout(ctx, f.attemptTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(actx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("creating upstream request: %w", stripURL(err))
	}
	resp, err := f.client.Do(req)
	if err == nil {
		defer resp.Body.Close() //nolint:errcheck // 応答本文の close 失敗は結果に影響しない
		var body []byte
		body, err = io.ReadAll(io.LimitReader(resp.Body, f.maxBody+1)) // 上限ちょうどと超過を見分けるため 1 バイト多く読む
		if err == nil {
			// 上流が URL を本文に書き戻しても、ログにキーが出ないようにする。
			if serr := classifyStatus(resp.StatusCode, body, req.URL); serr != nil {
				return nil, serr
			}
			if int64(len(body)) > f.maxBody {
				tooLarge := domain.NewInvalidUpstreamResponse("upstream response body exceeds %d bytes", f.maxBody)
				tooLarge.Retryable = false // もう一度呼んでも同じ大きさが返る
				return nil, fmt.Errorf("reading upstream response: %w", tooLarge)
			}
			return body, nil
		}
	}
	switch {
	case ctx.Err() != nil:
		return nil, ctxError(ctx)
	case errors.Is(actx.Err(), context.DeadlineExceeded):
		return nil, timeoutError(fmt.Errorf("request timeout after %s", f.attemptTimeout))
	default:
		return nil, &domain.UpstreamError{Kind: domain.UpstreamNetworkError, Retryable: true, Err: redactError(stripURL(err), req.URL)}
	}
}

// classifyStatus は Next の createApiError と同じ分け方。200 番台は nil。やり直すかどうかは Next と違い、408 を対象にしない（retryableStatuses）。
// 本文の先頭は原因を追えるよう Err に残す（ログにだけ出る。応答には出ない）。
func classifyStatus(status int, body []byte, u *url.URL) error {
	if status >= 200 && status < 300 {
		return nil
	}
	msg := redact(string(body), u) // 切り詰める前に伏せる（途中で切れたキーは一致しない）
	// 上流は検索語を言い換えて書き戻しうる（一部だけ、別のエンコード）ので、置き換えに頼らず本文ごと捨てる。
	if u.Query().Has(userTextParam) {
		msg = "(body omitted)"
	}
	e := &domain.UpstreamError{
		StatusCode: status,
		Retryable:  slices.Contains(retryableStatuses, status),
		Err:        fmt.Errorf("upstream returned status %d: %s", status, msg[:min(len(msg), maxErrorBody)]),
	}
	switch {
	case status == http.StatusTooManyRequests:
		e.Kind = domain.UpstreamRateLimited
	case status < 500:
		e.Kind = domain.UpstreamClientError
	default:
		e.Kind = domain.UpstreamServerError
	}
	return e
}

// stripURL は *url.Error から URL（API キー入り）を外し、中身のエラーだけを返す。
func stripURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return fmt.Errorf("%s: %w", ue.Op, ue.Err)
	}
	return err
}
