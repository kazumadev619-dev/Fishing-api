package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testWait = 5 * time.Second

type response struct {
	body string
	err  error
}

// startBlockedRequest は serve を起動し、ハンドラーが release を待っている状態の要求を 1 本作る。
func startBlockedRequest(t *testing.T, timeout time.Duration) (cancel context.CancelFunc, release chan struct{}, served chan error, got chan response, url string) {
	t.Helper()

	started := make(chan struct{})
	release = make(chan struct{})
	srv := newServer("", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release
		_, _ = io.WriteString(w, "done")
	}))

	var lc net.ListenConfig
	ln, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	url = "http://" + ln.Addr().String()

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	served = make(chan error, 1)
	go func() { served <- serve(ctx, srv, ln, timeout) }()

	got = make(chan response, 1)
	go func() {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, url, nil)
		if err != nil {
			got <- response{err: err}
			return
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			got <- response{err: err}
			return
		}
		defer func() { _ = res.Body.Close() }()
		body, err := io.ReadAll(res.Body)
		got <- response{body: string(body), err: err}
	}()

	select {
	case <-started:
	case <-time.After(testWait):
		t.Fatal("request did not reach the handler")
	}
	return cancel, release, served, got, url
}

func TestServe_WaitsForInFlightRequest(t *testing.T) {
	cancel, release, served, got, url := startBlockedRequest(t, testWait)

	cancel()

	// 新規の接続を受け付けなくなる（= Shutdown が始まった）まで待つ
	require.Eventually(t, func() bool {
		conn, err := (&net.Dialer{Timeout: time.Second}).DialContext(context.Background(), "tcp", url[len("http://"):])
		if err != nil {
			return true
		}
		_ = conn.Close()
		return false
	}, testWait, 10*time.Millisecond)

	select {
	case err := <-served:
		t.Fatalf("serve returned while a request was in flight: %v", err)
	case <-time.After(100 * time.Millisecond):
	}

	close(release)

	res := <-got
	require.NoError(t, res.err)
	assert.Equal(t, "done", res.body)
	select {
	case err := <-served:
		assert.NoError(t, err)
	case <-time.After(testWait):
		t.Fatal("serve did not return")
	}
}

func TestServe_ClosesConnectionsAfterShutdownTimeout(t *testing.T) {
	cancel, release, served, got, _ := startBlockedRequest(t, 50*time.Millisecond)
	defer close(release)

	cancel()

	select {
	case err := <-served:
		assert.ErrorIs(t, err, context.DeadlineExceeded)
	case <-time.After(testWait):
		t.Fatal("serve did not return")
	}
	select {
	case res := <-got:
		assert.Error(t, res.err)
	case <-time.After(testWait):
		t.Fatal("connection was not closed")
	}
}

func TestServe_ReturnsListenerError(t *testing.T) {
	var lc net.ListenConfig
	ln, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	require.NoError(t, ln.Close())

	err = serve(context.Background(), newServer("", http.NotFoundHandler()), ln, testWait)

	assert.ErrorIs(t, err, net.ErrClosed)
}

func TestNewServer_Timeouts(t *testing.T) {
	srv := newServer(":8080", http.NotFoundHandler())

	assert.Equal(t, ":8080", srv.Addr)
	assert.Positive(t, srv.ReadHeaderTimeout)
	assert.LessOrEqual(t, shutdownTimeout, 20*time.Second)
}
