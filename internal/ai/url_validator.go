package ai

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

var (
	// CGNAT 100.64.0.0/10
	cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")
	// Cloud metadata IPv6 AWS/GCP ULA
	awsMetadataIPv6 = netip.MustParseAddr("fd00:ec2::254")
)

// ValidateCustomBaseURL enforces anti-SSRF rules on user-supplied AI endpoint URLs.
// Empty string returns "", nil (caller should use the provider's default URL).
func ValidateCustomBaseURL(raw string, allowLocal bool) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("format base URL tidak valid")
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "https" && !(allowLocal && scheme == "http") {
		return "", fmt.Errorf("base URL wajib menggunakan skema https://")
	}
	if parsed.User != nil {
		return "", fmt.Errorf("base URL tidak boleh mengandung kredensial userinfo")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fmt.Errorf("base URL tidak boleh mengandung query string atau fragment")
	}
	host := parsed.Hostname()
	if host == "" {
		return "", fmt.Errorf("host base URL wajib diisi")
	}

	if err := checkHostSafety(context.Background(), host, allowLocal); err != nil {
		return "", err
	}

	if scheme == "http" && allowLocal {
		// Allow http only on loopback/private hosts when explicitly enabled.
		if ip, err := netip.ParseAddr(host); err == nil {
			if !ip.IsLoopback() && !ip.IsPrivate() {
				return "", fmt.Errorf("skema http:// hanya diizinkan untuk host lokal/LAN saat AI_ALLOW_LOCAL_URLS=true")
			}
		} else if !strings.EqualFold(host, "localhost") {
			return "", fmt.Errorf("skema http:// hanya diizinkan untuk localhost atau IP LAN")
		}
	}

	parsed.Path = strings.TrimRight(parsed.Path, "/")
	return strings.TrimRight(parsed.String(), "/"), nil
}

func checkHostSafety(ctx context.Context, host string, allowLocal bool) error {
	if strings.EqualFold(host, "metadata.google.internal") || strings.EqualFold(host, "metadata") {
		return fmt.Errorf("host metadata cloud diblokir")
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return checkAddrSafety(addr.Unmap(), allowLocal)
	}
	if strings.EqualFold(host, "localhost") {
		if !allowLocal {
			return fmt.Errorf("host localhost diblokir untuk alasan keamanan (SSRF)")
		}
		return nil
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupNetIP(lookupCtx, "ip", host)
	if err != nil {
		// Reject unresolvable hosts only? Allow validation error with generic message.
		return fmt.Errorf("host base URL tidak dapat diresolusi")
	}
	if len(ips) == 0 {
		return fmt.Errorf("host base URL tidak memiliki alamat IP valid")
	}
	for _, ip := range ips {
		if err := checkAddrSafety(ip.Unmap(), allowLocal); err != nil {
			return err
		}
	}
	return nil
}

func checkAddrSafety(addr netip.Addr, allowLocal bool) error {
	// Always block link-local / cloud metadata addresses (e.g. 169.254.169.254, fe80::/10).
	if addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() || addr == awsMetadataIPv6 {
		return fmt.Errorf("alamat IP metadata/link-local/unspecified diblokir")
	}
	if !allowLocal {
		if addr.IsLoopback() || addr.IsPrivate() || cgnatPrefix.Contains(addr) {
			return fmt.Errorf("alamat IP internal/loopback/private diblokir (SSRF)")
		}
	}
	return nil
}

// NewSafeHTTPClient builds an HTTP client that disables redirects and validates
// resolved destination IPs at dial time to defend against DNS rebinding SSRF.
func NewSafeHTTPClient(timeout time.Duration, allowLocal bool) *http.Client {
	if timeout <= 0 {
		timeout = 45 * time.Second
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		MaxIdleConns:          50,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			if err := checkHostSafety(ctx, host, allowLocal); err != nil {
				return nil, err
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(host, port))
		},
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		// Disable automatic redirects to prevent open-redirect / SSRF bypasses.
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}
