package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func serve(status int, cache, body string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", cache)
		w.Header().Set("Server-Timing", "x;dur=1")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
}

func testConfig() Config {
	return Config{
		Headers: []string{"Cache-Control", "Content-Type"},
		Ignore:  map[string][]string{"tide": {"meta.fetchedAt", "data.list.at"}},
		Cases:   []Case{{Name: "c", Route: "tide", Path: "/api/conditions/tide", Query: map[string]string{"date": "2026-01-02"}}},
	}
}

func TestRun_SameExceptIgnored(t *testing.T) {
	a := serve(200, "private, max-age=300", `{"meta":{"fetchedAt":"A"},"data":{"list":[{"at":1,"v":2}]}}`)
	b := serve(200, "private, max-age=300", `{"meta":{"fetchedAt":"B"},"data":{"list":[{"at":9,"v":2}]}}`)
	defer a.Close()
	defer b.Close()
	res := Run(context.Background(), testConfig(), Options{Next: a.URL, Go: b.URL, Parallel: 2})
	require.Len(t, res, 1)
	assert.Empty(t, res[0].Diffs)
}

func TestRun_ReportsStatusHeaderAndBody(t *testing.T) {
	a := serve(200, "private, max-age=300", `{"data":{"list":[{"at":1,"v":2}]},"extra":1}`)
	b := serve(400, "no-store", `{"data":{"list":[{"at":1,"v":3}]}}`)
	defer a.Close()
	defer b.Close()
	res := Run(context.Background(), testConfig(), Options{Next: a.URL, Go: b.URL, Parallel: 2})
	joined := strings.Join(res[0].Diffs, "\n")
	assert.Contains(t, joined, "status")
	assert.Contains(t, joined, "header Cache-Control")
	assert.Contains(t, joined, "data.list[0].v")
	assert.Contains(t, joined, "extra")
	assert.NotContains(t, joined, "Server-Timing")
}

func TestRun_SendsTokenToGoOnlyAndNeverPrintsIt(t *testing.T) {
	var gotNext, gotGo string
	a := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotNext = r.Header.Get("X-Internal-Token")
		_, _ = w.Write([]byte(`{}`))
	}))
	b := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotGo = r.Header.Get("X-Internal-Token")
		w.Header().Set("Cache-Control", "x")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer a.Close()
	defer b.Close()
	res := Run(context.Background(), testConfig(), Options{Next: a.URL, Go: b.URL, GoToken: "sekret", Parallel: 1})
	assert.Empty(t, gotNext)
	assert.Equal(t, "sekret", gotGo)
	assert.NotContains(t, strings.Join(res[0].Diffs, "\n"), "sekret")
}

func TestRun_RequestFailureIsADiff(t *testing.T) {
	a := serve(200, "", `{}`)
	defer a.Close()
	res := Run(context.Background(), testConfig(), Options{Next: a.URL, Go: "http://127.0.0.1:1", Parallel: 1})
	require.Len(t, res[0].Diffs, 1)
	assert.Contains(t, res[0].Diffs[0], "go: request failed")
}

func TestRun_NonJSONBodyCompared(t *testing.T) {
	a := serve(502, "", `bad gateway`)
	b := serve(502, "", `bad gateway`)
	defer a.Close()
	defer b.Close()
	res := Run(context.Background(), testConfig(), Options{Next: a.URL, Go: b.URL, Parallel: 1})
	assert.Empty(t, res[0].Diffs)
}

func TestFilterRoutes(t *testing.T) {
	cfg := Config{Cases: []Case{{Route: "weather"}, {Route: "tide"}, {Route: "scores"}}}
	got := cfg.filter([]string{"tide", "scores"})
	require.Len(t, got.Cases, 2)
	assert.Equal(t, "tide", got.Cases[0].Route)
}

