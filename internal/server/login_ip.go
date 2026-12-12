package server

import (
	"fmt"
	"net/http"
	"net/netip"
	"strings"
)

type proxyList []netip.Prefix

func parseProxies(raw string) (proxyList, error) {
	var list proxyList
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if ip, err := netip.ParseAddr(part); err == nil {
			ip = ip.Unmap()
			list = append(list, netip.PrefixFrom(ip, ip.BitLen()))
			continue
		}
		prefix, err := netip.ParsePrefix(part)
		if err != nil {
			return nil, fmt.Errorf("可信代理 IP 或网段无效: %q", part)
		}
		list = append(list, prefix)
	}
	return list, nil
}

func (proxies proxyList) trusted(ip netip.Addr) bool {
	for _, prefix := range proxies {
		if prefix.Contains(ip) {
			return true
		}
	}
	return false
}

func parseLoginIP(value string) netip.Addr {
	if addr, err := netip.ParseAddrPort(value); err == nil {
		return addr.Addr().Unmap().WithZone("")
	}
	ip, _ := netip.ParseAddr(value)
	return ip.Unmap().WithZone("")
}

// 从直连地址开始，只有当前一跳是已配置的代理时才继续向前取地址。
func (proxies proxyList) loginIP(r *http.Request) string {
	ip := parseLoginIP(r.RemoteAddr)
	if !ip.IsValid() {
		return ""
	}
	if !proxies.trusted(ip) {
		return ip.String()
	}
	chain := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(chain) - 1; i >= 0 && proxies.trusted(ip); i-- {
		next := parseLoginIP(strings.TrimSpace(chain[i]))
		if !next.IsValid() {
			break
		}
		ip = next
	}
	return ip.String()
}
