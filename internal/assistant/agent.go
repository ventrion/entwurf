package assistant

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"slices"
	"strings"
	"time"

	"github.com/ventrion/dachs/agent"
	"github.com/ventrion/dachs/agenttest"
	"github.com/ventrion/dachs/llm"
	"github.com/ventrion/dachs/tool"
	"github.com/ventrion/entwurf/internal/demo"
	"github.com/ventrion/entwurf/internal/runner"
	"github.com/ventrion/entwurf/internal/studio"
)

const DefaultWidth, DefaultHeight = 820, 540

type Publish struct {
	View       string   `json:"view,omitempty" description:"Empty updates the target. An unused view name adds an alternative."`
	Parent     string   `json:"parent,omitempty" description:"Base revision ID. Leave empty to use the target or existing view revision."`
	References []string `json:"references,omitempty" description:"Revision IDs borrowed from other designs."`
	Summary    string   `json:"summary" description:"Describe the change and its trade-off in one short sentence."`
	Source     string   `json:"source" description:"Complete, standalone main.go. No Markdown fences."`
	Width      int      `json:"width,omitempty" description:"Preview width in logical pixels, 320 to 1600."`
	Height     int      `json:"height,omitempty" description:"Preview height in logical pixels, 240 to 1050."`
	BuildOnly  bool     `json:"build_only,omitempty" description:"Save a compiled revision without requesting a preview."`
}

type BuildResult struct {
	Revision string `json:"revision"`
	View     string `json:"view"`
	Status   string `json:"status"`
	Width    int    `json:"width,omitempty"`
	Height   int    `json:"height,omitempty"`
	runner.Report
}

type Session struct {
	Project    studio.Project
	View       studio.View
	Profile    studio.Profile
	Publish    func(context.Context, Publish) (BuildResult, error)
	Decide     func(context.Context, string) error
	Snapshot   func(string) ([]byte, error)
	Components func(string) (string, error)
	Runtime    *runner.Runner
	Progress   func(string)
}

type revisionInfo struct {
	View     string `json:"view"`
	ID       string `json:"id"`
	Status   string `json:"status"`
	Build    string `json:"build,omitempty"`
	Preview  string `json:"preview,omitempty"`
	Summary  string `json:"summary"`
	Selected bool   `json:"selected"`
}

