package assistant

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"

	"github.com/ventrion/dachs/llm"
	"github.com/ventrion/dachs/provider/anthropic"
	"github.com/ventrion/dachs/provider/google"
	"github.com/ventrion/dachs/provider/openai"
	"github.com/ventrion/entwurf/internal/studio"
)

const DefaultContext = 32768

type Provider struct {
	ID, Label, KeyEnv, URL, Example string
}

var Providers = []Provider{
	{"openai", "OpenAI", "OPENAI_API_KEY", "https://api.openai.com/v1", "gpt-5.2"},
	{"anthropic", "Anthropic", "ANTHROPIC_API_KEY", "https://api.anthropic.com", "claude-sonnet-5-6"},
	{"google", "Google Gemini", "GEMINI_API_KEY", "https://generativelanguage.googleapis.com/v1beta", "gemini-3.8-flash"},
	{"compatible", "OpenAI-compatible", "", "", "Your endpoint's model ID"},
}

func ProviderByID(id string) Provider {
	for _, p := range Providers {
		if p.ID == id {
			return p
		}
	}
	return Provider{}
}

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func ValidateProfile(p studio.Profile) error {
	if ProviderByID(p.Provider).ID == "" {
		return fmt.Errorf("choose a provider")
	}
	if strings.TrimSpace(p.Name) == "" || strings.TrimSpace(p.Model) == "" {
		return fmt.Errorf("enter a profile name and model ID")
	}
	if len(p.Name) > 80 || len(p.Model) > 180 {
		return fmt.Errorf("use up to 80 bytes for the profile name and 180 for the model ID")
	}
	if p.ContextLimit < 8192 || p.ContextLimit > 2_000_000 {
		return fmt.Errorf("enter a model context window between 8,192 and 2,000,000 tokens")
	}
	if p.KeyEnv != "" && !envName.MatchString(p.KeyEnv) {
		return fmt.Errorf("enter an environment variable name such as OPENAI_API_KEY")
	}
	if p.Provider == "compatible" && p.Endpoint == "" {
		return fmt.Errorf("enter the compatible API base URL, including /v1 if required")
	}
	if p.Endpoint != "" {
		parsed, err := url.Parse(p.Endpoint)
		if err != nil || parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" ||
			parsed.Fragment != "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			return fmt.Errorf("enter an HTTP or HTTPS API base URL without credentials, query, or fragment")
		}
		if parsed.Scheme == "http" && p.KeyEnv != "" && !loopback(parsed.Hostname()) {
			return fmt.Errorf("an endpoint with credentials needs HTTPS or a loopback address")
		}
	}
	return nil
}

func loopback(host string) bool {
	return strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()
}

func connect(p studio.Profile) (llm.Model, string, error) {
	if err := ValidateProfile(p); err != nil {
		return nil, "", err
	}
	provider := ProviderByID(p.Provider)
	keyEnv := p.KeyEnv
	if keyEnv == "" {
		keyEnv = provider.KeyEnv
	}
	key := strings.TrimSpace(os.Getenv(keyEnv))
	if keyEnv != "" && key == "" {
		return nil, "", fmt.Errorf("set %s in the environment that starts Entwurf", keyEnv)
	}
	endpoint := p.Endpoint
	if endpoint == "" {
		endpoint = provider.URL
	}
	u, _ := url.Parse(endpoint)
	if key != "" && u.Scheme == "http" && !loopback(u.Hostname()) {
		return nil, "", fmt.Errorf("an endpoint with credentials needs HTTPS or a loopback address")
	}
	client := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 4 || req.URL.Host != via[0].URL.Host || req.URL.Scheme != via[0].URL.Scheme {
			return http.ErrUseLastResponse
		}
		return nil
	}}
	switch p.Provider {
	case "openai":
		return openai.Client{Key: key, BaseURL: endpoint, HTTP: client}.Responses(p.Model), key, nil
	case "anthropic":
		return anthropic.Client{Key: key, BaseURL: endpoint, HTTP: client}.Model(p.Model), key, nil
	case "google":
		return google.Client{Key: key, BaseURL: endpoint, HTTP: client}.Model(p.Model), key, nil
	case "compatible":
		client := openai.Client{BaseURL: endpoint, HTTP: client, Provider: p.Provider,
			Describe: func(string) (llm.Profile, openai.Quirks) {
				profile, compatibility := openai.Compatible()
				if !p.Vision {
					profile.InputTypes = nil
				}
				compatibility.NoStreamOptions = true
				return profile, compatibility
			},
			Authorize: func(_ context.Context, req *http.Request, _ []byte) error {
				if key != "" {
					req.Header.Set("Authorization", "Bearer "+key)
				}
				return nil
			},
		}
		return client.Chat(p.Model), key, nil
	default:
		return nil, "", fmt.Errorf("unknown provider %q", p.Provider)
	}
}

var openaiOptionsNoStore = openai.Options{Store: new(false)}