func TestCheckBase(t *testing.T) {
	for _, ok := range []string{"http://localhost:3000", "http://127.0.0.1:8080", "http://[::1]:8080"} {
		t.Run("ok/"+ok, func(t *testing.T) {
			require.NoError(t, checkBase(ok, false))
		})
	}
	for _, ng := range []string{"https://example.com", "http://192.168.1.5:3000", "http://localhost.evil.com", "ftp://localhost", "localhost:3000"} {
		t.Run("ng/"+ng, func(t *testing.T) {
			assert.Error(t, checkBase(ng, false))
		})
	}
	assert.NoError(t, checkBase("http://192.168.1.5:3000", true))
}

func TestValidate_RejectsSecretHeaders(t *testing.T) {
	for _, h := range []string{"x-internal-token", "Authorization", "Cookie", "Set-Cookie"} {
		t.Run(h, func(t *testing.T) {
			cfg := testConfig()
			cfg.Headers = []string{h}
			assert.Error(t, cfg.validate())
		})
	}
	require.NoError(t, testConfig().validate())
}

func TestParallelismIsCapped(t *testing.T) {
	assert.Equal(t, 1, clampParallel(0))
	assert.Equal(t, maxParallel, clampParallel(100))
	assert.Equal(t, 3, clampParallel(3))
}

func TestRun_ExitCodes(t *testing.T) {
	a := serve(200, "x", `{"v":1}`)
	b := serve(200, "x", `{"v":2}`)
	defer a.Close()
	defer b.Close()
	cfgPath := t.TempDir() + "/c.json"
	require.NoError(t, os.WriteFile(cfgPath, []byte(`{"headers":["Cache-Control"],"cases":[{"name":"n","route":"tide","path":"/p"}]}`), 0o600))
	var out, errOut strings.Builder

	// 違いあり: 1
	assert.Equal(t, 1, run([]string{"-config", cfgPath, "-next", a.URL, "-go", b.URL, "-route", "tide"}, &out, &errOut))
	assert.Contains(t, out.String(), "DIFF n (tide)")
	assert.Contains(t, out.String(), "body .v: next=1 go=2")
	// 違いなし: 0
	out.Reset()
	assert.Equal(t, 0, run([]string{"-config", cfgPath, "-next", a.URL, "-go", a.URL}, &out, &errOut))
	assert.Contains(t, out.String(), "OK   n (tide)")
	// localhost 以外・ルートの該当なし・不明なフラグ: 2
	assert.Equal(t, 2, run([]string{"-config", cfgPath, "-go", "https://example.com"}, &out, &errOut))
	assert.Equal(t, 2, run([]string{"-config", cfgPath, "-next", a.URL, "-go", a.URL, "-route", "weather"}, &out, &errOut))
	assert.Equal(t, 2, run([]string{"-nope"}, &out, &errOut))
}

func TestRun_TokenFromEnv(t *testing.T) {
	var got string
	a := serve(200, "x", `{}`)
	b := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("X-Internal-Token")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer a.Close()
	defer b.Close()
	t.Setenv("RESPCOMPARE_TEST_TOKEN", "abc")
	cfgPath := t.TempDir() + "/c.json"
	require.NoError(t, os.WriteFile(cfgPath, []byte(`{"cases":[{"name":"n","route":"tide","path":"/p"}]}`), 0o600))
	var out, errOut strings.Builder
	run([]string{"-config", cfgPath, "-next", a.URL, "-go", b.URL, "-go-token-env", "RESPCOMPARE_TEST_TOKEN"}, &out, &errOut)
	assert.Equal(t, "abc", got)
	assert.NotContains(t, out.String()+errOut.String(), "abc")
}

func TestShippedCasesLoad(t *testing.T) {
	cfg, err := loadConfig("cases.json")
	require.NoError(t, err)
	assert.NotEmpty(t, cfg.Cases)
}

