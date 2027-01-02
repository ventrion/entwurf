package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ventrion/entwurf/internal/demo"
	"github.com/ventrion/entwurf/internal/runner"
	"github.com/ventrion/entwurf/internal/studio"
)

func TestCompatibleProviderSearchesEvictedProjectHistory(t *testing.T) {
	p := studio.NewProject("Engineering")
	p.Brief = "Review design decisions."
	p.Chat = append(p.Chat, studio.Message{Role: "You", Text: "The archival migration deadline is 14 September."})
	for i := range 190 {
		role := "You"
		if i%2 == 1 {
			role = "Agent"
		}
		p.Chat = append(p.Chat, studio.Message{Role: role, Text: strings.Repeat("ordinary conversation ", 120)})
	}
	var calls atomic.Int32
	token := "fixture-secret"
	t.Setenv("ENTWURF_TEST_KEY", token)
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call := calls.Add(1)
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer "+token {
			t.Errorf("unexpected provider path or authorization")
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		var payload struct {
			Model    string
			Messages []json.RawMessage
		}
		if err := json.Unmarshal(body, &payload); err != nil || payload.Model != "test-model" {
			t.Errorf("unexpected provider request: %v", err)
		}
		if len(body) > 9500 || len(payload.Messages) > 13 {
			t.Errorf("unexpected large request: %d bytes, %d messages", len(body), len(payload.Messages))
		}
		if call == 1 {
			if strings.Contains(string(body), "14 September") {
				t.Error("old chat was included in the initial prompt")
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":{"code":"context_length_exceeded","message":"The model context window was exceeded."}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		switch call {
		case 2:
			chunk(w, map[string]any{
				"role": "assistant", "tool_calls": []map[string]any{{
					"index": 0, "id": "call_history", "type": "function",
					"function": map[string]string{"name": "search_history", "arguments": `{"query":"archival migration"}`},
				}},
			}, "tool_calls")
		case 3:
			if !strings.Contains(string(body), "14 September") || !strings.Contains(string(body), "call_history") {
				t.Error("archive result or matching call is missing")
			}
			chunk(w, map[string]any{
				"role": "assistant", "tool_calls": []map[string]any{{
					"index": 0, "id": "call_compile", "type": "function",
					"function": map[string]string{"name": "check_source", "arguments": `{"source":"malformed"}`},
				}},
			}, "tool_calls")
		case 4:
			if !strings.Contains(string(body), "expected 'package'") || !strings.Contains(string(body), "call_compile") {
				t.Error("compiler tool feedback is missing")
			}
			chunk(w, map[string]any{"role": "assistant", "content": "The migration deadline is 14 September."}, "stop")
		default:
			t.Error("unexpected provider request")
			chunk(w, map[string]any{"content": "Unexpected request"}, "stop")
		}
	}))
	defer endpoint.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	s := Session{Project: p, View: p.Views[0], Runtime: &runner.Runner{Dir: t.TempDir()}, Profile: studio.Profile{
		Name: "Test", Provider: "compatible", Model: "test-model", Endpoint: endpoint.URL + "/v1",
		KeyEnv: "ENTWURF_TEST_KEY", ContextLimit: 8192,
	}}
	reply, err := Run(ctx, s, "Look up the archival migration deadline.", func(string) {})
	if err != nil || !strings.Contains(reply, "14 September") || calls.Load() != 4 {
		t.Fatalf("reply %q, error %v, API calls %d", reply, err, calls.Load())
	}
}

func chunk(w io.Writer, delta map[string]any, reason string) {
	data, _ := json.Marshal(map[string]any{
		"id": "response", "object": "chat.completion.chunk", "model": "test-model",
		"choices": []map[string]any{{"index": 0, "delta": delta, "finish_reason": reason}},
	})
	fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", data)
}

func TestOfflinePublishesAllAlternatives(t *testing.T) {
	p := studio.NewProject("Engineering")
	var names []string
	s := Session{Project: p, View: p.Views[0], Profile: studio.Workspace{}.Profile(studio.DemoProfile),
		Publish: func(_ context.Context, design Publish) (BuildResult, error) {
			names = append(names, design.View)
			return BuildResult{Revision: studio.NewID(), View: design.View, Status: studio.Ready}, nil
		},
	}
	reply, err := Run(t.Context(), s, "Give me three different ways to make an engineering dashboard", func(string) {})
	if err != nil || !strings.Contains(reply, "Offline demo") || strings.Join(names, ",") != "Project table,Decision queue,Project explorer" {
		t.Fatalf("reply %q, published %v, error %v", reply, names, err)
	}
}

func TestOfflineQueueRefinementCarriesManualSourceEdit(t *testing.T) {
	p := studio.NewProject("Engineering")
	fixtures := demo.Designs("three dashboard alternatives", "Main window", runner.Size{})
	queue := studio.View{ID: "queue", Name: "Decision queue", Selected: "manual"}
	queue.Revisions = []studio.Revision{{
		ID: "manual", Status: studio.Ready,
		Source: strings.Replace(fixtures[1].Source, "Padding(22)", "Padding(31)", 1),
		Width:  fixtures[1].Size.Width, Height: fixtures[1].Size.Height,
	}}
	p.Views = append(p.Views, queue, studio.View{ID: "explorer", Name: "Project explorer", Selected: "ref"})
	var next Publish
	session := Session{Project: p, View: queue, Profile: studio.Workspace{}.Profile(studio.DemoProfile),
		Publish: func(_ context.Context, design Publish) (BuildResult, error) {
			next = design
			return BuildResult{Revision: "next", View: queue.Name, Status: studio.Ready}, nil
		},
	}
	_, err := Run(t.Context(), session, "Keep this order and use the detail pane from the third version.", func(string) {})
	if err != nil || next.Parent != "manual" || strings.Join(next.References, ",") != "ref" ||
		!strings.Contains(next.Source, `const layout = "queue_detail"`) || !strings.Contains(next.Source, "Padding(31)") {
		t.Fatalf("refinement lost source edits or revision links: %v", err)
	}
}
