package netguard

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"
)

type stubResolver struct {
	records map[string][]string
}

func (s stubResolver) LookupIPAddr(_ context.Context, host string) ([]net.IPAddr, error) {
	ips, ok := s.records[host]
	if !ok {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	out := make([]net.IPAddr, 0, len(ips))
	for _, raw := range ips {
		out = append(out, net.IPAddr{IP: net.ParseIP(raw)})
	}
	return out, nil
}

func TestIsBlockedIP(t *testing.T) {
	blocked := []struct {
		name string
		ip   string
	}{
		{"ipv4_loopback", "127.0.0.1"},
		{"ipv4_loopback_alt", "127.255.255.254"},
		{"rfc1918_10", "10.0.0.1"},
		{"rfc1918_172", "172.16.0.1"},
		{"rfc1918_172_end", "172.31.255.254"},
		{"rfc1918_192", "192.168.1.1"},
		{"cloud_metadata", "169.254.169.254"},
		{"link_local_v4", "169.254.0.1"},
		{"cgnat_metadata", "100.100.100.200"},
		{"unspecified_v4", "0.0.0.0"},
		{"multicast_v4", "224.0.0.1"},
		{"broadcast_v4", "255.255.255.255"},
		{"doc_v4", "192.0.2.1"},
		{"ipv6_loopback", "::1"},
		{"ipv6_unspecified", "::"},
		{"ipv6_ula_fc", "fc00::1"},
		{"ipv6_ula_fd", "fd12:3456:789a::1"},
		{"ipv6_link_local", "fe80::1"},
		{"ipv6_multicast", "ff02::1"},
		{"ipv6_doc", "2001:db8::1"},
		{"ipv4_mapped_loopback", "::ffff:127.0.0.1"},
		{"ipv4_mapped_metadata", "::ffff:169.254.169.254"},
		{"ipv4_mapped_private", "::ffff:10.0.0.5"},
	}

	for _, tc := range blocked {
		t.Run(tc.name, func(t *testing.T) {
			addr := netip.MustParseAddr(tc.ip)
			if !IsBlockedIP(addr) {
				t.Errorf("IsBlockedIP(%s) = false, want true", tc.ip)
			}
		})
	}

	allowed := []string{
		"1.1.1.1",
		"8.8.8.8",
		"93.184.216.34",
		"172.15.255.255",
		"172.32.0.1",
		"2606:4700:4700::1111",
		"2001:4860:4860::8888",
	}

	for _, ip := range allowed {
		t.Run("public_"+ip, func(t *testing.T) {
			addr := netip.MustParseAddr(ip)
			if IsBlockedIP(addr) {
				t.Errorf("IsBlockedIP(%s) = true, want false", ip)
			}
		})
	}
}

func TestValidateHostAndOverride(t *testing.T) {
	allow := false
	p := NewPolicy(func() bool { return allow }, nil)
	p.Resolver = stubResolver{
		records: map[string][]string{
			"public.example":  {"93.184.216.34"},
			"mixed.example":   {"93.184.216.34", "10.0.0.5"},
			"private.example": {"192.168.1.10"},
			"meta.example":    {"169.254.169.254"},
		},
	}

	ctx := context.Background()

	ip, err := p.ValidateHost(ctx, "public.example")
	if err != nil || ip.String() != "93.184.216.34" {
		t.Fatalf("public.example = (%v, %v), want 93.184.216.34", ip, err)
	}

	for _, host := range []string{"mixed.example", "private.example", "meta.example", "127.0.0.1", "::1"} {
		if _, err := p.ValidateHost(ctx, host); !errors.Is(err, ErrPrivateDestination) {
			t.Errorf("ValidateHost(%s) err = %v, want ErrPrivateDestination", host, err)
		}
	}

	allow = true
	if ip, err := p.ValidateHost(ctx, "private.example"); err != nil || ip.String() != "192.168.1.10" {
		t.Fatalf("with override ValidateHost(private.example) = (%v, %v), want 192.168.1.10", ip, err)
	}
}

func TestValidateWebhookURL(t *testing.T) {
	p := NewPolicy(nil, ParseAllowedPorts("80,443"))
	p.Resolver = stubResolver{
		records: map[string][]string{
			"hooks.example": {"93.184.216.34"},
			"redis":         {"10.0.0.9"},
		},
	}

	ctx := context.Background()

	if err := p.ValidateWebhookURL(ctx, "https://hooks.example/events"); err != nil {
		t.Fatalf("valid webhook rejected: %v", err)
	}

	if err := p.ValidateWebhookURL(ctx, "https://user:pass@hooks.example/events"); !errors.Is(err, ErrEmbeddedCredentials) {
		t.Errorf("embedded credentials err = %v, want ErrEmbeddedCredentials", err)
	}

	if err := p.ValidateWebhookURL(ctx, "https://hooks.example:8443/events"); !errors.Is(err, ErrDisallowedPort) {
		t.Errorf("non-standard port err = %v, want ErrDisallowedPort", err)
	}

	if err := p.ValidateWebhookURL(ctx, "http://redis/ping"); !errors.Is(err, ErrPrivateDestination) {
		t.Errorf("private host err = %v, want ErrPrivateDestination", err)
	}

	pCustom := NewPolicy(nil, ParseAllowedPorts("80,443,8443"))
	pCustom.Resolver = p.Resolver
	if err := pCustom.ValidateWebhookURL(ctx, "https://hooks.example:8443/events"); err != nil {
		t.Fatalf("allowlisted port 8443 rejected: %v", err)
	}
}

func TestNewHTTPClientBlocksLoopbackAndRedirects(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	p := NewPolicy(nil, nil)
	client := p.NewHTTPClient(2 * time.Second)

	resp, err := client.Get(srv.URL)
	if err == nil {
		resp.Body.Close()
		t.Fatal("expected loopback request to be blocked")
	}
	if !errors.Is(err, ErrPrivateDestination) {
		t.Fatalf("err = %v, want ErrPrivateDestination", err)
	}

	allow := true
	pAllowed := NewPolicy(func() bool { return allow }, nil)
	allowedClient := pAllowed.NewHTTPClient(2 * time.Second)
	resp, err = allowedClient.Get(srv.URL)
	if err != nil {
		t.Fatalf("expected request to succeed with override: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}

	redirectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
	}))
	defer redirectSrv.Close()

	calls := 0
	pRebind := NewPolicy(func() bool {
		calls++
		return calls == 1
	}, nil)
	rebindClient := pRebind.NewHTTPClient(2 * time.Second)
	resp, err = rebindClient.Get(redirectSrv.URL)
	if err == nil {
		resp.Body.Close()
		t.Fatal("expected redirect to metadata IP to be blocked")
	}
	if !errors.Is(err, ErrPrivateDestination) {
		t.Fatalf("redirect err = %v, want ErrPrivateDestination", err)
	}
}
