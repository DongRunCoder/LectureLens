package llm

import (
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
)

func (c *DeepSeekClient) SetTransport(t *http.Transport) { c.httpClient.Transport = t }

// Resolve once, reject mixed public/private answers and pin the CONNECT/Dial
// destination while preserving the original TLS identity and HTTP Host.
func (c *DeepSeekClient) send(req *http.Request, target ChatRouteTarget) (*http.Response, error) {
	if target.local() {
		if req.URL.Hostname() != "127.0.0.1" {
			return nil, errors.New("invalid local route")
		}
		return localClient().Do(req)
	}
	if target.Provider != "custom" {
		return c.httpClient.Do(req)
	}
	tr, ok := c.httpClient.Transport.(*http.Transport)
	if !ok {
		tr = http.DefaultTransport.(*http.Transport)
	}
	client := *c.httpClient
	client.Transport = PublicTransport{Base: tr}
	client.CheckRedirect = noRedirect
	return client.Do(req)
}

// PublicTransport pins HTTPS requests to verified public addresses, even
// when an HTTP CONNECT or SOCKS proxy is used.
type PublicTransport struct{ Base *http.Transport }

func (t PublicTransport) RoundTrip(original *http.Request) (*http.Response, error) {
	req := original.Clone(original.Context())
	host := req.URL.Hostname()
	denied := errors.New("invalid custom endpoint")
	if req.URL.Scheme != "https" || req.URL.User != nil {
		return nil, denied
	}
	ips, err := net.DefaultResolver.LookupNetIP(req.Context(), "ip", host)
	if err != nil || len(ips) == 0 {
		return nil, denied
	}
	for _, ip := range ips {
		if !secrets.PublicAddress(ip) {
			return nil, denied
		}
	}
	tr := t.Base.Clone()
	if tr.Proxy != nil {
		proxy, err := tr.Proxy(req)
		if err != nil {
			return nil, err
		}
		tr.Proxy = http.ProxyURL(proxy)
	}
	tr.DisableKeepAlives = true
	tr.TLSClientConfig = &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	port := req.URL.Port()
	if port == "" {
		port = "443"
	}
	ip := ips[0].Unmap()
	for _, a := range ips {
		if a.Unmap().Is4() {
			ip = a.Unmap()
			break
		}
	}
	req.Host = req.URL.Host
	req.URL.Host = net.JoinHostPort(ip.String(), port)
	return tr.RoundTrip(req)
}
func (t ChatRouteTarget) local() bool { return t.Provider == "ollama" || t.Provider == "lmstudio" }

// IsBuiltinEmbeddingHost reports whether u targets a built-in official
// embedding/reranker provider over standard HTTPS without embedded credentials.
func IsBuiltinEmbeddingHost(u *url.URL) bool {
	if u == nil || u.Scheme != "https" || u.User != nil {
		return false
	}
	port := u.Port()
	if port != "" && port != "443" {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	return host == "dashscope.aliyuncs.com" || host == "api.siliconflow.cn"
}

// IsBuiltinEmbeddingURL reports whether raw parses to a built-in official
// embedding/reranker host.
func IsBuiltinEmbeddingURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && IsBuiltinEmbeddingHost(u)
}

// EmbeddingTransport bypasses local DNS IP pinning only for hardcoded built-in
// official embedding/reranker hosts (matching DeepSeekClient's non-custom route
// policy so TUN/Fake-IP proxies work), while keeping strict PublicTransport
// SSRF protection for all user-supplied custom endpoints.
type EmbeddingTransport struct{ Base *http.Transport }

func (t EmbeddingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if IsBuiltinEmbeddingHost(req.URL) {
		base := t.Base
		if base == nil {
			base = http.DefaultTransport.(*http.Transport)
		}
		return base.RoundTrip(req)
	}
	return PublicTransport{Base: t.Base}.RoundTrip(req)
}