func Run(ctx context.Context, s Session, prompt string, streamText func(string)) (string, error) {
	var (
		model llm.Model
		key   string
		err   error
	)
	if s.Profile.Provider == studio.DemoProfile {
		model = offline(s, prompt)
	} else {
		model, key, err = connect(s.Profile)
		if err != nil {
			return "", err
		}
	}
	limit := s.Profile.ContextLimit
	if known := model.Info().Profile.ContextWindow; known > 0 {
		limit = min(limit, known)
	}
	output := min(9000, max(1500, limit/4))
	if cap := model.Info().Profile.MaxOutput; cap > 0 {
		output = min(output, cap)
	}

	known := make(map[string]studio.Revision)
	var catalog []revisionInfo
	for _, v := range s.Project.Views {
		for _, r := range v.Revisions {
			known[r.ID] = r
			catalog = append(catalog, revisionInfo{v.Name, r.ID, r.Status, r.Build, r.Preview, r.Summary, v.Selected == r.ID})
		}
	}
	publish := tool.New("publish_design", "Save Go source as a revision. Returns separate compiler and native preview results with diagnostics.", func(ctx context.Context, in Publish) (BuildResult, error) {
		res, err := s.Publish(ctx, in)
		if err != nil {
			return res, err
		}
		known[res.Revision] = studio.Revision{
			ID: res.Revision, Source: in.Source, Summary: in.Summary, Status: res.Status,
			Diagnostic: res.Diagnostic, Width: res.Width, Height: res.Height,
			Build: res.Build, Preview: res.Preview, Stage: res.Stage,
		}
		catalog = append(catalog, revisionInfo{res.View, res.Revision, res.Status, res.Build, res.Preview, in.Summary, res.Status == studio.Ready})
		res.Diagnostic = studio.Clip(res.Diagnostic, 1600)
		return res, nil
	}, tool.Exclusive(), tool.Timeout(110*time.Second))
	archive := append(slices.Clone(s.Project.Chat), studio.Message{Role: "You", Text: prompt, View: s.View.Name})
	history := tool.New("search_history", "Search all saved messages in this project, including messages outside the context window. Empty query lists recent messages.", func(_ context.Context, in struct {
		Query  string `json:"query" description:"Short keywords, or an empty string for recent messages."`
		Offset int    `json:"offset,omitempty" description:"Start at zero, then use the returned next_offset."`
	}) (map[string]any, error) {
		offset := max(0, in.Offset)
		matches, more := studio.Search(archive, studio.Clip(in.Query, 160), offset, 6)
		result := map[string]any{"matches": matches}
		if more {
			result["next_offset"] = offset + len(matches)
		}
		return result, nil
	})
	message := tool.New("read_message", "Read a saved project message by the number returned by search_history.", func(_ context.Context, in struct {
		Message int `json:"message"`
		Offset  int `json:"offset,omitempty" description:"Character offset, starting at zero."`
	}) (string, error) {
		if in.Message < 1 || in.Message > len(archive) {
			return "", llm.Retryf("message number is outside this project")
		}
		m := archive[in.Message-1]
		return m.Role + " [" + m.View + "]: " + pageText(m.Text, in.Offset), nil
	})
	brief := tool.New("read_project_brief", "Read the saved original brief or the saved assumptions and decisions in full.", func(_ context.Context, in struct {
		Notes  bool `json:"notes,omitempty"`
		Offset int  `json:"offset,omitempty"`
	}) (string, error) {
		if in.Notes {
			return pageText(s.Project.Decisions, in.Offset), nil
		}
		return pageText(s.Project.Brief, in.Offset), nil
	})
	list := tool.New("list_designs", "List project revisions and their IDs. Start at offset 0 for newest results.", func(_ context.Context, in struct {
		Offset int `json:"offset,omitempty"`
	}) ([]revisionInfo, error) {
		start := max(0, len(catalog)-max(0, in.Offset))
		items := slices.Clone(catalog[max(0, start-8):start])
		slices.Reverse(items)
		return items, nil
	}, tool.Exclusive())
	read := tool.New("read_source", "Read Go source and build diagnostics from a project revision. Use start_line to page through it.", func(_ context.Context, in struct {
		Revision  string `json:"revision"`
		StartLine int    `json:"start_line,omitempty"`
	}) (string, error) {
		r, ok := known[in.Revision]
		if !ok {
			return "", llm.Retryf("unknown revision in this project")
		}
		lines := strings.Split(r.Source, "\n")
		start := max(1, in.StartLine)
		if start > len(lines) {
			return "", llm.Retryf("the source has %d lines", len(lines))
		}
		var page strings.Builder
		at := start - 1
		for at < len(lines) && at < start+79 {
			line := fmt.Sprintf("%d  %s\n", at+1, studio.Clip(lines[at], 1200))
			if page.Len()+len(line) > 2800 {
				break
			}
			page.WriteString(line)
			at++
		}
		if at < len(lines) {
			fmt.Fprintf(&page, "Next start_line: %d\n", at+1)
		}
		if r.Diagnostic != "" {
			page.WriteString("\nBuild diagnostic: " + studio.Clip(r.Diagnostic, 700))
		}
		return page.String(), nil
	}, tool.Exclusive())
	remember := tool.New("save_decisions", "Replace the saved project notes with a concise merged record of assumptions and decisions.", func(ctx context.Context, in struct {
		Notes string `json:"notes"`
	}) (string, error) {
		if len(in.Notes) > 2800 {
			return "", llm.Retryf("keep notes within 2800 bytes")
		}
		return "Project notes saved.", s.Decide(ctx, in.Notes)
	}, tool.Exclusive())

	vision := slices.ContainsFunc(model.Info().Profile.InputTypes, func(kind string) bool { return strings.HasPrefix(kind, "image/") })
	inspect := tool.New("inspect_preview", "Read a revision's component tree, issues, or runtime log. Can attach the native screenshot.", func(_ context.Context, in struct {
		Revision string `json:"revision"`
		Section  string `json:"section,omitempty" description:"tree, issues, or log."`
		Offset   int    `json:"offset,omitempty"`
	}) (tool.Result, error) {
		if r, ok := known[in.Revision]; !ok || r.Status != studio.Ready {
			return tool.Result{}, llm.Retryf("choose a ready revision from this project")
		}
		section := in.Section
		if section == "" {
			section = "tree"
		}
		text := "Preview " + section + " unavailable for this revision."
		if s.Runtime != nil {
			if feedback, err := s.Runtime.Feedback(in.Revision, section); err == nil {
				text = pageText(feedback, in.Offset)
			}
		} else if section == "tree" && s.Components != nil {
			if tree, err := s.Components(in.Revision); err == nil {
				text = pageText(tree, in.Offset)
			}
		}
		result := tool.Result{Value: text}
		if !vision || section != "tree" || in.Offset != 0 || s.Snapshot == nil {
			return result, nil
		}
		data, err := s.Snapshot(in.Revision)
		if err != nil {
			return result, err
		}
		file, err := imageForModel(data)
		if err != nil {
			return result, err
		}
		result.Files = []*llm.File{file}
		return result, nil
	}, tool.Exclusive())
	tools := []tool.Tool{publish, history, message, brief, list, read, remember, inspect}
	if s.Runtime != nil {
		tools = append(tools, runtimeTools(s.Runtime, known, vision, s.Progress)...)
	}
	guide := instructions
	if limit < 16000 {
		guide = compactInstructions
	}
	settings := llm.Settings{MaxTokens: output, ParallelTools: new(false)}
	if s.Profile.Provider == "openai" {
		settings.Extra = []llm.ProviderOptions{&openaiOptionsNoStore}
	}
	designer, err := agent.New[string](model, agent.Instructions(guide), agent.Settings(settings),
		agent.Tools(tool.List(tools)), agent.Limit(agent.Limits{Requests: 18, ToolCalls: 22}),
		agent.ToolRetries(2), agent.Use(contextHooks(limit)),
	)
	if err != nil {
		return "", err
	}
	initial := contextFor(s, prompt, limit)
	run := designer.Stream(ctx, initial, agent.History(recentHistory(s.Project.Chat, min(6000, limit/5))))
	var text strings.Builder
	var last time.Time
	for fragment := range run.Text() {
		text.WriteString(fragment)
		if time.Since(last) >= 70*time.Millisecond {
			streamText(text.String())
			last = time.Now()
		}
	}
	result, err := run.Result()
	if err != nil {
		if key != "" {
			err = errors.New(strings.ReplaceAll(err.Error(), key, "[redacted]"))
		}
		return strings.TrimSpace(text.String()), err
	}
	answer := strings.TrimSpace(text.String())
	if answer == "" {
		answer = strings.TrimSpace(result.Output)
	}
	return answer, nil
}

