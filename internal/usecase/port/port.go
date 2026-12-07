// Package port は港マスタの取得を担う。
package port

import (
	"context"
	"fmt"

	"github.com/kazumadev619-dev/fishing-api/internal/domain/entity"
	"github.com/kazumadev619-dev/fishing-api/internal/domain/repository"
)

type PortUsecase struct {
	repo repository.PortRepository
}

func NewPortUsecase(repo repository.PortRepository) *PortUsecase {
	return &PortUsecase{repo: repo}
}

func (u *PortUsecase) List(ctx context.Context, prefectureCode string) ([]*entity.Port, error) {
	ports, err := u.repo.List(ctx, prefectureCode)
	if err != nil {
		return nil, fmt.Errorf("listing ports for prefecture %q: %w", prefectureCode, err)
	}
	return ports, nil
}
