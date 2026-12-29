package netguard

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

var (
	ErrPrivateDestination  = errors.New("destination resolves to a private or reserved address")
	ErrEmbeddedCredentials = errors.New("url must not contain embedded credentials")
	ErrDisallowedPort      = errors.New("url port is not allowed")
	ErrInvalidDestination  = errors.New("invalid destination host")
	ErrTooManyRedirects    = errors.New("stopped after 5 redirects")
)

var blockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("224.0.0.0/4"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("255.255.255.255/32"),
	netip.MustParsePrefix("::/128"),
	netip.MustParsePrefix("::1/128"),
	netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("fe80::/10"),
	netip.MustParsePrefix("ff00::/8"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("100::/64"),
}

type Resolver interface {
	LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error)
}

type Policy struct {
	AllowPrivate        func() bool
	AllowedWebhookPorts map[int]bool
	Resolver            Resolver
}

func DefaultAllowedWebhookPorts() map[int]bool {
	return map[int]bool{80: true, 443: true}
}

func ParseAllowedPorts(raw string) map[int]bool {
	ports := DefaultAllowedWebhookPorts()
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ports
	}
	parsed := make(map[int]bool)
	for _, part := range strings.Split(trimmed, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		n, err := strconv.Atoi(part)
		if err != nil || n < 1 || n > 65535 {
			continue
		}
		parsed[n] = true
	}
	if len(parsed) == 0 {
		return ports
	}
	return parsed
}

func NewPolicy(allowPrivate func() bool, allowedPorts map[int]bool) *Policy {
	if len(allowedPorts) == 0 {
		allowedPorts = DefaultAllowedWebhookPorts()
	}
	return &Policy{
		AllowPrivate:        allowPrivate,
		AllowedWebhookPorts: allowedPorts,
		Resolver:            net.DefaultResolver,
	}
}

func IsBlockedIP(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	addr = addr.Unmap()
	if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() {
		return true
	}
	for _, p := range blockedPrefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func (p *Policy) allowPrivate() bool {
	if p == nil || p.AllowPrivate == nil {
		return false
	}
	return p.AllowPrivate()
}

func (p *Policy) resolver() Resolver {
	if p != nil && p.Resolver != nil {
		return p.Resolver
	}
	return net.DefaultResolver
}

func (p *Policy) allowedPorts() map[int]bool {
	if p != nil && len(p.AllowedWebhookPorts) > 0 {
		return p.AllowedWebhookPorts
	}
	return DefaultAllowedWebhookPorts()
}

func (p *Policy) ValidateHost(ctx context.Context, host string) (netip.Addr, error) {
	host = strings.TrimSpace(host)
	host = strings.TrimPrefix(host, "[")
	host = strings.TrimSuffix(host, "]")
	if host == "" {
		return netip.Addr{}, ErrInvalidDestination
	}

	if ip, err := netip.ParseAddr(host); err == nil {
		ip = ip.Unmap()
		if !p.allowPrivate() && IsBlockedIP(ip) {
			return netip.Addr{}, ErrPrivateDestination
		}
		return ip, nil
	}

	addrs, err := p.resolver().LookupIPAddr(ctx, host)
	if err != nil {
		return netip.Addr{}, err
	}
	if len(addrs) == 0 {
		return netip.Addr{}, fmt.Errorf("%w: no addresses for %s", ErrInvalidDestination, host)
	}

	var first netip.Addr
	for _, a := range addrs {
		ip, ok := netip.AddrFromSlice(a.IP)
		if !ok {
			continue
		}
		ip = ip.Unmap()
		if !p.allowPrivate() && IsBlockedIP(ip) {
			return netip.Addr{}, ErrPrivateDestination
		}
		if !first.IsValid() {
			first = ip
		}
	}
	if !first.IsValid() {
		return netip.Addr{}, ErrInvalidDestination
	}
	return first, nil
}

func (p *Policy) ValidateWebhookURL(ctx context.Context, raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return errors.New("url is required")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("invalid url")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("url must use http or https")
	}
	if u.User != nil {
		return ErrEmbeddedCredentials
	}
	host := u.Hostname()
	if host == "" {
		return errors.New("url must include a host")
	}

	port := 80
	if u.Scheme == "https" {
		port = 443
	}
	if rawPort := u.Port(); rawPort != "" {
		n, err := strconv.Atoi(rawPort)
		if err != nil || n < 1 || n > 65535 {
			return ErrDisallowedPort
		}
		port = n
	}
	if !p.allowPrivate() && !p.allowedPorts()[port] {
		return ErrDisallowedPort
	}

	_, err = p.ValidateHost(ctx, host)
	return err
}

func (p *Policy) DialContext(ctx context.Context, network, addr string, timeout time.Duration) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidDestination, err)
	}
	ip, err := p.ValidateHost(ctx, host)
	if err != nil {
		return nil, err
	}
	dialer := &net.Dialer{Timeout: timeout}
	return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
}

func (p *Policy) NewHTTPClient(timeout time.Duration) *http.Client {
	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return p.DialContext(ctx, network, addr, timeout)
		},
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return ErrTooManyRedirects
			}
			return p.ValidateWebhookURL(req.Context(), req.URL.String())
		},
	}
}
