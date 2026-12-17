package plugins

import (
	"context"
	"net/url"
	"os"
	"strings"
)

// proxyEnvFor returns proxy variables for a child process, preserving any
// proxy the user configured explicitly in the environment.
func proxyEnvFor(proxy *url.URL, lookup func(string) string) []string {
	if proxy == nil {
		return nil
	}
	var env []string
	for _, key := range []string{"HTTPS_PROXY", "HTTP_PROXY"} {
		if strings.TrimSpace(lookup(key)) != "" || strings.TrimSpace(lookup(strings.ToLower(key))) != "" {
			continue
		}
		env = append(env, key+"="+proxy.String())
	}
	return env
}

// pluginProxyEnv carries the Windows system proxy into source plugin
// processes. Plugins are separate programs and do not inherit the system
// proxy setting; without these variables they bypass a proxy the user has
// enabled for every other application.
func pluginProxyEnv() []string {
	if mp := getManualProxy(); mp != nil {
		return proxyEnvFor(mp, os.Getenv)
	}
	return proxyEnvFor(windowsSystemProxy(context.Background()), os.Getenv)
}
