package handler

import (
	"context"
	"log/slog"
	"strings"

	"github.com/kazumadev619-dev/fishing-api/internal/domain"
	"github.com/kazumadev619-dev/fishing-api/internal/domain/entity"
	"github.com/kazumadev619-dev/fishing-api/internal/interface/openapi"
)

type PortLister interface {
	List(ctx context.Context, prefectureCode string) ([]*entity.Port, error)
}

type PortHandler struct {
	usecase PortLister
}

func NewPortHandler(uc PortLister) *PortHandler {
	return &PortHandler{usecase: uc}
}

func (h *PortHandler) GetPorts(ctx context.Context, req openapi.GetPortsRequestObject) (openapi.GetPortsResponseObject, error) {
	reqCtx, path := requestContext(ctx)
	// DB が応答しないまま待つと、先に待つのをやめた呼び出し元が接続を切り、DB の障害が利用者の取り消しに見える。
	reqCtx, cancel := context.WithTimeout(reqCtx, domain.UpstreamRequestTimeout)
	defer cancel()

	var prefCode string
	if req.Params.PrefectureCode != nil {
		// Next の URLSearchParams は不正なバイトを U+FFFD にする。そのまま DB に渡すと 500 になる。
		prefCode = strings.ToValidUTF8(*req.Params.PrefectureCode, "�")
	}

	ports, err := h.usecase.List(reqCtx, prefCode)
	if clientCanceled(reqCtx, path, err) {
		return canceledResponse{}, nil
	}
	if err != nil {
		// DB の読み取りだけなので、分類できる失敗は DB に繋がらない（503）に限る。
		if _, resp, ok := classifyError(reqCtx, path, err); ok {
			return openapi.GetPorts503JSONResponse(resp), nil
		}
		slog.ErrorContext(reqCtx, "Ports API error", "error", err)
		return openapi.GetPorts500JSONResponse{Error: "港情報の取得に失敗しました"}, nil
	}

	items := make([]openapi.Port, len(ports))
	for i, p := range ports {
		items[i] = openapi.Port{
			Id:             p.ID,
			Name:           p.Name,
			PrefectureCode: p.PrefectureCode,
			PrefectureName: p.PrefectureName,
			PortCode:       p.PortCode,
			Latitude:       p.Latitude,
			Longitude:      p.Longitude,
		}
	}
	return openapi.GetPorts200JSONResponse{Ports: items, Total: len(items)}, nil
}
