package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/ventrion/dachs/agent"
	"github.com/ventrion/dachs/llm"
	"github.com/ventrion/entwurf/internal/studio"
)

const archived = "entwurf.archive"

func recentHistory(chat []studio.Message, budget int) llm.History {
	var history llm.History
	perMessage := min(1600, max(250, budget/3))
	for _, msg := range slices.Backward(chat) {
		if msg.Role != "You" && msg.Role != "Agent" {
			continue
		}
		text := studio.Clip(msg.Text, min(perMessage, budget-128))
		if text == "" {
			break
		}
		if msg.View != "" {
			text = "[" + msg.View + "] " + text
		}
		if msg.Role == "You" {
			req := llm.UserText(text)
			req.Meta = map[string]any{archived: true}
			history = append(history, req)
		} else {
			history = append(history, &llm.Response{
				Parts: []llm.ResponsePart{&llm.TextPart{Text: text}},
				Meta:  map[string]any{archived: true},
			})
		}
		budget -= len(text) + 128
	}
	slices.Reverse(history)
	for len(history) > 0 {
		if _, ok := history[0].(*llm.Request); ok {
			break
		}
		history = history[1:]
	}
	return history
}

func contextHooks(limit int) agent.Hooks {
	// UTF-8 bytes overestimate token usage for text. Reserve extra framing,
	// multimodal and tool overhead and the model's entire response separately.
	slack := 900
	return agent.Hooks{
		Request: func(ctx context.Context, prompt *llm.Prompt, next agent.RequestFunc) (*llm.Response, error) {
			p := *prompt
			p.Messages = slices.Clone(prompt.Messages)
			maxInput := limit - p.Settings.MaxTokens - slack
			for estimate(&p) > maxInput {
				shorter := shorten(p.Messages)
				if shorter == nil {
					p.Messages = condenseResults(p.Messages)
					over := estimate(&p) - maxInput
					if over > 0 {
						p.Messages = compactUserTurn(p.Messages, over)
					}
					if extra := estimate(&p) - maxInput; extra > 0 {
						// Tight windows can still carry the request with a shorter reply.
						reduction := min(extra, max(0, p.Settings.MaxTokens-768))
						p.Settings.MaxTokens -= reduction
						maxInput += reduction
					}
					if estimate(&p) <= maxInput {
						break
					}
					return nil, fmt.Errorf("the request needs %d estimated input tokens with %d available; use a larger configured context or a smaller edit", estimate(&p), maxInput)
				}
				p.Messages = shorter
			}
			return next(ctx, &p)
		},
		TooLong: func(_ context.Context, h llm.History) (llm.History, error) {
			slack += min(1600, max(240, limit/16))
			if trimmed := shorten(h); trimmed != nil {
				return trimmed, nil
			}
			return condenseResults(h), nil
		},
	}
}

func estimate(p *llm.Prompt) int {
	size := len(p.SystemText()) + 96*len(p.Messages)
	for _, tool := range p.Tools {
		schema, _ := json.Marshal(tool.Parameters)
		// These are application-owned JSON schemas with short, repeated keys.
		size += len(tool.Name) + len(tool.Description) + (len(schema)+1)/2 + 90
	}
	for _, message := range p.Messages {
		switch m := message.(type) {
		case *llm.Request:
			for _, part := range m.Parts {
				switch x := part.(type) {
				case *llm.UserPart:
					for _, c := range x.Content {
						size += contentSize(c)
					}
				case *llm.ToolResultPart:
					if x.Stub != "" {
						size += len(x.Stub) + 64
					} else {
						size += len(x.Text) + 64 + 2300*len(x.Files)
					}
				default:
					data, _ := json.Marshal(x)
					size += len(data) + 48
				}
			}
		case *llm.Response:
			for _, x := range m.Parts {
				switch x := x.(type) {
				case *llm.TextPart:
					size += len(x.Text) + 48
				case *llm.ToolCallPart:
					size += len(x.Args) + len(x.Tool) + 80
				default:
					data, _ := json.Marshal(x)
					size += len(data) + 48
				}
			}
		}
	}
	return size
}

func contentSize(content llm.Content) int {
	switch x := content.(type) {
	case llm.Text:
		return len(x) + 32
	case *llm.File:
		return 2300
	default:
		return 64
	}
}

func shorten(h llm.History) llm.History {
	end := 0
	for _, m := range h {
		switch x := m.(type) {
		case *llm.Request:
			if x.Meta[archived] != true {
				goto recent
			}
		case *llm.Response:
			if x.Meta[archived] != true {
				goto recent
			}
		}
		end++
	}
recent:
	if end > 0 {
		return h[end:]
	}
	// Keep the initial user turn and the most recent response/tool-result pair.
	// Older completed pairs can be dropped together without orphaning calls.
	if len(h) >= 5 {
		_, response := h[1].(*llm.Response)
		_, request := h[2].(*llm.Request)
		if response && request {
			return slices.Concat(h[:1], h[3:])
		}
	}
	return nil
}

func compactUserTurn(h llm.History, over int) llm.History {
	if len(h) == 0 {
		return h
	}
	initial, ok := h[0].(*llm.Request)
	if !ok {
		return h
	}
	const note = "\nSome context was shortened. Use read_message and read_project_brief for the original text."
	copy := *initial
	copy.Parts = slices.Clone(initial.Parts)
	for i, part := range copy.Parts {
		if user, ok := part.(*llm.UserPart); ok {
			next := *user
			next.Content = slices.Clone(user.Content)
			for j, c := range next.Content {
				if text, ok := c.(llm.Text); ok {
					length := max(240, len(text)-over-len(note))
					if len(text) > length {
						next.Content[j] = llm.Text(studio.Clip(string(text), length) + note)
					}
					break
				}
			}
			copy.Parts[i] = &next
			break
		}
	}
	return slices.Concat(llm.History{&copy}, h[1:])
}

func condenseResults(h llm.History) llm.History {
	var out llm.History
	for _, m := range h {
		switch x := m.(type) {
		case *llm.Request:
			req := *x
			req.Parts = slices.Clone(x.Parts)
			for i, part := range req.Parts {
				if result, ok := part.(*llm.ToolResultPart); ok {
					copy := *result
					copy.Text = studio.Clip(copy.Text, 600)
					copy.Files = nil
					req.Parts[i] = &copy
				}
			}
			out = append(out, &req)
		case *llm.Response:
			res := *x
			res.Parts = slices.Clone(x.Parts)
			for i, part := range res.Parts {
				if call, ok := part.(*llm.ToolCallPart); ok && (call.Tool == "publish_design" || call.Tool == "check_source") && len(call.Args) > 900 {
					copy := *call
					var args map[string]json.RawMessage
					if json.Unmarshal([]byte(call.Args), &args) == nil {
						args["source"] = json.RawMessage(`"[Source text was omitted from this earlier tool call to fit the context window.]"`)
						data, _ := json.Marshal(args)
						copy.Args = string(data)
						res.Parts[i] = &copy
					}
				}
				if text, ok := part.(*llm.TextPart); ok && len(text.Text) > 600 {
					res.Parts[i] = &llm.TextPart{Text: studio.Clip(strings.TrimSpace(text.Text), 600)}
				}
			}
			out = append(out, &res)
		}
	}
	return out
}
