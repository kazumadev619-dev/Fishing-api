package handler

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/kazumadev619-dev/fishing-api/internal/interface/problem"
)

// problemResponse は problem の応答を、生成した strict server の戻り値にする。
type problemResponse struct{ p *problem.Problem }

func (r problemResponse) VisitGetTideResponse(w http.ResponseWriter) error {
	return r.p.Write(w) //nolint:wrapcheck // 書き出しの委譲
}

func (r problemResponse) VisitGetScoresResponse(w http.ResponseWriter) error {
	return r.p.Write(w) //nolint:wrapcheck // 書き出しの委譲
}

// unknownPort は、潮汐のサービスに無い港を指定されたときの 422。利用者が直せる失敗なので、ログは INFO（ADR-014）。
func unknownPort(ctx context.Context, path string) problemResponse {
	p := problem.Validation(ctx, problem.FieldError{Parameter: "portCode", Detail: "指定された港が見つかりません。"})
	slog.InfoContext(ctx, "Unknown port", "path", path, "instance", p.Instance())
	return problemResponse{p}
}
