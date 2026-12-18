package loopback

import "testing"

func TestIsLoopback(t *testing.T) {
	tests := []struct {
		hostport string
		want     bool
	}{
		{"127.0.0.1:8888", true},
		{"127.0.0.1", true},
		{"localhost:8888", true},
		{"LOCALHOST", true},
		{"[::1]:8888", true},
		{"[::1]", true},
		{"", false},
		{":8888", false}, // every address of the machine
		{"0.0.0.0:8888", false},
		{"[::]:8888", false},
		{"192.168.1.5:8888", false},
		{"evil.example", false},
		{"localhost.evil.example", false},
		{"127.0.0.1.evil.example", false},
	}
	for _, tt := range tests {
		if got := IsLoopback(tt.hostport); got != tt.want {
			t.Errorf("IsLoopback(%q) = %v, want %v", tt.hostport, got, tt.want)
		}
	}
}

func TestListen(t *testing.T) {
	if ln, err := Listen("0.0.0.0:0"); err == nil {
		ln.Close()
		t.Error("Listen opened a port to other machines")
	}
	ln, err := Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ln.Close()
}
