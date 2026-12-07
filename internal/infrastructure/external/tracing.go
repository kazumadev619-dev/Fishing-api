package external

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
)

// secretParams は API キーを渡すクエリの名前（OpenWeatherMap の appid、Google Maps の key）。
var secretParams = []string{"appid", "key"}

type rawQueryKey struct{}

// tracedTransport はスパンと traceparent を足す Transport。
// otelhttp は url.full に appid・key を載せるので、クエリは otelhttp に渡る前に外し、送る直前に戻す。
func tracedTransport(base http.RoundTripper) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	traced := otelhttp.NewTransport(restoreQuery{base})
	return roundTripper(func(r *http.Request) (*http.Response, error) {
		c := r.Clone(context.WithValue(r.Context(), rawQueryKey{}, r.URL.RawQuery))
		c.URL.RawQuery = ""
		return traced.RoundTrip(c)
	})
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type restoreQuery struct{ base http.RoundTripper }

func (t restoreQuery) RoundTrip(r *http.Request) (*http.Response, error) {
	c := r.Clone(r.Context())
	c.URL.RawQuery, _ = r.Context().Value(rawQueryKey{}).(string)
	resp, err := t.base.RoundTrip(c)
	// otelhttp はエラー文をスパンに残すので、ここで伏せる。
	return resp, redactError(err, c.URL)
}

// redact は s の中の API キー（u のクエリの値）を伏せる。
func redact(s string, u *url.URL) string {
	q := u.Query()
	for _, p := range secretParams {
		if v := q.Get(p); v != "" {
			s = strings.ReplaceAll(s, v, "REDACTED")
		}
	}
	return s
}

// redactError はエラー文にキーが入るときだけ作り直す（それ以外は errors.Is のために元のまま返す）。
func redactError(err error, u *url.URL) error {
	if err == nil {
		return nil
	}
	if msg := redact(err.Error(), u); msg != err.Error() {
		return errors.New(msg)
	}
	return err
}