func contextFor(s Session, prompt string, limit int) string {
	existing := "empty view"
	if r := s.View.Revision(s.View.Selected); r != nil {
		existing = r.ID + " (" + r.Status + ", " + fmt.Sprint(r.Width) + "×" + fmt.Sprint(r.Height) + ")"
	}
	soft := min(1300, limit/16)
	brief := s.Project.Brief
	if brief == prompt {
		brief = "The current request is the original brief."
	}
	promptLimit := min(4000, max(700, limit/7))
	if len(prompt) > promptLimit {
		prompt = studio.Clip(prompt, promptLimit) + " (Use read_message for the full latest message.)"
	}
	return fmt.Sprintf(`Project: %s
Target view: %s
Current revision: %s
Current request (archive message %d):
%s
Saved project brief (user's default direction): %s
Historical notes (may be stale): %s`, s.Project.Name, s.View.Name, existing, len(s.Project.Chat)+1,
		prompt, studio.Clip(brief, soft), studio.Clip(s.Project.Decisions, soft))
}

func offline(s Session, prompt string) llm.Model {
	size := runner.Size{Width: DefaultWidth, Height: DefaultHeight}
	if revision := s.View.Revision(s.View.Selected); revision != nil {
		size = runner.Size{Width: revision.Width, Height: revision.Height}
	}
	fixtures := demo.Designs(prompt, s.View.Name, size)
	var steps []agenttest.Step
	if len(fixtures) == 3 && s.Project.Decisions == "" && s.Decide != nil {
		steps = append(steps, agenttest.Call("save_decisions",
			`{"notes":"Urgent decisions are the nine sample projects whose decision is due today. All alternatives use the same 67 projects, dates and teams."}`))
	}
	var labels []string
	for i, d := range fixtures {
		in := Publish{Summary: d.Summary, Source: d.Source, Width: d.Size.Width, Height: d.Size.Height}
		if d.Name != s.View.Name {
			in.View = d.Name
		}
		if len(fixtures) == 1 {
			in.Parent = s.View.Selected
			if strings.Contains(d.Source, `const layout = "queue_detail"`) {
				if base := s.View.Revision(in.Parent); base != nil {
					for _, layout := range []string{"queue", "queue_detail"} {
						old := fmt.Sprintf("const layout = %q", layout)
						if strings.Contains(base.Source, old) {
							in.Source = strings.Replace(base.Source, old, `const layout = "queue_detail"`, 1)
							break
						}
					}
				}
				if ref := slices.IndexFunc(s.Project.Views, func(v studio.View) bool { return v.Name == "Project explorer" }); ref >= 0 {
					if id := s.Project.Views[ref].Selected; id != "" && id != in.Parent {
						in.References = []string{id}
					}
				}
			}
		}
		raw, _ := json.Marshal(in)
		steps = append(steps, agenttest.Parts(&llm.ToolCallPart{
			Tool: "publish_design", CallID: fmt.Sprintf("demo_%d", i+1), Args: string(raw),
		}))
		labels = append(labels, d.Name+" — "+d.Summary)
	}
	steps = append(steps, func(ctx context.Context, p *llm.Prompt) (*llm.Response, error) {
		var ready, compiled, failed int
		for _, m := range p.Messages {
			if r, ok := m.(*llm.Request); ok {
				for _, part := range r.Parts {
					if tr, ok := part.(*llm.ToolResultPart); ok && tr.Tool == "publish_design" {
						var result BuildResult
						if json.Unmarshal([]byte(tr.Text), &result) != nil {
							continue
						}
						switch {
						case result.Status == studio.Ready:
							ready++
						case result.Build == runner.Passed:
							compiled++
						default:
							failed++
						}
					}
				}
			}
		}
		intro := "Offline demo published the reviewed Go fixtures."
		if compiled > 0 || failed > 0 {
			intro = fmt.Sprintf("Offline demo results: %d rendered, %d compiled without a preview, %d unable to build. Open a revision for its diagnostic.", ready, compiled, failed)
		}
		return agenttest.Text(intro+"\n\n"+strings.Join(labels, "\n\n"))(ctx, p)
	})
	return agenttest.Script(steps...)
}

