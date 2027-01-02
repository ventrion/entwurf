package assistant

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ventrion/dachs/llm"
	"github.com/ventrion/dachs/tool"
	"github.com/ventrion/entwurf/internal/runner"
	"github.com/ventrion/entwurf/internal/studio"
)

func runtimeTools(r *runner.Runner, known map[string]studio.Revision, vision bool, progress func(string)) []tool.Tool {
	if progress == nil {
		progress = func(string) {}
	}
	health := tool.New("check_runtime", "Check the Go SDK, snapshots, live windows, and inspector without adding revisions.",
		func(ctx context.Context, _ struct{}) (runner.Health, error) {
			progress("Checking runtime…")
			return r.Health(ctx), nil
		})
	check := tool.New("check_source", "Compile draft or saved Go source without adding revisions or running it.", func(ctx context.Context, in struct {
		Source   string `json:"source,omitempty"`
		Revision string `json:"revision,omitempty"`
	}) (runner.Report, error) {
		source := in.Source
		if in.Revision != "" {
			revision, ok := known[in.Revision]
			if !ok || source != "" {
				return runner.Report{}, llm.Retryf("give one draft source or one revision ID in this project")
			}
			source = revision.Source
		}
		progress("Checking Go source…")
		return r.CheckSource(ctx, source), nil
	}, tool.Exclusive(), tool.Timeout(100*time.Second))
	lookup := tool.New("lookup_nativane", "Read exact documentation from the installed Go binding for a symbol like OpenDialog.OnConfirm.", func(ctx context.Context, in struct {
		Symbol string `json:"symbol"`
		Offset int    `json:"offset,omitempty"`
	}) (string, error) {
		progress("Looking up Nativane API…")
		doc, err := r.API(ctx, in.Symbol)
		if err != nil {
			return studio.Clip(err.Error(), 1100), nil
		}
		return pageText(doc, in.Offset), nil
	})
	exercise := tool.New("exercise_preview", "Run up to five widget actions against a revision in a fresh isolated window. Returns action results and final UI state.", func(ctx context.Context, in struct {
		Revision string          `json:"revision"`
		Actions  []runner.Action `json:"actions"`
		Contains string          `json:"expect_tree_text,omitempty" description:"Optional exact text to look for in the final tree."`
	}) (tool.Result, error) {
		rev, ok := known[in.Revision]
		if !ok || rev.Status != studio.Ready {
			return tool.Result{}, llm.Retryf("choose a ready revision in the current project")
		}
		size := runner.Size{Width: rev.Width, Height: rev.Height}
		if !size.Valid() {
			size = runner.Size{Width: DefaultWidth, Height: DefaultHeight}
		}
		progress("Testing native controls…")
		seen, err := r.Exercise(ctx, rev.ID, size, in.Actions)
		if err != nil {
			return tool.Result{Value: studio.Clip(fmt.Sprintf("%s\n%s", err, seen.Log), 1600), Failed: true}, nil
		}
		feedback := map[string]any{
			"actions": studio.Clip(seen.Actions, 1200),
			"tree":    studio.Clip(seen.Tree, 1700),
			"issues":  studio.Clip(seen.Issues, 950),
			"log":     studio.Clip(seen.Log, 450),
		}
		if in.Contains != "" {
			feedback["expected_text_observed"] = strings.Contains(seen.Tree, in.Contains)
		}
		result := tool.Result{Value: feedback}
		if vision && len(seen.Frame) > 0 {
			if image, err := imageForModel(seen.Frame); err == nil {
				result.Files = []*llm.File{image}
			}
		}
		return result, nil
	}, tool.Exclusive())
	return []tool.Tool{health, check, lookup, exercise}
}