func TestRun_RedirectIsNotFollowed(t *testing.T) {
	var targetHit atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { targetHit.Store(true) }))
	defer target.Close()
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer redir.Close()
	b := serve(200, "", `{}`)
	defer b.Close()
	res := Run(context.Background(), testConfig(), Options{Next: redir.URL, Go: b.URL, Parallel: 1})
	assert.Contains(t, strings.Join(res[0].Diffs, "\n"), "status: next=302 go=200")
	assert.False(t, targetHit.Load())
}

func TestRun_ConnectionErrorHasNoQueryValue(t *testing.T) {
	cfg := testConfig()
	cfg.Cases[0].Query = map[string]string{"lat": "12345"}
	a := serve(200, "", `{}`)
	defer a.Close()
	res := Run(context.Background(), cfg, Options{Next: a.URL, Go: "http://127.0.0.1:1", Parallel: 1})
	require.Len(t, res[0].Diffs, 1)
	assert.Contains(t, res[0].Diffs[0], "request failed")
	assert.NotContains(t, res[0].Diffs[0], "12345")
}

func TestRun_BodyOverLimitIsRequestFailure(t *testing.T) {
	big := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("a", maxBodyBytes+1)))
	}))
	defer big.Close()
	b := serve(200, "", `{}`)
	defer b.Close()
	res := Run(context.Background(), testConfig(), Options{Next: big.URL, Go: b.URL, Parallel: 1})
	require.Len(t, res[0].Diffs, 1)
	assert.Contains(t, res[0].Diffs[0], "next: request failed: body too large")
}

func TestRun_InFlightNeverExceedsMaxParallel(t *testing.T) {
	var cur, peak atomic.Int32
	a := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := cur.Add(1)
		defer cur.Add(-1)
		for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
		}
		time.Sleep(30 * time.Millisecond)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer a.Close()
	b := serve(200, "", `{}`)
	defer b.Close()
	cfg := testConfig()
	cfg.Cases = nil
	for i := range maxParallel * 3 {
		cfg.Cases = append(cfg.Cases, Case{Name: strconv.Itoa(i), Route: "tide", Path: "/p"})
	}
	Run(context.Background(), cfg, Options{Next: a.URL, Go: b.URL, Parallel: 100})
	assert.LessOrEqual(t, int(peak.Load()), maxParallel)
	assert.Positive(t, peak.Load())
}

func TestRun_RouteFlag(t *testing.T) {
	a := serve(200, "x", `{}`)
	defer a.Close()
	cfgPath := t.TempDir() + "/c.json"
	require.NoError(t, os.WriteFile(cfgPath, []byte(`{"cases":[{"name":"n","route":"tide","path":"/p"}]}`), 0o600))
	var out, errOut strings.Builder
	base := []string{"-config", cfgPath, "-next", a.URL, "-go", a.URL}
	assert.Equal(t, 0, run(append(base, "-route", " tide , scores "), &out, &errOut))
	assert.Equal(t, 2, run(append(base, "-route", "tide,wether"), &out, &errOut))
	assert.Contains(t, errOut.String(), "wether")
}

func TestRun_EmptyTokenEnvIsAnError(t *testing.T) {
	a := serve(200, "x", `{}`)
	defer a.Close()
	cfgPath := t.TempDir() + "/c.json"
	require.NoError(t, os.WriteFile(cfgPath, []byte(`{"cases":[{"name":"n","route":"tide","path":"/p"}]}`), 0o600))
	t.Setenv("RESPCOMPARE_EMPTY", "")
	for _, name := range []string{"RESPCOMPARE_EMPTY", "RESPCOMPARE_UNSET_XYZ"} {
		t.Run(name, func(t *testing.T) {
			var out, errOut strings.Builder
			assert.Equal(t, 2, run([]string{"-config", cfgPath, "-next", a.URL, "-go", a.URL, "-go-token-env", name}, &out, &errOut))
			assert.Contains(t, errOut.String(), name)
			assert.Empty(t, out.String())
		})
	}
}
