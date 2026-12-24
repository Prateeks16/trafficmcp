package hosts

import "testing"

func TestMatch(t *testing.T) {
	tests := []struct {
		authority, pattern string
		want               bool
	}{
		{"Example.com.:443", "example.com", true},
		{"example.com", " EXAMPLE.com. ", true},
		{"api.example.com:443", "*.example.com", true},
		{"a.b.example.com", "*.example.com", true},
		{"example.com", "*.example.com", false},
		{"badexample.com", "*.example.com", false},
		{"example.com.evil.test", "example.com", false},
		{"[::1]:8080", "::1", true},
		{"127.0.0.1:1", "127.0.0.1", true},
		{"example.com", "", false},
		{"example.com", "*.", false},
	}
	for _, tt := range tests {
		if got := Match(Name(tt.authority), tt.pattern); got != tt.want {
			t.Errorf("Match(Name(%q), %q) = %v, want %v", tt.authority, tt.pattern, got, tt.want)
		}
	}
}
