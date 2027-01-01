package external

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
)

// 接続先を差し替えたときだけ、リダイレクトに従わない。未設定のときは、今までどおり従う。
func TestClients_リダイレクト(t *testing.T) {
	clients := []struct {
		name  string
		fetch func(t *testing.T, baseURL string)
	}{
		{"weather", func(t *testing.T, baseURL string) {
			_, _ = NewWeatherClient(sentinel, baseURL).FetchCurrent(t.Context(), 35, 139, "metric")
		}},
		{"tide", func(t *testing.T, baseURL string) {
			_, _ = NewTideClient(baseURL).FetchTideData(t.Context(), "13", "2", "2026-11-27", "week")
		}},
		{"maps", func(t *testing.T, baseURL string) {
			_, _ = NewMapsClient(sentinel, baseURL).SearchLocations(t.Context(), "静岡", 10)
		}},
	}
	for _, c := range clients {
		for _, override := range []bool{true, false} {
			name, want := c.name+"/未設定なら従う", []string{"stub", "outside"}
			if override {
				name, want = c.name+"/差し替えたら従わない", []string{"stub"}
			}
			t.Run(name, func(t *testing.T) {
				var got []string
				outside := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					got = append(got, "outside")
					_, _ = w.Write([]byte("{}"))
				}))
				defer outside.Close()
				stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					got = append(got, "stub")
					http.Redirect(w, r, outside.URL, http.StatusFound)
				}))
				defer stub.Close()

				// 転送先のほかへの要求は、本番の URL 宛ても含めて stub に送る（本物の外部サービスにつながない）。
				base := http.DefaultTransport
				defer func() { http.DefaultTransport = base }()
				http.DefaultTransport = roundTripper(func(r *http.Request) (*http.Response, error) {
					if "http://"+r.URL.Host != outside.URL {
						r = r.Clone(r.Context())
						r.URL.Scheme, r.URL.Host = "http", stub.Listener.Addr().String()
					}
					return base.RoundTrip(r)
				})

				baseURL := ""
				if override {
					baseURL = stub.URL
				}
				c.fetch(t, baseURL)

				assert.Equal(t, want, got)
			})
		}
	}
}
