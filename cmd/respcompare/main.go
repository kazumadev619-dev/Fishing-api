// respcompare は、同じ入力で Next と Go に GET を送り、応答の違いを一覧で出す（issue #32）。
// 違いがあれば終了コード 1、設定や引数の誤りは 2。接続先は既定で localhost だけ。
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
)

var knownRoutes = []string{"weather", "tide", "scores"}

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("respcompare", flag.ContinueOnError)
	fs.SetOutput(stderr)
	next := fs.String("next", "http://localhost:3000", "Next の URL")
	goURL := fs.String("go", "http://localhost:8080", "Go の URL")
	cfgPath := fs.String("config", "cmd/respcompare/cases.json", "入力の組と除く項目の JSON")
	routes := fs.String("route", "weather,tide,scores", "比べるルート（カンマ区切り）")
	parallel := fs.Int("parallel", 4, fmt.Sprintf("同時に送るケース数（1〜%d）", maxParallel))
	tokenEnv := fs.String("go-token-env", "", "Go に X-Internal-Token として送る値を持つ環境変数の名前（値は出力しない）")
	allowRemote := fs.Bool("allow-remote", false, "localhost 以外への接続を許す")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	for _, u := range []string{*next, *goURL} {
		if err := checkBase(u, *allowRemote); err != nil {
			return fail(stderr, err.Error())
		}
	}
	cfg, err := loadConfig(*cfgPath)
	if err != nil {
		return fail(stderr, err.Error())
	}
	names := strings.Split(*routes, ",")
	for i, n := range names {
		names[i] = strings.TrimSpace(n)
		if !slices.Contains(knownRoutes, names[i]) {
			return fail(stderr, fmt.Sprintf("unknown route %q (weather, tide, scores)", names[i]))
		}
	}
	cfg = cfg.filter(names)
	if len(cfg.Cases) == 0 {
		return fail(stderr, "no cases for the given -route")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	var token string
	if *tokenEnv != "" {
		if token = os.Getenv(*tokenEnv); token == "" {
			return fail(stderr, "env var "+*tokenEnv+" is empty or unset")
		}
	}
	return report(stdout, Run(ctx, cfg, Options{Next: *next, Go: *goURL, GoToken: token, Parallel: *parallel}))
}

func fail(w io.Writer, msg string) int {
	io.WriteString(w, msg+"\n") //nolint:errcheck,gosec // 出力先への書き込み失敗は扱えない
	return 2
}

// report は結果を一覧にして出し、違いがあれば 1 を返す。
func report(w io.Writer, results []Result) int {
	var sb strings.Builder
	diffCases := 0
	for _, r := range results {
		if len(r.Diffs) == 0 {
			fmt.Fprintf(&sb, "OK   %s (%s)\n", r.Case.Name, r.Case.Route)
			continue
		}
		diffCases++
		fmt.Fprintf(&sb, "DIFF %s (%s)\n", r.Case.Name, r.Case.Route)
		for _, d := range r.Diffs {
			fmt.Fprintf(&sb, "     - %s\n", d)
		}
	}
	fmt.Fprintf(&sb, "%d/%d cases differ\n", diffCases, len(results))
	io.WriteString(w, sb.String()) //nolint:errcheck,gosec // 出力先への書き込み失敗は扱えない
	if diffCases > 0 {
		return 1
	}
	return 0
}
