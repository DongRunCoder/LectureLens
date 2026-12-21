package asr

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/gorilla/websocket"
)

// Gorilla supports plain CONNECT and SOCKS5. For HTTPS proxies establish
// TLS to the proxy before it performs CONNECT and the inner provider TLS.
func liveDialer(proxy func(*http.Request) (*url.URL, error)) websocket.Dialer {
	if proxy == nil {
		proxy = http.ProxyFromEnvironment
	}
	var secure *url.URL
	return websocket.Dialer{
		HandshakeTimeout: 8 * time.Second,
		Proxy: func(req *http.Request) (*url.URL, error) {
			u, err := proxy(req)
			if err != nil || u == nil || u.Scheme != "https" {
				return u, err
			}
			secure = u
			clone := *u
			clone.Scheme = "http"
			if clone.Port() == "" {
				clone.Host = net.JoinHostPort(clone.Hostname(), "443")
			}
			return &clone, nil
		},
		NetDialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			var conn net.Conn
			var err error
			if secure == nil {
				conn, err = (&net.Dialer{}).DialContext(ctx, network, address)
			} else {
				dialer := tls.Dialer{Config: &tls.Config{ServerName: secure.Hostname(), MinVersion: tls.VersionTLS12}}
				conn, err = dialer.DialContext(ctx, network, address)
			}
			if err == nil {
				if deadline, ok := ctx.Deadline(); ok {
					conn.SetDeadline(deadline)
				}
			}
			return conn, err
		},
	}
}
