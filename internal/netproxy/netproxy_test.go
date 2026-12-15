package netproxy

import (
	"net/http"
	"net/url"
	"testing"
)

func TestSetAndProxyFunc(t *testing.T) {
	t.Cleanup(func() { _ = Set("") })

	// Empty/direct clears to proxy-from-environment (nil here, since neither
	// HTTP_PROXY is set in the test process).
	if err := Set("direct"); err != nil {
		t.Fatal(err)
	}
	if Proxy() != nil {
		t.Fatalf("direct left a proxy: %v", Proxy())
	}

	if err := Set("http://127.0.0.1:7890"); err != nil {
		t.Fatal(err)
	}
	want, _ := url.Parse("http://127.0.0.1:7890")
	if Proxy().String() != want.String() {
		t.Fatalf("proxy = %v", Proxy())
	}

	remote, _ := http.NewRequest("GET", "https://api.search.brave.com/x", nil)
	got, err := ProxyFunc(remote)
	if err != nil || got == nil || got.String() != want.String() {
		t.Fatalf("remote went through %v (err %v), want the configured proxy", got, err)
	}
	// Loopback and localhost are never proxied: pai conn and the serve API are local.
	for _, u := range []string{"http://127.0.0.1:9384/api/events", "http://localhost:8080/", "http://[::1]:9000/"} {
		req, _ := http.NewRequest("GET", u, nil)
		if got, _ := ProxyFunc(req); got != nil {
			t.Errorf("%s was proxied to %v", u, got)
		}
	}

	// Rejected schemes and missing hosts are errors, not silent no-ops.
	for _, bad := range []string{"ftp://x:21", "http://", "not a url"} {
		if err := Set(bad); err == nil {
			t.Errorf("Set(%q) accepted", bad)
		}
	}
	_ = Set("")
}
