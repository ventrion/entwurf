package main

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ventrion/entwurf/internal/runner"
	"github.com/ventrion/entwurf/internal/studio"
	nv "github.com/ventrion/nativane/bindings/go"
)

func (a *desktop) renderDesign() {
	ui := a.ui
	p, v := a.active()
	a.tabs.Clear()
	for _, view := range p.Views {
		button := ui.Button().ID("view-" + view.ID).Text(view.Name).
			OnClick(func() { a.selectView(view.ID) })
		if view.ID == v.ID {
			button.AccessibleDescription("Current design view").Enabled(a.compare)
		}
		a.tabs.Child(button)
	}
	a.rail.Clear().Children(
		a.heading("Revisions"),
		ui.Button().ID("view-settings").Text("Manage view").OnClick(a.viewDialog),
		ui.Separator(),
	)
	for i, r := range slices.Backward(v.Revisions) {
		name := fmt.Sprintf("r%d · %s", i+1, r.Status)
		if r.ID == v.Selected {
			name += " ✓"
		}
		a.rail.Child(ui.Button().ID("revision-" + r.ID).Text(name).AccessibleDescription(r.Summary).
			OnClick(func() { a.selectRevision(r.ID) }))
	}
	if len(v.Revisions) == 0 {
		a.rail.Child(a.text("Build a design to start its revision history."))
	}

	a.canvas.Clear()
	if a.compare {
		a.mode.Text("Back to design")
		a.renderComparison(p)
		return
	}
	a.mode.Text("Compare")
	r := v.Revision(v.Selected)
	if r == nil {
		a.canvas.Children(a.title(v.Name), ui.Separator(),
			ui.Column().Gap(14).Height(0).Grow(1).Justify(nv.JustifyCenter).Align(nv.AlignCenter).Children(
				a.heading("Start with a brief"),
				a.text("Describe a window and its main interactions in the agent chat."),
				ui.Button().ID("load-example").Text("Load dashboard brief").OnClick(func() {
					a.fillPrompt("Design a compact desktop dashboard for an engineering lead who manages 67 projects. Show which projects need a decision today. Use a dark theme. Give me three different ways to do this.")
				}),
			),
		)
		for _, candidate := range slices.Backward(v.Revisions) {
			if candidate.Status == studio.Building {
				a.canvas.Child(a.text("Building the first preview…"))
				break
			}
			if candidate.Diagnostic != "" {
				a.canvas.Child(a.text(candidate.Status + ". Select its revision to see the diagnostic."))
				break
			}
		}
		return
	}

	a.canvas.Children(ui.Row().Gap(8).Align(nv.AlignCenter).Children(
		a.title(v.Name).Width(0).Grow(1).Wrap(true),
		ui.Button().ID("open-live").Text("Open live").Enabled(r.Status == studio.Ready).
			OnClick(func() { a.openLive(*r) }),
		ui.Button().ID("go-source").Text("Edit Go").Enabled(r.Status != studio.Building).
			OnClick(func() { a.sourceDialog(*r) }),
		ui.Button().ID("export").Text("Export Go").Enabled(r.HasBuild()).
			OnClick(func() { a.exportDialog(v.Name, *r) }),
	),
		ui.Separator(),
		a.text(r.Summary).ID("revision-summary"),
	)
	var lineage []string
	if parent := revisionName(p, r.Parent); parent != "" {
		lineage = append(lineage, "Based on "+parent)
	}
	for _, id := range r.References {
		if reference := revisionName(p, id); reference != "" {
			lineage = append(lineage, "Uses "+reference)
		}
	}
	if len(lineage) != 0 {
		a.canvas.Child(a.text(strings.Join(lineage, " · ")).ID("revision-lineage"))
	}
	if r.Status != studio.Ready {
		a.canvas.Child(a.heading(r.Status))
		if r.Diagnostic != "" {
			a.canvas.Child(ui.ScrollView().Height(0).Grow(1).Child(a.text(r.Diagnostic).ID("diagnostic")))
		} else if r.Status == studio.Compiled {
			a.canvas.Child(a.text("Go build passed. Preview skipped."))
		}
		return
	}

	frame, err := a.runner.Snapshot(r.ID)
	if err != nil {
		a.canvas.Child(a.text("Preview image unavailable. The revision source is still available."))
	} else {
		a.canvas.Child(ui.Row().Height(0).Grow(1).Align(nv.AlignStretch).Child(
			ui.Image().ID("live-snapshot").AccessibleLabel(v.Name + " native preview").
				Data(frame).Width(0).Grow(1).Fit(nv.ImageFitContain),
		))
	}
	footer := ui.Row().Gap(8).Align(nv.AlignCenter).Children(
		a.text(fmt.Sprintf("Snapshot · %d × %d", r.Width, r.Height)).Grow(1),
		ui.Button().ID("reference").Text("Copy revision ID").OnClick(func() {
			ui.CopyText(r.ID)
			a.notice("Revision ID copied.")
		}),
	)
	if tree, err := a.runner.Components(r.ID); err == nil {
		footer.Child(ui.Button().ID("components").Text("Components").OnClick(func() {
			dialog := ui.Dialog().Title("Native component tree").Width(760).Height(610)
			a.form(dialog,
				ui.TextArea().AccessibleLabel("Native component tree").Value(tree).Height(0).Grow(1),
				ui.Row().Justify(nv.JustifyEnd).Child(ui.Button().Text("Close").OnClick(dialog.Close)),
			)
		}))
	}
	a.canvas.Child(footer)
	for _, candidate := range slices.Backward(v.Revisions) {
		if candidate.ID == r.ID {
			break
		}
		if candidate.Status == studio.Building {
			a.canvas.Child(a.text("Building a new revision…"))
			break
		}
		if candidate.Diagnostic != "" {
			a.canvas.Child(a.text("Newer revision · " + candidate.Status))
			break
		}
	}
}

