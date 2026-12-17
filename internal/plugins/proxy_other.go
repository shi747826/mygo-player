//go:build !windows

package plugins

import (
	"context"
	"net/url"
)

func windowsSystemProxy(context.Context) *url.URL                    { return nil }
func windowsSystemProxyForURL(context.Context, *url.URL) *url.URL    { return nil }
