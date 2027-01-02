package main

import (
	"context"

	"github.com/ventrion/entwurf/internal/runner"
	nv "github.com/ventrion/nativane/bindings/go"
)

func (a *desktop) runtimeDialog() {
	ui := a.ui
	ctx, cancel := context.WithCancel(a.ctx)
	dialog := ui.Dialog().ID("runtime-dialog").Title("Runtime status").Width(590).Height(420).OnClosed(cancel)
	lines := ui.Column().Align(nv.AlignStretch).Gap(8).Child(a.text("Checking compiler and preview…"))
	a.form(dialog, ui.ScrollView().Height(0).Grow(1).Child(lines),
		ui.Row().Justify(nv.JustifyEnd).Child(ui.Button().Text("Close").OnClick(dialog.Close)))
	a.workers.Add(1)
	go func() {
		defer a.workers.Done()
		health := a.runner.Health(ctx)
		ui.Post(func() {
			if ctx.Err() != nil {
				return
			}
			lines.Clear().Child(a.heading(health.Platform + " · Nativane " + health.Bindings))
			for _, row := range []struct {
				name string
				info runner.Capability
			}{
				{"Go build", health.Build}, {"Snapshot", health.Snapshot},
				{"Live preview", health.Live}, {"Widget inspection", health.Inspection},
			} {
				label := row.name + " · Available"
				if !row.info.Available {
					label = row.name + " · Unavailable"
				}
				lines.Children(a.heading(label), a.text(row.info.Detail))
			}
		})
	}()
}
