package httpx

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"

	"github.com/gin-gonic/gin"
)

// TrustedProxies is a parsed proxy allowlist.
type TrustedProxies []netip.Prefix

// ParseTrustedProxies parses IPs and CIDR ranges. An empty list trusts none.
func ParseTrustedProxies(entries []string) (TrustedProxies, error) {
	out := make(TrustedProxies, 0, len(entries))
	for _, raw := range entries {
		value := strings.TrimSpace(raw)
		if value == "" {
			continue
		}
		if strings.Contains(value, "/") {
			prefix, err := netip.ParsePrefix(value)
			if err != nil {
				return nil, fmt.Errorf("invalid proxy CIDR %q: %w", value, err)
			}
			out = append(out, prefix.Masked())
			continue
		}
		addr, err := netip.ParseAddr(value)
		if err != nil {
			return nil, fmt.Errorf("invalid proxy IP %q: %w", value, err)
		}
		addr = addr.Unmap()
		out = append(out, netip.PrefixFrom(addr, addr.BitLen()))
	}
	return out, nil
}

func (p TrustedProxies) contains(addr netip.Addr) bool {
	addr = addr.Unmap()
	for _, prefix := range p {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

func parseIP(value string) (netip.Addr, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return netip.Addr{}, false
	}
	if host, _, err := net.SplitHostPort(value); err == nil {
		value = host
	}
	value = strings.Trim(value, "[]")
	addr, err := netip.ParseAddr(value)
	if err != nil {
		return netip.Addr{}, false
	}
	return addr.Unmap(), true
}

// ClientIP resolves the client IP. Proxy headers are used only when the direct
// peer is in trusted. X-Forwarded-For is walked from right to left.
func ClientIP(r *http.Request, trusted TrustedProxies) string {
	if r == nil {
		return ""
	}
	peer, ok := parseIP(r.RemoteAddr)
	if !ok {
		return ""
	}
	if !trusted.contains(peer) {
		return peer.String()
	}
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		parts := strings.Split(xff, ",")
		var leftmost netip.Addr
		for i := len(parts) - 1; i >= 0; i-- {
			addr, ok := parseIP(parts[i])
			if !ok {
				continue
			}
			leftmost = addr
			if !trusted.contains(addr) {
				return addr.String()
			}
		}
		if leftmost.IsValid() {
			return leftmost.String()
		}
	}
	if realIP := r.Header.Get("X-Real-IP"); realIP != "" {
		if addr, ok := parseIP(realIP); ok && !trusted.contains(addr) {
			return addr.String()
		}
	}
	return peer.String()
}

const clientIPKey = "fsb.client_ip"

// ClientIPMiddleware stores the resolved IP in the Gin context.
func ClientIPMiddleware(trusted TrustedProxies) gin.HandlerFunc {
	return func(c *gin.Context) {
		ip := ClientIP(c.Request, trusted)
		c.Set(clientIPKey, ip)
		c.Request = c.Request.WithContext(contextWithClientIP(c.Request.Context(), ip))
		c.Next()
	}
}

// ClientIPFromRequest returns the resolved IP for a Gin request.
func ClientIPFromContext(c *gin.Context) string {
	if c == nil {
		return ""
	}
	if ip := c.GetString(clientIPKey); ip != "" {
		return ip
	}
	return c.ClientIP()
}
