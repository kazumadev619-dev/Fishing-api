package db

import (
	"context"
	"database/sql"
	"fmt"

	sqlcgen "github.com/kazumadev619-dev/fishing-api/db/generated"
	"github.com/kazumadev619-dev/fishing-api/internal/domain/entity"
	"github.com/kazumadev619-dev/fishing-api/internal/domain/repository"
)

type portRepository struct {
	queries *sqlcgen.Queries
}

func NewPortRepository(db *sql.DB) repository.PortRepository {
	return &portRepository{queries: sqlcgen.New(db)}
}

func (r *portRepository) List(ctx context.Context, prefectureCode string) ([]*entity.Port, error) {
	rows, err := r.queries.ListPorts(ctx, prefectureCode)
	if err != nil {
		return nil, fmt.Errorf("listing ports: %w", classifyDBError(err))
	}
	ports := make([]*entity.Port, 0, len(rows))
	for _, row := range rows {
		p := &entity.Port{
			ID:             row.ID,
			Name:           row.Name,
			PrefectureCode: row.PrefectureCode,
			PortCode:       row.PortCode,
			CreatedAt:      row.CreatedAt,
		}
		if row.PrefectureName.Valid {
			p.PrefectureName = &row.PrefectureName.String
		}
		if row.Latitude.Valid {
			p.Latitude = &row.Latitude.Float64
		}
		if row.Longitude.Valid {
			p.Longitude = &row.Longitude.Float64
		}
		ports = append(ports, p)
	}
	return ports, nil
}
