package server

import (
	"net/http/httptest"
	"testing"
)

func TestLoginIP(t *testing.T) {
	trusted, err := parseProxies("127.0.0.1, ::1, 192.0.2.0/24")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parseProxies("invalid"); err == nil {
		t.Fatal("应拒绝无效的可信代理地址")
	}
	for _, tc := range []struct {
		proxies                 proxyList
		remote, forwarded, want string
	}{
		{nil, "127.0.0.1:8097", "203.0.113.9", "127.0.0.1"},
		{nil, "[2001:db8::1]:1234", "", "2001:db8::1"},
		{nil, "[::ffff:192.0.2.1]:443", "", "192.0.2.1"},
		{trusted, "198.51.100.7:1234", "203.0.113.9", "198.51.100.7"},
		{trusted, "127.0.0.1:443", "203.0.113.9, 198.51.100.7, 192.0.2.1", "198.51.100.7"},
		{trusted, "[::1]:443", "2001:db8::1, 192.0.2.2", "2001:db8::1"},
		{trusted, "127.0.0.1:443", "203.0.113.9, unknown", "127.0.0.1"},
		{trusted, "127.0.0.1:443", "", "127.0.0.1"},
		{trusted, "", "", ""},
	} {
		r := httptest.NewRequest("POST", "/x", nil)
		r.RemoteAddr = tc.remote
		r.Header.Set("X-Forwarded-For", tc.forwarded)
		if got := tc.proxies.loginIP(r, ""); got != tc.want {
			t.Errorf("remote=%q forwarded=%q: got %q, want %q", tc.remote, tc.forwarded, got, tc.want)
		}
	}
}

func TestClientIPPresets(t *testing.T) {
	proxies, err := parseProxies("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	for _, preset := range clientIPPresets {
		t.Run(preset.Provider, func(t *testing.T) {
			r := httptest.NewRequest("POST", "/x", nil)
			r.RemoteAddr = "127.0.0.1:443"
			r.Header.Set("X-Forwarded-For", "192.0.2.3")
			r.Header.Set(preset.Header, "[2001:db8::7]:12345")
			for _, header := range []string{"auto", preset.Header} {
				if got := proxies.loginIP(r, header); got != "2001:db8::7" {
					t.Errorf("%s: %s", header, got)
				}
			}
			if got := proxies.loginIP(r, ""); got != "192.0.2.3" {
				t.Errorf("未启用自动识别时应使用 XFF，实际 %s", got)
			}
		})
	}
}

func TestCDNLoginIP(t *testing.T) {
	proxies, err := parseProxies("127.0.0.1,192.0.2.0/24")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, peer, header string
		values, chain      []string
		want               string
	}{
		{"自建反代覆盖回源节点", "127.0.0.1:443", " x-real-ip ", []string{" 203.0.113.24 "}, []string{"198.51.100.2"}, "203.0.113.24"},
		{"多层 CDN 指定最外层透传头", "192.0.2.4:80", "X-Visitor-IP", []string{"[2001:db8::4]:3456"}, []string{"198.51.100.2, 192.0.2.5"}, "2001:db8::4"},
		{"Cloudflare 直连", "192.0.2.4:443", "CF-Connecting-IP", []string{"::ffff:203.0.113.23"}, nil, "203.0.113.23"},
		{"不可信来源", "198.51.100.5:443", "X-Real-IP", []string{"203.0.113.1"}, []string{"203.0.113.2"}, "198.51.100.5"},
		{"未配置单地址头", "127.0.0.1:443", "", nil, []string{"203.0.113.1", "198.51.100.4,192.0.2.9"}, "198.51.100.4"},
		{"显式 XFF 仍逐跳处理", "127.0.0.1:443", "x-forwarded-for", nil, []string{"203.0.113.1, 198.51.100.4,192.0.2.9"}, "198.51.100.4"},
		{"重复头", "127.0.0.1:443", "True-Client-IP", []string{"203.0.113.1", "203.0.113.2"}, []string{"198.51.100.3"}, "198.51.100.3"},
		{"多地址", "127.0.0.1:443", "X-Real-IP", []string{"203.0.113.1, 203.0.113.2"}, nil, "127.0.0.1"},
		{"缺少指定头", "127.0.0.1:443", "X-Visitor-IP", nil, []string{"198.51.100.5"}, "198.51.100.5"},
		{"无效 IP", "127.0.0.1:443", "X-Real-IP", []string{"unknown"}, []string{"198.51.100.4, 192.0.2.3"}, "198.51.100.4"},
		{"未指定地址", "127.0.0.1:443", "X-Real-IP", []string{"::"}, nil, "127.0.0.1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			header, err := normalizeClientIPHeader(tc.header)
			if err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequest("POST", "/x", nil)
			r.RemoteAddr = tc.peer
			r.Header.Set("Ali-Cdn-Real-Ip", "203.0.113.254")
			for _, ip := range tc.values {
				r.Header.Add(header, ip)
			}
			for _, layer := range tc.chain {
				r.Header.Add("X-Forwarded-For", layer)
			}
			if got := proxies.loginIP(r, header); got != tc.want {
				t.Errorf("登录 IP = %s, 期望 %s", got, tc.want)
			}
		})
	}
	for _, name := range []string{"X-Real-IP: x", "X-Real-IP,CF-Connecting-IP", "X-Real\nIP"} {
		if _, err := normalizeClientIPHeader(name); err == nil {
			t.Errorf("应拒绝无效头名 %q", name)
		}
	}
}
