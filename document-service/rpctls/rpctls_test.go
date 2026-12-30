package rpctls

import "testing"

func TestPlaintextOnlyOnLoopback(t *testing.T) {
	for _, name := range []string{"INTERNAL_TLS_CERT", "INTERNAL_TLS_KEY", "INTERNAL_TLS_CA"} {
		t.Setenv(name, "")
	}
	for addr, ok := range map[string]bool{
		"127.0.0.1:1": true, "[::1]:1": true, "localhost:1": true,
		":1": false, "0.0.0.0:1": false, "10.0.0.5:1": false, "documents.internal:1": false,
	} {
		if _, err := Server(addr); (err == nil) != ok {
			t.Errorf("%s: %v", addr, err)
		}
	}
	// one setting of the three is a mistake, not a request for plaintext
	t.Setenv("INTERNAL_TLS_CA", "ca.pem")
	if _, err := Server("127.0.0.1:1"); err == nil {
		t.Error("half-configured TLS was accepted")
	}
}
