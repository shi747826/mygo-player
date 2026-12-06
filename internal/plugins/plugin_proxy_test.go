package plugins

import (
	"net/url"
	"reflect"
	"testing"
)

func TestProxyEnvFor(t *testing.T) {
	proxy, err := url.Parse("http://127.0.0.1:7897")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		env  map[string]string
		want []string
	}{
		{name: "unset", want: []string{"HTTPS_PROXY=http://127.0.0.1:7897", "HTTP_PROXY=http://127.0.0.1:7897"}},
		{name: "explicit upper", env: map[string]string{"HTTPS_PROXY": "http://proxy.example:8080"}, want: []string{"HTTP_PROXY=http://127.0.0.1:7897"}},
		{name: "explicit lower", env: map[string]string{"http_proxy": "http://proxy.example:8080"}, want: []string{"HTTPS_PROXY=http://127.0.0.1:7897"}},
		{name: "both explicit", env: map[string]string{"HTTPS_PROXY": "http://proxy.example:8080", "http_proxy": "http://proxy.example:8080"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := proxyEnvFor(proxy, func(key string) string { return tt.env[key] })
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("proxyEnvFor = %v, want %v", got, tt.want)
			}
		})
	}
	if got := proxyEnvFor(nil, func(string) string { return "" }); got != nil {
		t.Fatalf("nil proxy returned %v", got)
	}
}
