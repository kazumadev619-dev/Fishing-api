package db

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPortRepository_List(t *testing.T) {
	db := setupTestDB(t)
	ctx := context.Background()
	repo := NewPortRepository(db)

	empty, err := repo.List(ctx, "")
	require.NoError(t, err)
	assert.NotNil(t, empty, "0件でも空の一覧を返す（応答は [] になる）")
	assert.Empty(t, empty)

	_, err = db.ExecContext(ctx, `INSERT INTO ports (id, name, prefecture_code, port_code, prefecture_name, latitude, longitude) VALUES
		(gen_random_uuid(), 'C', '14', '1', '神奈川県', 35.1, 139.6),
		(gen_random_uuid(), 'B', '13', '2', NULL, NULL, NULL),
		(gen_random_uuid(), 'A', '13', '1', '東京都', 35.6, 139.7)`)
	require.NoError(t, err)

	all, err := repo.List(ctx, "")
	require.NoError(t, err)
	require.Len(t, all, 3)
	assert.Equal(t, []string{"A", "B", "C"}, []string{all[0].Name, all[1].Name, all[2].Name}, "prefecture_code、port_code の順")
	assert.Equal(t, "東京都", *all[0].PrefectureName)
	assert.InDelta(t, 35.6, *all[0].Latitude, 1e-9)
	assert.InDelta(t, 139.7, *all[0].Longitude, 1e-9)
	assert.Nil(t, all[1].PrefectureName)
	assert.Nil(t, all[1].Latitude)
	assert.Nil(t, all[1].Longitude)

	filtered, err := repo.List(ctx, "14")
	require.NoError(t, err)
	require.Len(t, filtered, 1)
	assert.Equal(t, "C", filtered[0].Name)

	require.NoError(t, db.Close())
	_, err = repo.List(ctx, "")
	assert.Error(t, err)
}
