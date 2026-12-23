package webhooks

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ValidateTargetURL enforces the v1 targeting policy:
//   - https only (http allowed only when allowPrivate is set, for LAN sinks),
//   - host must resolve and every resolved IP must be global-unicast unless
//     allowPrivate (the webhooks.allow_private_targets setting) is on,
//   - no URL credentials, no bare hostnames.
//
// It returns the validated URL plus the resolved IPs; the delivery worker pins
// those IPs at dial time for the same attempt, so a DNS answer that changes
// after validation (rebinding) cannot steer the connect. Redirect hops are
// re-validated with the same policy before the request reaches them.
func ValidateTargetURL(raw string, allowPrivate bool) (*url.URL, []net.IP, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, nil, fmt.Errorf("invalid URL: %w", err)
	}
	if u.Scheme != "https" && !(allowPrivate && u.Scheme == "http") {
		return nil, nil, fmt.Errorf("scheme %q not allowed (https required)", u.Scheme)
	}
	if u.User != nil {
		return nil, nil, fmt.Errorf("URL credentials are not allowed")
	}
	host := u.Hostname()
	if host == "" {
		return nil, nil, fmt.Errorf("missing host")
	}
	if ip := net.ParseIP(host); ip != nil {
		if !allowPrivate && !globalIP(ip) {
			return nil, nil, fmt.Errorf("target %s is not a public address", ip)
		}
		return u, []net.IP{ip}, nil
	}
	if !strings.Contains(host, ".") {
		return nil, nil, fmt.Errorf("bare hostnames are not allowed")
	}
	resolver := &net.Resolver{PreferGo: true}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ips, err := resolver.LookupHost(ctx, host)
	if err != nil {
		return nil, nil, fmt.Errorf("host %q does not resolve: %w", host, err)
	}
	parsed := make([]net.IP, 0, len(ips))
	for _, s := range ips {
		ip := net.ParseIP(s)
		if ip == nil {
			return nil, nil, fmt.Errorf("host %q resolved to an invalid address", host)
		}
		if !allowPrivate && !globalIP(ip) {
			return nil, nil, fmt.Errorf("host %q resolves to a non-public address (%s)", host, ip)
		}
		parsed = append(parsed, ip)
	}
	if len(parsed) == 0 {
		return nil, nil, fmt.Errorf("host %q has no usable addresses", host)
	}
	return u, parsed, nil
}

// globalIP rejects loopback, RFC1918, link-local (incl. the 169.254 metadata
// endpoint), CGNAT and other non-globals, mirroring the SSRF default-deny.
func globalIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return false
	}
	if ip4 := ip.To4(); ip4 != nil {
		switch {
		case ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127: // CGNAT 100.64.0.0/10
			return false
		case ip4[0] == 192 && ip4[1] == 0 && ip4[2] == 0: // IETF protocol-space
			return false
		case ip4[0] == 198 && ip4[1] == 18: // benchmarking range
			return false
		case ip4[0] == 192 && ip4[1] == 88 && ip4[2] == 99: // 6to4 relay anycast
			return false
		}
	}
	return true
}

// maxRedirectHops bounds the redirect chain a delivery may follow; the hop
// cap stops loops, the per-hop validation stops escapes.
const maxRedirectHops = 5

// newAttemptClient builds the per-attempt delivery client. The validated IPs
// for the target host are pinned in the dialer so the connect goes to the
// addresses that passed validation (DNS-rebinding TOCTOU closed); every
// redirect hop is re-validated against the same policy *before* the signed
// request is sent to it, and each accepted hop's freshly resolved addresses
// are pinned the same way. A refused hop aborts the whole request, so the
// signature never reaches a non-public target.
func newAttemptClient(timeout time.Duration, allowPrivate bool, pinned map[string][]string) *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if host, port, err := net.SplitHostPort(addr); err == nil {
				if ips, ok := pinned[host]; ok && len(ips) > 0 {
					addr = net.JoinHostPort(ips[0], port)
				}
			}
			return dialer.DialContext(ctx, network, addr)
		},
		MaxIdleConns:        4,
		IdleConnTimeout:     30 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second,
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirectHops {
				return errors.New("webhook redirect chain too long")
			}
			_, ips, err := ValidateTargetURL(req.URL.String(), allowPrivate)
			if err != nil {
				return fmt.Errorf("redirect target refused: %w", err)
			}
			if host := req.URL.Hostname(); len(ips) > 0 {
				lits := make([]string, 0, len(ips))
				for _, ip := range ips {
					lits = append(lits, ip.String())
				}
				pinned[host] = lits
			}
			return nil
		},
	}
}
