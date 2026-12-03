package httpfetch

import (
	"crypto/x509"
	"net"
	"net/url"
	"syscall"
	"testing"
)

func TestTypedConnectionEvidenceSurvivesHTTPMasking(t *testing.T) {
	for _, test := range []struct {
		err  error
		code string
	}{
		{&net.DNSError{Err: "PRIVATE-CANARY", Name: "private.example"}, "dns_failed"},
		{&net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}, "tcp_refused"},
		{x509.UnknownAuthorityError{}, "tls_validation_failed"},
	} {
		for _, method := range []string{"GET", "POST"} {
			outcome, code := classifyTransportError(method, &url.Error{Op: "Get", URL: "https://PRIVATE-CANARY", Err: test.err})
			if code != test.code {
				t.Fatalf("%s %s", method, code)
			}
			if method == "POST" && outcome != OutcomeOutcomeUnknown {
				t.Fatal("diagnosis silently authorized mutation replay")
			}
		}
	}
}
