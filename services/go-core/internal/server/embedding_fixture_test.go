package server

import (
	"fmt"
	"net/http"
	"net/url"
)

// Test transport maps public HTTPS configuration to the isolated provider
// without exempting loopback addresses from production URL validation.
type embeddingFixtures map[string]string

func (routes embeddingFixtures) RoundTrip(r *http.Request) (*http.Response, error) {
	target, exists := routes[r.URL.Host]
	if !exists {
		return nil, fmt.Errorf("unknown fixture host")
	}
	u, err := url.Parse(target)
	if err != nil {
		return nil, err
	}
	local := r.Clone(r.Context())
	local.URL.Host = u.Host
	local.URL.Scheme = u.Scheme
	local.Host = u.Host
	return http.DefaultTransport.RoundTrip(local)
}
