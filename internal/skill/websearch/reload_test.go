package websearch

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/iulita-ai/iulita/internal/skill"
	"github.com/iulita-ai/iulita/internal/web"
)

type searchSettings map[string]string

func (s searchSettings) GetEffective(key string) (string, bool) {
	value, ok := s[key]
	return value, ok
}

type reloadTransport func(*http.Request) (*http.Response, error)

func (f reloadTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestEffectiveWebSearchProviderSettingsOnInitChangeAndDelete(t *testing.T) {
	settings := searchSettings{"skills.web.api_key": "initial-brave", "skills.web.kagi_api_key": "initial-kagi", "skills.web.exa_enabled": "false"}
	ctx := context.Background()
	var sentKey string
	httpClient := &http.Client{Transport: reloadTransport(func(req *http.Request) (*http.Response, error) {
		var body string
		switch req.URL.Host {
		case "api.search.brave.com":
			sentKey = req.Header.Get("X-Subscription-Token")
			body = `{"web":{"results":[{"title":"brave","url":"https://example.com/"}]}}`
		case "kagi.com":
			sentKey = strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer ")
			body = `{"data":{"search":[{"title":"kagi","url":"https://example.com/"}]}}`
		default:
			return nil, errors.New("offline testing only")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header), Request: req}, nil
	})}
	brave := web.NewBraveClient("", httpClient)
	kagi := web.NewKagiClient("", httpClient)
	exa := web.NewExaClient(httpClient)
	search := New(nil, brave)
	reg := skill.NewRegistry()
	manifest, err := LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	reg.RegisterWithManifest(search, manifest)
	if !reg.SecretKeys()["skills.web.api_key"] || !reg.SecretKeys()["skills.web.kagi_api_key"] || reg.SecretKeys()["skills.web.exa_enabled"] {
		t.Fatal("incorrect secret declarations")
	}
	search.SetReloader(settings, kagi, exa)
	assertKey := func(client web.Searcher, want string) {
		t.Helper()
		sentKey = ""
		_, searchErr := client.Search(ctx, "query", 2)
		if want == "" {
			if !errors.Is(searchErr, web.ErrProviderDisabled) || sentKey != "" {
				t.Fatalf("expected configured provider to be removed: %v", searchErr)
			}
			return
		}
		if searchErr != nil || sentKey != want {
			t.Fatalf("provider did not use effective credential: %v", searchErr)
		}
	}
	assertKey(brave, "initial-brave")
	assertKey(kagi, "initial-kagi")
	if _, err = exa.Search(ctx, "query", 2); !errors.Is(err, web.ErrProviderDisabled) {
		t.Fatal("configured opt-out did not apply at startup")
	}
	settings["skills.web.kagi_api_key"] = "rotated-kagi"
	reg.DispatchConfigChanged("skills.web.kagi_api_key", "", false)
	assertKey(kagi, "rotated-kagi")
	delete(settings, "skills.web.kagi_api_key")
	reg.DispatchConfigChanged("skills.web.kagi_api_key", "", true)
	assertKey(kagi, "")
	assertKey(brave, "initial-brave")
	delete(settings, "skills.web.api_key")
	reg.DispatchConfigChanged("skills.web.api_key", "", true)
	assertKey(brave, "")
	delete(settings, "skills.web.exa_enabled")
	reg.DispatchConfigChanged("skills.web.exa_enabled", "", true)
	if _, err = exa.Search(ctx, "query", 2); err == nil || errors.Is(err, web.ErrProviderDisabled) {
		t.Fatal("removing Exa opt-out did not re-enable the configured chain")
	}
}
