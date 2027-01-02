package main

import (
	"context"
	"strings"
	"sync"

	"github.com/ventrion/entwurf/internal/runner"
	"github.com/ventrion/entwurf/internal/studio"
	nv "github.com/ventrion/nativane/bindings/go"
)

type work struct {
	cancel context.CancelFunc
	text   string
	status string
	target string
}

type desktop struct {
	ctx     context.Context
	ui      nv.UI
	store   *studio.Store
	runner  runner.Runner
	window  nv.Window
	work    map[string]*work
	workers sync.WaitGroup
	live    map[string]context.CancelFunc
	drafts  map[string]string
	showing map[string]int
	compare bool

	projects nv.Select
	tabs     nv.Row
	mode     nv.Button
	rail     nv.Column
	canvas   nv.Column
	log      nv.Column
	chatTail nv.Column
	stream   nv.Label
	activity nv.Label
	target   nv.Label
	alert    nv.Label
	profiles nv.Select
	composer nv.TextArea
	send     nv.Button
	stop     nv.Button
}

func newDesktop(ctx context.Context, ui nv.UI, store *studio.Store, r runner.Runner) *desktop {
	return &desktop{
		ctx: ctx, ui: ui, store: store, runner: r, work: make(map[string]*work),
		live: make(map[string]context.CancelFunc), drafts: make(map[string]string), showing: make(map[string]int),
	}
}

func (a *desktop) mount() {
	ui := a.ui
	a.window = ui.Window().ID("entwurf").Title("Entwurf").Width(1440).Height(860)
	a.projects = ui.Select().ID("project-picker").AccessibleLabel("Active project").Width(180).
		OnChange(a.selectProject)
	a.tabs = ui.Row().ID("view-tabs").Gap(5).Align(nv.AlignCenter)
	a.mode = ui.Button().ID("compare").Text("Compare").OnClick(func() {
		a.compare = !a.compare
		a.renderDesign()
	})
	a.rail = ui.Column().ID("revision-content").Gap(9).Align(nv.AlignStretch).Padding(12)
	a.canvas = ui.Column().ID("design-space").Width(0).Grow(1).Gap(12).Padding(18).Align(nv.AlignStretch)
	a.log = ui.Column().ID("chat-log").Gap(14).Align(nv.AlignStretch)
	a.chatTail = ui.Column().ID("chat-tail").Gap(6).Align(nv.AlignStretch)
	a.stream = ui.Label().ID("live-response").Wrap(true).Visible(false)
	a.activity = ui.Label().ID("activity").Wrap(true).Visible(false)
	a.target = ui.Label().ID("chat-target").Wrap(true)
	a.alert = ui.Label().ID("notice").Wrap(true).Visible(false)
	a.profiles = ui.Select().ID("active-model").Width(152).AccessibleLabel("Model profile").
		OnChange(a.selectProfile)
	a.composer = ui.TextArea().ID("prompt").AccessibleLabel("Message to the agent").Height(98).Wrap(true).
		OnChange(func(text string) {
			p, _ := a.active()
			a.drafts[p.ID] = text
			a.send.Enabled(a.work[p.ID] == nil && strings.TrimSpace(text) != "")
		})
	a.send = ui.Button().ID("send").Text("Send").OnClick(a.sendPrompt)
	a.stop = ui.Button().ID("stop").Text("Stop").OnClick(func() {
		p, _ := a.active()
		if job := a.work[p.ID]; job != nil {
			job.status = "Stopping…"
			job.cancel()
			a.renderActivity()
		}
	})

	top := ui.Row().ID("top-bar").PaddingInsets(nv.Insets{Top: 11, Right: 16, Bottom: 11, Left: 16}).
		Gap(10).Align(nv.AlignCenter).Children(
		a.title("Entwurf"), ui.Row().Width(12), a.projects,
		ui.Button().ID("manage-projects").Text("Projects").OnClick(a.projectDialog),
		ui.Button().ID("brief").Text("Brief & notes").OnClick(a.briefDialog),
		ui.Row().Width(0).Grow(1),
		ui.Button().ID("runtime-status").Text("Runtime status").OnClick(a.runtimeDialog),
		ui.Button().ID("agent-settings").Text("Agent settings").OnClick(a.providerDialog),
	)
	viewbar := ui.Row().ID("view-bar").Gap(8).Align(nv.AlignCenter).
		PaddingInsets(nv.Insets{Top: 8, Right: 16, Bottom: 8, Left: 16}).Children(
		a.heading("Views"),
		ui.ScrollView().ID("scroll-views").Axis(nv.ScrollAxisHorizontal).Width(0).Height(37).Grow(1).Child(a.tabs),
		ui.Button().ID("new-view").Text("+ View").OnClick(a.newViewDialog), a.mode,
	)
	chat := ui.Column().ID("agent-sidebar").Width(332).Shrink(0).Padding(14).Gap(10).Align(nv.AlignStretch).Children(
		ui.Row().Gap(8).Align(nv.AlignCenter).Children(
			a.heading("Agent").Grow(1), a.profiles,
			ui.Button().ID("history").Text("History").OnClick(a.historyDialog),
		),
		a.target, ui.Separator(),
		ui.ScrollView().ID("chat-scroll").Height(0).Grow(1).Child(
			ui.Column().Gap(12).Align(nv.AlignStretch).Children(a.log, a.chatTail.Children(a.stream, a.activity)),
		),
		ui.Separator(), a.composer,
		ui.Row().Gap(8).Align(nv.AlignCenter).Children(a.alert.Grow(1), ui.Row().Width(0).Grow(1), a.stop, a.send),
	)
	a.window.Child(ui.Column().Align(nv.AlignStretch).Children(
		top, ui.Separator(), viewbar, ui.Separator(),
		ui.Row().Height(0).Grow(1).Align(nv.AlignStretch).Gap(1).Children(
			ui.ScrollView().ID("revisions").Width(196).Shrink(0).Child(a.rail),
			ui.Row().Width(1), a.canvas, ui.Row().Width(1), chat,
		),
	))
	a.renderProject()
}