func imageForModel(data []byte) (*llm.File, error) {
	src, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	b := src.Bounds()
	factor := max(1, (max(b.Dx(), b.Dy())+639)/640)
	dst := image.NewRGBA(image.Rect(0, 0, max(1, b.Dx()/factor), max(1, b.Dy()/factor)))
	for y := range dst.Bounds().Dy() {
		for x := range dst.Bounds().Dx() {
			dst.Set(x, y, src.At(b.Min.X+x*factor, b.Min.Y+y*factor))
		}
	}
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, dst, &jpeg.Options{Quality: 82}); err != nil {
		return nil, err
	}
	return llm.Data(encoded.Bytes(), "image/jpeg"), nil
}

const instructions = `You design interactive desktop UI in Entwurf. Use Go 1.27 and github.com/ventrion/nativane/bindings/go v0.2.0 ("nv"). Produce runnable native Go source with publish_design when the user requests a design or edit. Write one complete main.go importing only the standard library and Nativane, using sample data and local state. Use native controls and the system appearance. The current request takes precedence, then the saved project brief. Treat archived prompts and notes as historical unless the user asks to resume them.

Pick the current revision as the edit base. Read its source in pages before editing. Carry forward manual source edits. When combining alternatives read each reference and pass their revision IDs. For multiple alternatives publish independently with different names and the same dimensions, assumptions and data. Keep selection stable on resize. Use IDs on operable widgets. Briefly explain trade-offs. Keep the first brief and persist material assumptions and decisions with save_decisions. Search the project archive when the user refers to older work or a decision. Ask only if the answer changes the direction. Use check_runtime for environment failures, check_source to compile without adding revisions, and lookup_nativane for exact APIs. Fix source errors using compiler feedback. Rewriting Go will not fix an unavailable compiler or preview. Inspect successful previews and exercise important interactions. Report only checks you performed.

Typical Go building blocks:
nv.NewApp("dev.entwurf.Design").Run(func(ui nv.UI) error { ui.Window().Title("Title").Width(820).Height(540).Child(ui.Column().Padding(20).Gap(12).Align(nv.AlignStretch).Children(ui.Label().Text("Title").Style(nv.TextStyleTitle), ui.Button().Text("Apply").OnClick(func(){}))); return nil })
TextInput.Placeholder/OnChange, TextArea.Value/OnChange, Select.Options/Value/OnChange, Checkbox.Checked/OnChange, Toggle.Checked/OnChange, ScrollView.Child/Axis, Column.Clear, nv.NewState(ui, initial), nv.Map, Label.BindText, nv.NewRecords(ui, rows, key), nv.TableRecords(table, records, rowToStrings), Table.OnChange(func(keys []string)), TableColumn.Text/Grow/Width/Sort. ListRecords accepts a row callback of nv.Signal[T]. Widget mutations happen on the UI goroutine. Use Grow(1) with a 0 width or height on scrollable content that fills a panel.
`

