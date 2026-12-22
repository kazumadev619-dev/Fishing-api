package external

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/kazumadev619-dev/fishing-api/internal/domain"
)

// Next の src/lib/api/client.ts と同じ決まり：1回 10 秒、リトライ 3 回（計 4 回）、待ちは 100・200・400ms。
const (
	maxRetries     = 3
	attemptTimeout = 10 * time.Second
	baseBackoff    = 100 * time.Millisecond
	maxErrorBody   = 512 // ログに残す上流のエラー本文の長さ（バイト）

	// 上流の応答本文の上限（展開後のバイト数）。3つの上流で共通。
	// 一番大きいのは潮汐の month。testdata/tide736_week.json（7日分で 51,114 バイト）から約 212 KB と見積もり、約10倍にした。
	// 見積もりは、日ごとのデータ 約 6,700 バイト × 31 日 + 共通部分 4,211 バイト。
	maxResponseBody = 2 << 20
)

// 429 は入れない。絞られている上流を叩き直すと呼び出しが増えるだけ（Next #317）。
var retryableStatuses = []int{
	http.StatusRequestTimeout,
	http.StatusInternalServerError,
	http.StatusBadGateway,
	http.StatusServiceUnavailable,
	http.StatusGatewayTimeout,
}

// fetcher は外部 API に GET して JSON を読む。失敗は *domain.UpstreamError に分類し、対象ならリトライする。
type fetcher struct {
	client         *http.Client
	attemptTimeout time.Duration
	backoff        time.Duration
	maxBody        int64
}

func newFetcher(c *http.Client) *fetcher {
	traced := *c
	traced.Transport = tracedTransport(c.Transport)
	return &fetcher{client: &traced, attemptTimeout: attemptTimeout, backoff: baseBackoff, maxBody: maxResponseBody}
}

// getJSON は rawURL を GET し、本文を out に読む。
// rawURL には API キーと検索語が入りうるので、エラーにもログにも URL を含めない。
func (f *fetcher) getJSON(ctx context.Context, rawURL string, out any) error {
	var lastErr *domain.UpstreamError
	for attempt := 0; attempt <= maxRetries; attempt++ {
		if attempt > 0 {
			delay := f.backoff << (attempt - 1)
			slog.WarnContext(ctx, "retrying upstream request", "attempt", attempt, "maxRetries", maxRetries, "delay", delay, "kind", lastErr.Kind, "status", lastErr.StatusCode)
			select {
			case <-time.After(delay):
			case <-ctx.Done():
				return fmt.Errorf("upstream request canceled during backoff: %w", ctx.Err())
			}
		}
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("upstream request canceled: %w", err)
		}

		body, err := f.attempt(ctx, rawURL)
		if err == nil {
			if jerr := json.Unmarshal(body, out); jerr != nil {
				return fmt.Errorf("decoding upstream response: %w", domain.NewInvalidUpstreamResponse("%w", jerr))
			}
			return nil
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
		defer resp.Body.Close() //nolint:errcheck // 読み終えた本文の close 失敗は結果に影響しない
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
		return nil, fmt.Errorf("upstream request canceled: %w", ctx.Err())
	case errors.Is(actx.Err(), context.DeadlineExceeded):
		return nil, &domain.UpstreamError{
			Kind: domain.UpstreamTimeout, Retryable: true,
			Err: fmt.Errorf("request timeout after %s", f.attemptTimeout),
		}
	default:
		return nil, &domain.UpstreamError{Kind: domain.UpstreamNetworkError, Retryable: true, Err: redactError(stripURL(err), req.URL)}
	}
}

// classifyStatus は Next の createApiError と同じ分け方。200 番台は nil。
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