func (a *desktop) title(text string) nv.Label {
	return a.ui.Label().Text(text).Style(nv.TextStyleTitle)
}

func (a *desktop) heading(text string) nv.Label {
	return a.ui.Label().Text(text).Style(nv.TextStyleHeading)
}

func (a *desktop) text(text string) nv.Label {
	return a.ui.Label().Text(text).Wrap(true)
}

func (a *desktop) active() (*studio.Project, *studio.View) {
	state := a.store.State()
	p := state.Project(state.ActiveProject)
	return p, p.View(p.ActiveView)
}

func (a *desktop) notice(text string) {
	a.alert.Text(text).Visible(text != "")
}

func (a *desktop) problem(title string, err error) {
	a.ui.Message().Title(title).Text(studio.Clip(err.Error(), 1800)).Confirm("OK").Open(a.window)
}

func (a *desktop) change(fn func(*studio.Workspace) error) bool {
	if err := a.store.Update(fn); err != nil {
		a.problem("Could not save workspace", err)
		return false
	}
	return true
}

func (a *desktop) selectProject(label string) {
	state := a.store.State()
	for _, p := range state.Projects {
		if p.Name == label && p.ID != state.ActiveProject {
			a.activateProject(p.ID)
			return
		}
	}
}

func (a *desktop) activateProject(id string) {
	if a.change(func(state *studio.Workspace) error { state.ActiveProject = id; return nil }) {
		a.compare = false
		a.notice("")
		a.renderProject()
	}
}

func (a *desktop) selectView(id string) {
	p, _ := a.active()
	if p.ActiveView == id && !a.compare {
		return
	}
	if a.change(func(w *studio.Workspace) error { w.Project(p.ID).ActiveView = id; return nil }) {
		a.compare = false
		a.renderDesign()
		a.renderActivity()
	}
}

func (a *desktop) renderProject() {
	state := a.store.State()
	p, _ := a.active()
	var labels []string
	var selected string
	for _, project := range state.Projects {
		label := project.Name
		labels = append(labels, label)
		if project.ID == p.ID {
			selected = label
		}
	}
	a.projects.Options(labels...).Value(selected)
	labels = []string{"Offline demo"}
	selected = labels[0]
	for _, profile := range state.Profiles {
		label := profile.Name
		labels = append(labels, label)
		if profile.ID == p.ProfileID {
			selected = label
		}
	}
	a.profiles.Options(labels...).Value(selected)
	a.composer.Value(a.drafts[p.ID])
	a.renderDesign()
	a.renderChat(true)
}

func (a *desktop) selectProfile(label string) {
	p, _ := a.active()
	state := a.store.State()
	id := studio.DemoProfile
	if label != "Offline demo" {
		id = ""
		for _, profile := range state.Profiles {
			if profile.Name == label {
				id = profile.ID
				break
			}
		}
		if id == "" {
			return
		}
	}
	if id == p.ProfileID {
		return
	}
	if a.change(func(w *studio.Workspace) error { w.Project(p.ID).ProfileID = id; return nil }) {
		a.notice("")
		a.renderActivity()
	}
}
