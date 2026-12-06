package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"
)

const (
	readHeaderTimeout = 5 * time.Second
	// shutdownTimeout は処理中の要求を待つ上限。k8s の terminationGracePeriodSeconds（既定 30 秒）から
	// preStop の 5 秒を引いた残りに収める。
	shutdownTimeout = 20 * time.Second
)

func newServer(addr string, h http.Handler) *http.Server {
	return &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: readHeaderTimeout}
}

// serve は ln で要求を受け、ctx が取り消されたら新規の受け付けを止め、
// 処理中の要求を timeout まで待ってから返る。
func serve(ctx context.Context, srv *http.Server, ln net.Listener, timeout time.Duration) error {
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(ln) }()

	select {
	case err := <-errCh:
		return fmt.Errorf("serving: %w", err)
	case <-ctx.Done():
	}

	slog.Info("server shutting down", "timeout", timeout)
	// ctx は取り消し済みなので、親にすると待たずに終わる。終了処理には新しい起点が要る。
	sctx, cancel := context.WithTimeout(context.Background(), timeout) //nolint:forbidigo // 取り消し済みの ctx を引き継がない意図
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil { //nolint:contextcheck // sctx は意図して ctx から切り離している
		// 残った接続を閉じて要求の context を取り消し、後片付け（DB プールの Close）が待たされないようにする
		return fmt.Errorf("shutting down server: %w", errors.Join(err, srv.Close()))
	}
	return nil
}
