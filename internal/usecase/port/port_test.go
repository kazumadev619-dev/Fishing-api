package port

import (
	"context"
	"errors"
	"testing"

	"github.com/kazumadev619-dev/fishing-api/internal/domain/entity"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubRepo struct {
	ports []*entity.Port
	err   error
}

func (s stubRepo) List(context.Context, string) ([]*entity.Port, error) { return s.ports, s.err }

func TestPortUsecase_List(t *testing.T) {
	want := []*entity.Port{{Name: "芝浦"}}
	got, err := NewPortUsecase(stubRepo{ports: want}).List(context.Background(), "13")
	require.NoError(t, err)
	assert.Equal(t, want, got)

	boom := errors.New("boom")
	_, err = NewPortUsecase(stubRepo{err: boom}).List(context.Background(), "")
	assert.ErrorIs(t, err, boom)
}
