package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/go-cmp/cmp"
)

const (
	maxParallel    = 8
	requestTimeout = 60 * time.Second // scores は上流を待つので、Go 側の期限（45 秒）より長くする
	maxBodyBytes   = 4 << 20
	tokenHeader    = "X-Internal-Token"
)

// Config は比べる入力と、除く項目。除く項目はコードに持たず、設定ファイルで持つ。
type Config struct {
	Headers []string            `json:"headers"` // 比べる応答ヘッダー
	Ignore  map[string][]string `json:"ignore"`  // ルートごとの、除く JSON のパス（"a.b.c"。配列は添字を付けない）
	Cases   []Case              `json:"cases"`
}

type Case struct {
	Name  string            `json:"name"`
	Route string            `json:"route"` // weather / tide / scores
	Path  string            `json:"path"`
	Query map[string]string `json:"query"`
}

type Options struct {
	Next, Go string
	GoToken  string // Go にだけ X-Internal-Token として送る。出力には出さない
	Parallel int
}

type Result struct {
	Case  Case
	Diffs []string
}

type response struct {
	Status int
	Header map[string]string
	Body   any // JSON でなければ文字列
}

func loadConfig(path string) (Config, error) {
	var cfg Config
	b, err := os.ReadFile(path) //nolint:gosec // 利用者が -config で渡す設定ファイル
	if err != nil {
		return cfg, fmt.Errorf("read config: %w", err)
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		return cfg, fmt.Errorf("parse config: %w", err)
	}
	return cfg, cfg.validate()
}

// validate は、認証の値を持つヘッダーを比べる対象にさせない。
func (c Config) validate() error {
	for _, h := range c.Headers {
		switch strings.ToLower(h) {
		case "x-internal-token", "authorization", "cookie", "set-cookie":
			return fmt.Errorf("header %q holds credentials and cannot be compared", h)
		}
	}
	return nil
}

func (c Config) filter(routes []string) Config {
	c.Cases = slices.DeleteFunc(slices.Clone(c.Cases), func(k Case) bool { return !slices.Contains(routes, k.Route) })
	return c
}

// checkBase は、localhost 以外を allowRemote の明示が無ければ断る。
func checkBase(raw string, allowRemote bool) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return fmt.Errorf("invalid base URL %q", raw)
	}
	if h := u.Hostname(); !allowRemote && h != "localhost" && h != "127.0.0.1" && h != "::1" {
		return fmt.Errorf("%q is not localhost; pass -allow-remote to use it", raw)
	}
	return nil
}

func clampParallel(n int) int { return min(max(n, 1), maxParallel) }

// Run は各ケースを、並列数を絞って並べて送り、ケースの順に結果を返す。
func Run(ctx context.Context, cfg Config, o Options) []Result {
	results := make([]Result, len(cfg.Cases))
	sem := make(chan struct{}, clampParallel(o.Parallel))
	var wg sync.WaitGroup
	for i, c := range cfg.Cases {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			results[i] = Result{Case: c, Diffs: compareCase(ctx, cfg, o, c)}
		}()
	}
	wg.Wait()
	return results
}

func compareCase(ctx context.Context, cfg Config, o Options, c Case) []string {
	var next, goResp response
	var nextErr, goErr error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); next, nextErr = fetch(ctx, o.Next, "", c, cfg.Headers) }()
	go func() { defer wg.Done(); goResp, goErr = fetch(ctx, o.Go, o.GoToken, c, cfg.Headers) }()
	wg.Wait()
	var diffs []string
	if nextErr != nil {
		diffs = append(diffs, "next: request failed: "+nextErr.Error())
	}
	if goErr != nil {
		diffs = append(diffs, "go: request failed: "+goErr.Error())
	}
	if len(diffs) > 0 {
		return diffs
	}
	if next.Status != goResp.Status {
		diffs = append(diffs, fmt.Sprintf("status: next=%d go=%d", next.Status, goResp.Status))
	}
	for _, h := range cfg.Headers {
		if next.Header[h] != goResp.Header[h] {
			diffs = append(diffs, fmt.Sprintf("header %s: next=%q go=%q", h, next.Header[h], goResp.Header[h]))
		}
	}
	for _, ig := range cfg.Ignore[c.Route] {
		prune(next.Body, strings.Split(ig, "."))
		prune(goResp.Body, strings.Split(ig, "."))
	}
	var rep lineReporter
	cmp.Equal(next.Body, goResp.Body, cmp.Reporter(&rep))
	return append(diffs, rep.lines...)
}

// fetch は GET を 1 回送る。リダイレクトは追わない（localhost の外へ出さないため）。
func fetch(ctx context.Context, base, token string, c Case, headers []string) (response, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	q := url.Values{}
	for k, v := range c.Query {
		q.Set(k, v)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(base, "/")+c.Path+"?"+q.Encode(), nil)
	if err != nil {
		return response{}, fmt.Errorf("build request: %w", err)
	}
	if token != "" {
		req.Header.Set(tokenHeader, token)
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return response{}, errors.New(redactURL(err)) // url.Error は URL（クエリ）を含むので、種類だけ残す
	}
	defer res.Body.Close() //nolint:errcheck // 読み終えた本文の close 失敗は結果に影響しない
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxBodyBytes+1))
	if err != nil {
		return response{}, fmt.Errorf("read body: %w", err)
	}
	if len(raw) > maxBodyBytes {
		return response{}, errors.New("body too large")
	}
	out := response{Status: res.StatusCode, Header: map[string]string{}}
	for _, h := range headers {
		out.Header[h] = res.Header.Get(h)
	}
	if json.Unmarshal(raw, &out.Body) != nil {
		out.Body = string(raw)
	}
	return out, nil
}

func redactURL(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Op + ": " + ue.Err.Error()
	}
	return err.Error()
}

// prune は JSON の木から、パスの項目を消す。配列は全要素に辿る。
func prune(v any, path []string) {
	switch t := v.(type) {
	case []any:
		for _, e := range t {
			prune(e, path)
		}
	case map[string]any:
		if len(path) == 1 {
			delete(t, path[0])
		} else if child, ok := t[path[0]]; ok {
			prune(child, path[1:])
		}
	}
}

// lineReporter は cmp の違いを「body .a.b[0]: next=… go=…」の1行ずつに集める。
type lineReporter struct {
	path  cmp.Path
	lines []string
}

func (r *lineReporter) PushStep(s cmp.PathStep) { r.path = append(r.path, s) }
func (r *lineReporter) PopStep()                { r.path = r.path[:len(r.path)-1] }
func (r *lineReporter) Report(rs cmp.Result) {
	if rs.Equal() {
		return
	}
	var p strings.Builder
	for _, s := range r.path {
		switch t := s.(type) {
		case cmp.MapIndex:
			p.WriteString("." + fmt.Sprint(t.Key()))
		case cmp.SliceIndex:
			fmt.Fprintf(&p, "[%d]", t.Key())
		}
	}
	x, y := r.path.Last().Values()
	r.lines = append(r.lines, fmt.Sprintf("body %s: next=%s go=%s", p.String(), show(x), show(y)))
}

func show(v interface {
	IsValid() bool
	Interface() any
},
) string {
	if !v.IsValid() {
		return "(none)"
	}
	return fmt.Sprintf("%v", v.Interface())
}
