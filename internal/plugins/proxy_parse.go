package plugins

import (
	"net"
	"net/url"
	"strconv"
	"strings"
)

// parseManualProxy validates and normalizes a user-configured proxy string.
// Accepts http://, https://, socks5://, socks:// (normalized to socks5://), or
// bare host:port (normalized to http://host:port). Returns (nil, "") if empty or invalid.
func parseManualProxy(raw string) (*url.URL, string) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, "\r\n\t ") {
		return nil, ""
	}
	lower := strings.ToLower(s)
	if !strings.Contains(s, "://") {
		s = "http://" + s
	} else if strings.HasPrefix(lower, "socks://") {
		s = "socks5://" + s[len("socks://"):]
	} else if strings.HasPrefix(lower, "socks5h://") {
		s = "socks5://" + s[len("socks5h://"):]
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, ""
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5":
		u.Scheme = strings.ToLower(u.Scheme)
	default:
		return nil, ""
	}
	if u.Path != "" && u.Path != "/" {
		return nil, ""
	}
	u.Path = ""
	host := u.Hostname()
	if host == "" || strings.ContainsAny(host, "/@?# \t\r\n") {
		return nil, ""
	}
	portStr := u.Port()
	if portStr == "" {
		if u.Scheme == "socks5" {
			portStr = "1080"
		} else {
			portStr = "8080"
		}
		u.Host = net.JoinHostPort(host, portStr)
	} else {
		port, err := strconv.Atoi(portStr)
		if err != nil || port < 1 || port > 65535 {
			return nil, ""
		}
		u.Host = net.JoinHostPort(host, strconv.Itoa(port))
	}
	return u, u.String()
}

// parseWindowsProxyServer parses a Windows Internet Settings / WinHTTP ProxyServer
// string for the given request scheme ("http" or "https").
//
// Supported forms:
//   - "127.0.0.1:7897" / "127.0.0.1" / "[::1]:7897"
//   - "http://127.0.0.1:7897" / "https://127.0.0.1:7897" / "socks5://127.0.0.1:1080" / "socks://127.0.0.1:1080"
//   - "http=127.0.0.1:7897;https=127.0.0.1:7897;socks=127.0.0.1:1080"
//   - "http=http://127.0.0.1:7897;https=http://127.0.0.1:7897"
//   - "socks=127.0.0.1:1080" / "socks=socks5://127.0.0.1:1080"
//   - Space-separated proxy lists returned by WinHttpGetProxyForUrl (e.g. "PROXY 127.0.0.1:7897; DIRECT")
func parseWindowsProxyServer(scheme, server string) *url.URL {
	scheme = strings.ToLower(strings.TrimSpace(scheme))
	if scheme != "http" && scheme != "https" {
		return nil
	}
	server = strings.TrimSpace(server)
	if server == "" {
		return nil
	}

	// Handle PAC / WinHttpGetProxyForUrl style entries like "PROXY host:port; SOCKS5 host:port; DIRECT"
	// or semicolon/space-separated entries.
	if !strings.Contains(server, "=") {
		entries := strings.Split(server, ";")
		var socksFallback *url.URL
		for _, rawEntry := range entries {
			entry := strings.TrimSpace(rawEntry)
			if entry == "" {
				continue
			}
			upper := strings.ToUpper(entry)
			if upper == "DIRECT" {
				continue
			}
			defaultScheme := "http"
			if rest, ok := cutPrefixFold(entry, "PROXY "); ok {
				entry = strings.TrimSpace(rest)
			} else if rest, ok := cutPrefixFold(entry, "HTTPS "); ok {
				entry = strings.TrimSpace(rest)
				defaultScheme = "https"
			} else if rest, ok := cutPrefixFold(entry, "HTTP "); ok {
				entry = strings.TrimSpace(rest)
				defaultScheme = "http"
			} else if rest, ok := cutPrefixFold(entry, "SOCKS5 "); ok {
				entry = strings.TrimSpace(rest)
				defaultScheme = "socks5"
			} else if rest, ok := cutPrefixFold(entry, "SOCKS4 "); ok {
				entry = strings.TrimSpace(rest)
				defaultScheme = "socks5"
			} else if rest, ok := cutPrefixFold(entry, "SOCKS "); ok {
				entry = strings.TrimSpace(rest)
				defaultScheme = "socks5"
			}
			if u := parseProxyEndpoint(entry, defaultScheme); u != nil {
				if u.Scheme == "socks5" {
					if socksFallback == nil {
						socksFallback = u
					}
					continue
				}
				return u
			}
		}
		return socksFallback
	}

	// Per-protocol map: "http=...;https=...;socks=..." (WinHTTP may separate by ';' or whitespace).
	entries := strings.FieldsFunc(server, func(r rune) bool {
		return r == ';' || r == ' ' || r == '\t'
	})
	var httpProxy, httpsProxy, socksProxy *url.URL
	for _, entry := range entries {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		protocol, address, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		proto := strings.ToLower(strings.TrimSpace(protocol))
		addr := strings.TrimSpace(address)
		switch proto {
		case "https":
			if httpsProxy == nil {
				httpsProxy = parseProxyEndpoint(addr, "http")
			}
		case "http":
			if httpProxy == nil {
				httpProxy = parseProxyEndpoint(addr, "http")
			}
		case "socks", "socks5", "socks4":
			if socksProxy == nil {
				socksProxy = parseProxyEndpoint(addr, "socks5")
			}
		}
	}
	if scheme == "https" {
		if httpsProxy != nil {
			return httpsProxy
		}
		if httpProxy != nil {
			return httpProxy
		}
		return socksProxy
	}
	if httpProxy != nil {
		return httpProxy
	}
	return socksProxy
}

