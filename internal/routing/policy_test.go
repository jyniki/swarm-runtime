package routing

import "testing"

func TestPinnedEndpoints(t *testing.T) {
	for _, addr := range []string{"https://example.org/v1", "https://example.org:8443/v1", "http://127.0.0.1:3412/v1", "http://[::1]:8888/v1", "http://localhost/v1"} {
		if err := ValidateEndpoint(addr); err != nil {
			t.Errorf("valid endpoint %s: %v", addr, err)
		}
	}
	for _, addr := range []string{"", "https:///v1", "http://example.org/v1", "http://localhost.example.org/v1", "http://127.0.0.1.example.org/v1", "http://0.0.0.0/v1", "http://user@localhost/v1", "https://private:secret@example.org/v1", "https://example.org/v1?proxy=1", "https://example.org/v1?", "https://example.org/v1#token", "ftp://localhost/v1", "https://example.org", "https://example.org/v1/models", "https://example.org/%761"} {
		if ValidateEndpoint(addr) == nil {
			t.Errorf("accepted unsupported endpoint %q", addr)
		}
	}
}