func revisionName(p *studio.Project, id string) string {
	if id == "" {
		return ""
	}
	for _, view := range p.Views {
		for i, r := range view.Revisions {
			if r.ID == id {
				return fmt.Sprintf("%s r%d", view.Name, i+1)
			}
		}
	}
	return ""
}

func (a *desktop) selectRevision(id string) {
	p, v := a.active()
	if a.change(func(state *studio.Workspace) error {
		state.Project(p.ID).View(v.ID).Selected = id
		return nil
	}) {
		a.compare = false
		a.renderDesign()
		a.renderActivity()
	}
}

func (a *desktop) renderComparison(p *studio.Project) {
	ui := a.ui
	deck := ui.Column().ID("comparison-deck").Gap(12).Align(nv.AlignStretch)
	hasDesigns := false
	for _, v := range p.Views {
		r := v.Revision(v.Selected)
		if r == nil || r.Status != studio.Ready {
			for _, candidate := range slices.Backward(v.Revisions) {
				if candidate.Status == studio.Ready {
					r = &candidate
					break
				}
			}
		}
		if r == nil || r.Status != studio.Ready {
			continue
		}
		frame, err := a.runner.Snapshot(r.ID)
		if err != nil {
			continue
		}
		hasDesigns = true
		card := ui.Row().Gap(12).Align(nv.AlignCenter).Children(
			ui.Image().Data(frame).Width(270).Height(172).Fit(nv.ImageFitContain).
				AccessibleLabel(v.Name+" snapshot"),
			ui.Column().Width(0).Grow(1).Gap(8).Align(nv.AlignStretch).Children(
				a.heading(v.Name).Wrap(true), a.text(r.Summary),
				ui.Row().Gap(8).Children(
					ui.Button().ID("compare-select-"+v.ID).Text("Select").OnClick(func() {
						a.openFromCompare(p.ID, v.ID, r.ID)
					}),
					ui.Button().ID("compare-live-"+v.ID).Text("Open live").OnClick(func() { a.openLive(*r) }),
				),
			),
		)
		deck.Children(card, ui.Separator())
	}
	if !hasDesigns {
		deck.Child(a.text("Ready designs will appear here as same-size snapshots."))
	}
	a.canvas.Children(a.title("Compare designs"), ui.Separator(),
		ui.ScrollView().Height(0).Grow(1).Child(deck),
	)
}

func (a *desktop) openFromCompare(project, view, revision string) {
	if a.change(func(w *studio.Workspace) error {
		p := w.Project(project)
		p.ActiveView = view
		p.View(view).Selected = revision
		return nil
	}) {
		a.compare = false
		a.renderDesign()
		a.renderActivity()
	}
}

func (a *desktop) openLive(r studio.Revision) {
	if _, ok := a.live[r.ID]; ok {
		a.notice("This revision is already open.")
		return
	}
	ctx, cancel := context.WithCancel(a.ctx)
	a.live[r.ID] = cancel
	a.notice("Opening native preview…")
	a.workers.Add(1)
	go func() {
		defer a.workers.Done()
		err := a.runner.Live(ctx, r.ID, runner.Size{Width: r.Width, Height: r.Height}, func() {
			a.ui.Post(func() { a.notice("") })
		})
		cancel()
		a.ui.Post(func() {
			delete(a.live, r.ID)
			a.notice("")
			if err != nil && a.ctx.Err() == nil {
				a.problem("Could not open live preview", err)
			}
		})
	}()
}

func (a *desktop) exportDialog(view string, revision studio.Revision) {
	name := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, strings.ToLower(view))
	name = strings.Trim(name, "-")
	if name == "" {
		name = "entwurf-design"
	}
	base := name + "-" + revision.ID[:min(6, len(revision.ID))]
	a.ui.OpenDialog().ID("export-folder").Title("Choose the parent folder for the Go project").Folder(true).
		OnConfirm(func(paths []string) {
			if len(paths) == 0 {
				return
			}
			dir := filepath.Join(paths[0], base)
			if err := runner.Export(dir, revision.Source); err != nil {
				a.problem("Could not export Go project", err)
				return
			}
			a.ui.Message().ID("export-complete").Title("Go project exported").Text(dir).Confirm("Done").Open(a.window)
		}).Open(a.window)
}
