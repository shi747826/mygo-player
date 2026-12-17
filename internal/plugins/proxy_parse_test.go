package plugins

import (
	"net/http"
	"testing"
)

func TestParseWindowsProxyServer(t *testing.T) {
	tests := []struct {
		name   string
		scheme string
		server string
		want   string
	}{
		{name: "bare host port", scheme: "https", server: "127.0.0.1:7897", want: "http://127.0.0.1:7897"},
		{name: "bare host default port", scheme: "https", server: "127.0.0.1", want: "http://127.0.0.1:8080"},
		{name: "ipv6 host port", scheme: "https", server: "[::1]:7897", want: "http://[::1]:7897"},
		{name: "http scheme prefix", scheme: "https", server: "http://127.0.0.1:7897", want: "http://127.0.0.1:7897"},
		{name: "https scheme prefix", scheme: "https", server: "https://127.0.0.1:8443", want: "https://127.0.0.1:8443"},
		{name: "socks5 scheme prefix", scheme: "https", server: "socks5://127.0.0.1:1080", want: "socks5://127.0.0.1:1080"},
		{name: "socks scheme prefix", scheme: "https", server: "socks://127.0.0.1:1080", want: "socks5://127.0.0.1:1080"},
		{name: "per protocol https preferred", scheme: "https", server: "http=127.0.0.1:7897;https=127.0.0.1:7898;socks=127.0.0.1:1080", want: "http://127.0.0.1:7898"},
		{name: "per protocol http fallback for https", scheme: "https", server: "http=127.0.0.1:7897;socks=127.0.0.1:1080", want: "http://127.0.0.1:7897"},
		{name: "per protocol socks only", scheme: "https", server: "socks=127.0.0.1:1080", want: "socks5://127.0.0.1:1080"},
		{name: "per protocol socks with scheme", scheme: "https", server: "socks=socks5://127.0.0.1:7899", want: "socks5://127.0.0.1:7899"},
		{name: "per protocol https with http scheme prefix", scheme: "https", server: "http=http://127.0.0.1:7897;https=http://127.0.0.1:7897", want: "http://127.0.0.1:7897"},
		{name: "per protocol http request", scheme: "http", server: "http=127.0.0.1:7897;https=127.0.0.1:7898", want: "http://127.0.0.1:7897"},
		{name: "per protocol whitespace separated", scheme: "https", server: "http=127.0.0.1:7897 https=127.0.0.1:7898", want: "http://127.0.0.1:7898"},
		{name: "pac proxy list", scheme: "https", server: "PROXY 127.0.0.1:7897; DIRECT", want: "http://127.0.0.1:7897"},
		{name: "pac socks5 list", scheme: "https", server: "SOCKS5 127.0.0.1:1080; DIRECT", want: "socks5://127.0.0.1:1080"},
		{name: "pac direct only", scheme: "https", server: "DIRECT", want: ""},
		{name: "invalid userinfo", scheme: "https", server: "user@127.0.0.1:7897", want: ""},
		{name: "invalid port", scheme: "https", server: "127.0.0.1:99999", want: ""},
		{name: "unsupported scheme", scheme: "ftp", server: "127.0.0.1:7897", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parseWindowsProxyServer(tt.scheme, tt.server)
			gotStr := ""
			if got != nil {
				gotStr = got.String()
			}
			if gotStr != tt.want {
				t.Fatalf("parseWindowsProxyServer(%q, %q) = %q, want %q", tt.scheme, tt.server, gotStr, tt.want)
			}
		})
	}
}

func TestParseWindowsRegQuery(t *testing.T) {
	raw := `
HKEY_CURRENT_USER\Software\Microsoft\Windows\CurrentVersion\Internet Settings
    ProxyEnable    REG_DWORD    0x1
    ProxyServer    REG_SZ    http=http://127.0.0.1:7897;https=http://127.0.0.1:7897;socks=127.0.0.1:7898
    ProxyOverride    REG_SZ    localhost;127.*;*.local;<local>
    AutoConfigURL    REG_SZ    http://127.0.0.1:7897/proxy.pac
`
	enabled, server, bypass, pac := parseWindowsRegQuery(raw)
	if !enabled {
		t.Fatal("expected ProxyEnable=true")
	}
	if server != "http=http://127.0.0.1:7897;https=http://127.0.0.1:7897;socks=127.0.0.1:7898" {
		t.Fatalf("server = %q", server)
	}
	if bypass != "localhost;127.*;*.local;<local>" {
		t.Fatalf("bypass = %q", bypass)
	}
	if pac != "http://127.0.0.1:7897/proxy.pac" {
		t.Fatalf("pac = %q", pac)
	}
	if !windowsBypassMatches(bypass, "intranet") || !windowsBypassMatches(bypass, "foo.local") || !windowsBypassMatches(bypass, "127.0.0.1") {
		t.Fatal("expected bypass rules to match local/wildcard hosts")
	}
	if windowsBypassMatches(bypass, "api.github.com") {
		t.Fatal("api.github.com should not match bypass rules")
	}
}

func TestManualProxyPrecedence(t *testing.T) {
	t.Cleanup(func() { SetManualProxy("") })
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy", "NO_PROXY", "no_proxy"} {
		t.Setenv(key, "")
	}
	if got := SetManualProxy("127.0.0.1:7897"); got != "http://127.0.0.1:7897" {
		t.Fatalf("SetManualProxy normalized = %q", got)
	}
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:9999")
	req, _ := http.NewRequest("GET", "https://api.github.com/repos/o/r", nil)
	proxy, err := githubProxy(req)
	if err != nil || proxy == nil || proxy.String() != "http://127.0.0.1:7897" {
		t.Fatalf("manual proxy did not take precedence: %v, %v", proxy, err)
	}
	t.Setenv("NO_PROXY", ".github.com")
	proxy, err = githubProxy(req)
	if err != nil || proxy != nil {
		t.Fatalf("NO_PROXY did not bypass manual proxy: %v, %v", proxy, err)
	}
	if got := SetManualProxy("socks://127.0.0.1:1080"); got != "socks5://127.0.0.1:1080" {
		t.Fatalf("SetManualProxy socks = %q", got)
	}
	if got := SetManualProxy("bad proxy value"); got != "" {
		t.Fatalf("expected invalid proxy to be rejected, got %q", got)
	}
}
