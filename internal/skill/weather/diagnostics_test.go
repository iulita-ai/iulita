package weather

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/iulita-ai/iulita/internal/diagnostics"
)

type diagnosticOutageTransport struct{}

func (diagnosticOutageTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("PRIVATE-PROVIDER-ERROR-CANARY")
}

func TestWeatherNeutralEnvelopeCarriesNativeFailure(t *testing.T) {
	s := New(nil, nil, &http.Client{Transport: diagnosticOutageTransport{}})
	r, err := s.ExecuteResult(context.Background(), json.RawMessage(`{"location":"PRIVATE-LOCATION-CANARY"}`))
	if err != nil || r.Text == "" || r.Diagnostic == nil || r.Diagnostic.Validate() != nil || r.Diagnostic.Outcome != diagnostics.OutcomeFailed {
		t.Fatalf("%+v %v", r, err)
	}
	b, _ := json.Marshal(r.Diagnostic)
	if strings.Contains(string(b), "CANARY") {
		t.Fatal("weather diagnostics retained location or provider message")
	}
}
