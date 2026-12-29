package external

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/kazumadev619-dev/fishing-api/internal/domain"
)

// decode は本文を out に読む。JSON として読めなければ 502、読めるが型が違えば 500 の側のエラーにする（ADR-014 の4節）。
func decode(body []byte, out any) error {
	err := json.Unmarshal(body, out)
	if err == nil {
		return nil
	}
	var syntaxErr *json.SyntaxError
	if errors.As(err, &syntaxErr) { // Unmarshal は先に全体の構文を確かめるので、型の誤りより先に出る
		return fmt.Errorf("decoding upstream response: %w", domain.NewInvalidUpstreamResponse("%w", err))
	}
	return fmt.Errorf("decoding upstream response: %w: %w", domain.ErrUpstreamInvalidShape, err)
}

func missingFieldError(name string) error {
	return fmt.Errorf("%w: missing %s", domain.ErrUpstreamInvalidShape, name)
}