func cutPrefixFold(s, prefix string) (string, bool) {
	if len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix) {
		return s[len(prefix):], true
	}
	return s, false
}

func parseProxyEndpoint(raw, defaultScheme string) *url.URL {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsAny(raw, "@?#\t\r\n ") {
		return nil
	}
	lower := strings.ToLower(raw)
	scheme := defaultScheme
	hostPart := raw
	if idx := strings.Index(raw, "://"); idx >= 0 {
		s := lower[:idx]
		switch s {
		case "http", "https":
			scheme = s
		case "socks", "socks5", "socks5h", "socks4":
			scheme = "socks5"
		default:
			return nil
		}
		hostPart = strings.TrimSuffix(raw[idx+3:], "/")
	}
	if hostPart == "" || strings.ContainsAny(hostPart, "/@?# \t\r\n") {
		return nil
	}
	host, portStr, err := net.SplitHostPort(hostPart)
	if err != nil {
		// No port supplied: hostPart may be an IPv4, hostname, or bracketed IPv6.
		trimmed := strings.Trim(hostPart, "[]")
		if trimmed == "" {
			return nil
		}
		// Reject stray colons unless it's a valid IPv6 literal.
		if strings.Contains(trimmed, ":") && net.ParseIP(trimmed) == nil {
			return nil
		}
		host = trimmed
		if scheme == "socks5" {
			portStr = "1080"
		} else {
			portStr = "8080"
		}
	} else {
		port, err := strconv.Atoi(portStr)
		if err != nil || port < 1 || port > 65535 {
			return nil
		}
		portStr = strconv.Itoa(port)
	}
	if host == "" {
		return nil
	}
	return &url.URL{Scheme: scheme, Host: net.JoinHostPort(host, portStr)}
}

// parseWindowsRegQuery extracts ProxyEnable, ProxyServer, ProxyOverride, and AutoConfigURL
// from the stdout of `reg query HKCU\Software\Microsoft\Windows\CurrentVersion\Internet Settings`.
func parseWindowsRegQuery(raw string) (enabled bool, server, bypass, autoConfigURL string) {
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		key := fields[0]
		// Value begins after the REG_* type token (fields[1]).
		idx := strings.Index(line, fields[1])
		if idx < 0 {
			continue
		}
		val := strings.TrimSpace(line[idx+len(fields[1]):])
		switch key {
		case "ProxyEnable":
			enabled = val == "0x1" || val == "1"
		case "ProxyServer":
			server = val
		case "ProxyOverride":
			bypass = val
		case "AutoConfigURL":
			autoConfigURL = val
		}
	}
	return enabled, server, bypass, autoConfigURL
}

// windowsBypassMatches reports whether host should bypass the proxy according to
// Windows ProxyOverride rules (semicolon-separated patterns, "<local>", wildcards "*").
func windowsBypassMatches(bypass, host string) bool {
	if bypass == "" || host == "" {
		return false
	}
	host = strings.ToLower(strings.Trim(host, "[]"))
	for _, rule := range strings.Split(bypass, ";") {
		rule = strings.ToLower(strings.TrimSpace(rule))
		if rule == "" {
			continue
		}
		if rule == "<local>" {
			if !strings.Contains(host, ".") {
				return true
			}
			continue
		}
		// Strip optional scheme prefix like "http://"
		if idx := strings.Index(rule, "://"); idx >= 0 {
			rule = rule[idx+3:]
		}
		// Strip optional port suffix if not an IPv6 literal
		if h, _, err := net.SplitHostPort(rule); err == nil {
			rule = h
		}
		if wildcardMatch(rule, host) {
			return true
		}
	}
	return false
}

func wildcardMatch(pattern, s string) bool {
	if pattern == "*" {
		return true
	}
	if !strings.Contains(pattern, "*") {
		return pattern == s
	}
	parts := strings.Split(pattern, "*")
	if !strings.HasPrefix(s, parts[0]) {
		return false
	}
	s = s[len(parts[0]):]
	for i := 1; i < len(parts)-1; i++ {
		if parts[i] == "" {
			continue
		}
		idx := strings.Index(s, parts[i])
		if idx < 0 {
			return false
		}
		s = s[idx+len(parts[i]):]
	}
	return strings.HasSuffix(s, parts[len(parts)-1])
}
