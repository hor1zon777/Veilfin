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
		if got := tc.proxies.loginIP(r); got != tc.want {
			t.Errorf("remote=%q forwarded=%q: got %q, want %q", tc.remote, tc.forwarded, got, tc.want)
		}
	}
}
