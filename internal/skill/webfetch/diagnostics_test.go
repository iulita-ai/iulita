package webfetch

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/skill"
)

type statusTransport int

func (status statusTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: int(status), Request: req, Header: http.Header{"X-Test": {"private-header"}},
		Body: io.NopCloser(strings.NewReader(testHTML + "private-body")),
	}, nil
}

func TestWebFetchNativeStatus(t *testing.T) {
	for _, status := range []int{200, 204, 301, 401, 403, 404, 429, 503} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			s := newTestSkill(&http.Client{Transport: statusTransport(status)})
			res, err := skill.Invoke(t.Context(), s, json.RawMessage(`{"url":"https://private-url.invalid/?token=private-query"}`))
			if res.Diagnostic == nil || res.Diagnostic.Validate() != nil {
				t.Fatalf("missing diagnostic for %d", status)
			}
			got, ok := diagnostics.WebFetchFailureStatus(*res.Diagnostic)
			if status == http.StatusOK {
				if err != nil || ok || !res.Diagnostic.Confirmed(diagnostics.VerifyResourceReadback) || !strings.Contains(res.Text, "main content") {
					t.Fatalf("successful read lost its proof: %+v, %v", res.Diagnostic, err)
				}
				return
			}
			if err == nil || res.Text != "" || !ok || got != status || res.Diagnostic.Confirmed(diagnostics.VerifyResourceReadback) {
				t.Fatalf("unexpected result for HTTP %d: %+v, %v", status, res.Diagnostic, err)
			}
			encoded, encodeErr := json.Marshal(res.Observation)
			if encodeErr != nil || strings.Contains(string(encoded), "private-") || strings.Contains(err.Error(), "private-") {
				t.Fatal("request or response details escaped the status boundary")
			}
		})
	}
}