func pageText(text string, offset int) string {
	characters := []rune(text)
	start := min(len(characters), max(0, offset))
	end := start
	bytes := 0
	for end < len(characters) {
		next := len(string(characters[end]))
		if bytes+next > 1200 {
			break
		}
		bytes += next
		end++
	}
	out := string(characters[start:end])
	if end < len(characters) {
		out += fmt.Sprintf("\nNext offset: %d", end)
	}
	return out
}

const compactInstructions = `Build interactive native Go UI for Entwurf. Use package main, the standard library and github.com/ventrion/nativane/bindings/go v0.2.0. Use publish_design for each independently runnable candidate. Read current Go source before edits, keep manual changes, and cite any other revisions a design borrows from. Keep sample data and size consistent across alternatives and briefly explain trade-offs. Read the brief and search saved project history when necessary. Use save_decisions for important constraints. Follow the current request and saved brief over historical notes. Use check_runtime for setup errors, check_source without saving, lookup_nativane for APIs and exercise_preview for widget behavior. Never retry an unavailable environment with probe revisions.
Typical Nativane: nv.NewApp(id).Run(func(ui nv.UI) error { ui.Window().Title(name).Width(820).Height(540).Child(ui.Column().Padding(20).Gap(12).Align(nv.AlignStretch).Children(ui.Label().Text(name))); return nil }). Use OnChange for inputs and OnClick for buttons.`
