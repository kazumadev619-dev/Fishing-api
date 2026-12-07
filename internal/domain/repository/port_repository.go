package repository

import (
	"context"

	"github.com/kazumadev619-dev/fishing-api/internal/domain/entity"
)

type PortRepository interface {
	// List は prefecture_code、port_code の順で返す。prefectureCode が空なら全部の港。
	List(ctx context.Context, prefectureCode string) ([]*entity.Port, error)
}
