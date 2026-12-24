package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

var errCanvasCredentialsChanged = errors.New("Canvas 连接配置已更新，请重新发起同步。")

func newCanvasHTTPClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		resolved, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		for _, addr := range resolved {
			if !isPublicCanvasIP(addr.IP) {
				return nil, errors.New("Canvas 域名解析到非公网地址")
			}
		}
		var lastErr error
		for _, addr := range resolved {
			conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(addr.IP.String(), port))
			if err == nil {
				return conn, nil
			}
			lastErr = err
		}
		if lastErr == nil {
			lastErr = errors.New("Canvas 域名没有可用地址")
		}
		return nil, lastErr
	}
	return &http.Client{Timeout: 20 * time.Second, Transport: transport}
}

func isPublicCanvasIP(ip net.IP) bool {
	return ip.IsGlobalUnicast() && !ip.IsPrivate()
}

type canvasSession struct {
	client       http.Client
	origin       *url.URL
	token        string
	stillCurrent func() bool
}

func (c *CanvasBridge) newCanvasSession(origin *url.URL, token string, stillCurrent func() bool) *canvasSession {
	s := &canvasSession{client: *c.httpClient, origin: origin, token: token, stillCurrent: stillCurrent}
	if c.AllowTestHTTP {
		s.client.Transport = http.DefaultTransport
	}
	s.client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 || !sameCanvasOrigin(origin, req.URL) {
			return errors.New("Canvas 重定向地址无效")
		}
		return s.checkCredentials()
	}
	return s
}

func sameCanvasOrigin(origin, target *url.URL) bool {
	return target != nil && target.User == nil && target.Fragment == "" &&
		origin.Scheme == target.Scheme && strings.EqualFold(canvasHost(origin), canvasHost(target))
}

func canvasHost(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = "443"
		if u.Scheme == "http" {
			port = "80"
		}
	}
	return net.JoinHostPort(u.Hostname(), port)
}

func (s *canvasSession) checkCredentials() error {
	if s.stillCurrent != nil && !s.stillCurrent() {
		return errCanvasCredentialsChanged
	}
	return nil
}

const (
	canvasMaxPageBytes = 4 * 1024 * 1024
	canvasMaxPages     = 1000
)

func fetchCanvasPages[T any](ctx context.Context, s *canvasSession, endpoint string) ([]T, error) {
	pageURL, err := url.Parse(endpoint)
	if err != nil {
		return nil, err
	}
	var all []T
	visited := make(map[string]bool)
	for pageURL != nil {
		if !sameCanvasOrigin(s.origin, pageURL) {
			return nil, errors.New("Canvas 分页链接离开了配置域名")
		}
		if visited[pageURL.String()] || len(visited) >= canvasMaxPages {
			return nil, errors.New("Canvas 分页链接重复或页数超限")
		}
		visited[pageURL.String()] = true
		var page []T
		pageURL, err = s.fetchPage(ctx, pageURL, &page)
		if err != nil {
			return nil, err
		}
		all = append(all, page...)
	}
	return all, nil
}

func (s *canvasSession) fetchPage(ctx context.Context, endpoint *url.URL, out any) (*url.URL, error) {
	if err := s.checkCredentials(); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+s.token)
	req.Header.Set("Accept", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		if errors.Is(err, errCanvasCredentialsChanged) {
			return nil, errCanvasCredentialsChanged
		}
		return nil, errors.New("无法连接 Canvas 接口或验证重定向地址")
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, fmt.Errorf("Canvas Token 无效或缺少只读权限（HTTP %d）", resp.StatusCode)
	case http.StatusOK:
	default:
		return nil, fmt.Errorf("Canvas 接口返回 HTTP %d", resp.StatusCode)
	}
	payload, err := io.ReadAll(io.LimitReader(resp.Body, canvasMaxPageBytes+1))
	if err != nil {
		return nil, fmt.Errorf("读取 Canvas 分页失败: %w", err)
	}
	if len(payload) > canvasMaxPageBytes {
		return nil, errors.New("Canvas 分页响应超过大小限制")
	}
	if json.Unmarshal(payload, out) != nil || strings.TrimSpace(string(payload)) == "null" {
		return nil, errors.New("Canvas 分页响应格式无效")
	}
	return nextCanvasPage(resp.Request.URL, resp.Header.Values("Link"))
}

var canvasLink = regexp.MustCompile(`<([^>]*)>\s*((?:;\s*[\w-]+\s*=\s*(?:"[^"]*"|[^;,\s]*))*)`)
var canvasLinkRel = regexp.MustCompile(`(?i);\s*rel\s*=\s*(?:"([^"]*)"|([^;,\s]*))`)

func nextCanvasPage(current *url.URL, headers []string) (*url.URL, error) {
	for _, header := range headers {
		for _, link := range canvasLink.FindAllStringSubmatch(header, -1) {
			rel := canvasLinkRel.FindStringSubmatch(link[2])
			if rel == nil {
				continue
			}
			for _, name := range strings.Fields(rel[1] + " " + rel[2]) {
				if !strings.EqualFold(name, "next") {
					continue
				}
				next, err := current.Parse(link[1])
				if err != nil || link[1] == "" {
					return nil, errors.New("Canvas 分页链接格式无效")
				}
				return next, nil
			}
		}
	}
	return nil, nil
}

// Probe performs one identity lookup, without importing or retaining user data.
func (c *CanvasBridge) Probe(ctx context.Context, base, token string, current func() bool) (int, error) {
	origin, err := c.ValidateCanvasURL(base)
	if err != nil {
		return 0, err
	}
	u, err := url.Parse(origin)
	if err != nil {
		return 0, err
	}
	session := c.newCanvasSession(u, token, current)
	if err = session.checkCredentials(); err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, "GET", origin+"/api/v1/users/self/profile", nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	session.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := session.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return res.StatusCode, nil
	}
	var profile struct {
		ID json.Number `json:"id"`
	}
	if err = json.NewDecoder(io.LimitReader(res.Body, 256<<10)).Decode(&profile); err != nil || profile.ID == "" {
		return 200, errors.New("invalid Canvas identity")
	}
	return 200, session.checkCredentials()
}
