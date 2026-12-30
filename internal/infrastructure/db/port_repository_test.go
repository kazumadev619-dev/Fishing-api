package db

import (
	"context"
	"testing"
	"time"

	"github.com/kazumadev619-dev/fishing-api/internal/domain"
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

// 問い合わせの最中に取り消されたら、DB に繋がらない失敗（503）ではなく、取り消しと分かるエラーを返す。
func TestPortRepository_List_取り消しはcontextCanceledと分かる(t *testing.T) {
	db := setupTestDB(t)

	// 表を握って、一覧の問い合わせを待たせる
	tx, err := db.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	defer tx.Rollback()
	_, err = tx.ExecContext(t.Context(), `LOCK TABLE ports IN ACCESS EXCLUSIVE MODE`)
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	listed := make(chan error, 1)
	go func() {
		_, err := NewPortRepository(db).List(ctx, "")
		listed <- err
	}()
	require.Eventually(t, func() bool {
		var waiting int
		err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock'`).Scan(&waiting)
		return err == nil && waiting == 1
	}, 10*time.Second, 10*time.Millisecond, "一覧の問い合わせが待ちに入らない")
	cancel()

	err = <-listed
	require.ErrorIs(t, err, context.Canceled)
	assert.NotErrorIs(t, err, domain.ErrDBUnavailable)
}
