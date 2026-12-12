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

const forwardedFor = "X-Forwarded-For"

// 单地址头的预设和自动识别顺序。X-Forwarded-For 单独按可信链处理。
var clientIPPresets = []struct {
	Provider string `json:"provider"`
	Header   string `json:"header"`
}{
	{"Cloudflare IPv6", "CF-Connecting-IPv6"},
	{"Cloudflare", "CF-Connecting-IP"},
	{"腾讯云 EdgeOne", "EO-Connecting-IP"},
	{"阿里云 CDN / DCDN", "Ali-Cdn-Real-Ip"},
	{"阿里云 ESA", "Ali-Real-Client-IP"},
	{"Amazon CloudFront", "CloudFront-Viewer-Address"},
	{"Azure Front Door", "X-Azure-ClientIP"},
	{"Fastly", "Fastly-Client-IP"},
	{"Akamai / Cloudflare Enterprise", "True-Client-IP"},
	{"自建反代", "X-Real-IP"},
}

func normalizeClientIPHeader(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	// X-Forwarded-For 即使只有一个值，也始终按代理链处理。
	if name == "" || strings.EqualFold(name, forwardedFor) {
		return "", nil
	}
	if strings.EqualFold(name, "auto") {
		return "auto", nil
	}
	for _, preset := range clientIPPresets {
		if strings.EqualFold(name, preset.Header) {
			return preset.Header, nil
		}
	}
	if len(name) > 128 {
		return "", fmt.Errorf("访客 IP 请求头名称过长")
	}
	for _, c := range name {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return "", fmt.Errorf("访客 IP 请求头名称无效，请填写单个头名，如 X-Real-IP")
		}
	}
	return name, nil
}

func parseLoginIP(value string) netip.Addr {
	if addr, err := netip.ParseAddrPort(value); err == nil {
		return addr.Addr().Unmap().WithZone("")
	}
	ip, _ := netip.ParseAddr(value)
	return ip.Unmap().WithZone("")
}

func forwardedIP(value string) netip.Addr {
	if strings.Contains(value, "%") { // 接口区域标识只对直连地址有意义
		return netip.Addr{}
	}
	ip := parseLoginIP(strings.TrimSpace(value))
	if ip.IsUnspecified() || ip.IsMulticast() {
		return netip.Addr{}
	}
	return ip
}

func singleHeaderIP(r *http.Request, header string) netip.Addr {
	values := r.Header.Values(header)
	if len(values) != 1 {
		return netip.Addr{}
	}
	return forwardedIP(values[0])
}

func (proxies proxyList) loginIP(r *http.Request, header string) string {
	ip := parseLoginIP(r.RemoteAddr)
	if !ip.IsValid() {
		return ""
	}
	if !proxies.trusted(ip) {
		return ip.String()
	}
	// CDN 可在边缘写入访客地址，而后续反代可能只在 XFF 中保留 CDN 节点。
	// 仅在管理员选择自动识别时才尝试其他厂商的头。
	if header == "auto" {
		for _, preset := range clientIPPresets {
			if visitor := singleHeaderIP(r, preset.Header); visitor.IsValid() {
				return visitor.String()
			}
		}
	} else if header != "" {
		if visitor := singleHeaderIP(r, header); visitor.IsValid() {
			return visitor.String()
		}
	}
	// 按从近到远的顺序剥离可信代理，遇到非可信或无效的一跳就停止。
	chain := strings.Split(strings.Join(r.Header.Values(forwardedFor), ","), ",")
	for i := len(chain) - 1; i >= 0 && proxies.trusted(ip); i-- {
		next := forwardedIP(chain[i])
		if !next.IsValid() {
			break
		}
		ip = next
	}
	return ip.String()
}
