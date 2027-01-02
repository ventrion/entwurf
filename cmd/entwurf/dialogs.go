package main

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/ventrion/entwurf/internal/assistant"
	"github.com/ventrion/entwurf/internal/studio"
	nv "github.com/ventrion/nativane/bindings/go"
)

func (a *desktop) form(dialog nv.Dialog, children ...nv.Child) {
	dialog.Child(a.ui.Column().Padding(18).Gap(12).Align(nv.AlignStretch).Children(children...)).Open(a.window)
}

func (a *desktop) field(id, label, value, placeholder string, update func(string)) nv.Column {
	input := a.ui.TextInput().ID(id).Value(value).Placeholder(placeholder).OnChange(update)
	return a.ui.Column().Gap(4).Align(nv.AlignStretch).Children(a.ui.Label().Text(label).Names(input), input)
}

func (a *desktop) projectDialog() {
	ui := a.ui
	p, _ := a.active()
	dialog := ui.Dialog().ID("projects-dialog").Title("Projects").Width(490).Height(460)
	name := p.Name
	newName := ""
	status := a.text("")
	list := ui.Column().Gap(6).Align(nv.AlignStretch)
	state := a.store.State()
	for _, project := range state.Projects {
		list.Child(ui.Button().ID("project-" + project.ID).Text(project.Name).
			Enabled(project.ID != p.ID).OnClick(func() { dialog.Close(); a.activateProject(project.ID) }))
	}
	validate := func(value, except string) bool {
		if value == "" || len(value) > 64 {
			status.Text("Enter a project name of up to 64 bytes.")
			return false
		}
		for _, other := range a.store.State().Projects {
			if other.ID != except && strings.EqualFold(value, other.Name) {
				status.Text("A project already uses that name.")
				return false
			}
		}
		return true
	}
	a.form(dialog,
		ui.ScrollView().Height(0).Grow(1).Child(list), ui.Separator(),
		a.field("project-name", "Current project name", name, "", func(value string) { name = value }),
		ui.Row().Gap(8).Children(
			ui.Button().ID("rename-project").Text("Rename").OnClick(func() {
				value := strings.TrimSpace(name)
				if validate(value, p.ID) && a.change(func(state *studio.Workspace) error {
					state.Project(p.ID).Name = value
					return nil
				}) {
					dialog.Close()
					a.renderProject()
				}
			}),
			ui.Button().ID("delete-project").Text("Delete…").Enabled(a.work[p.ID] == nil).OnClick(func() {
				dialog.Close()
				a.confirm("Delete project?", "Delete "+p.Name+" and its saved conversation and revisions?", func() {
					if a.change(func(state *studio.Workspace) error {
						state.Projects = slices.DeleteFunc(state.Projects, func(project studio.Project) bool { return project.ID == p.ID })
						if len(state.Projects) == 0 {
							state.Projects = []studio.Project{studio.NewProject("Untitled project")}
						}
						state.ActiveProject = state.Projects[0].ID
						return nil
					}) {
						for _, view := range p.Views {
							a.discard(view)
						}
						delete(a.drafts, p.ID)
						delete(a.showing, p.ID)
						a.compare = false
						a.notice("")
						a.renderProject()
					}
				})
			}),
		),
		ui.Separator(),
		a.field("new-project-name", "New project name", "", "", func(value string) { newName = value }),
		status,
		ui.Row().Gap(8).Justify(nv.JustifyEnd).Children(
			ui.Button().Text("Close").OnClick(dialog.Close),
			ui.Button().ID("create-project").Text("Create project").OnClick(func() {
				value := strings.TrimSpace(newName)
				if !validate(value, "") {
					return
				}
				project := studio.NewProject(value)
				if a.change(func(state *studio.Workspace) error {
					state.Projects = append(state.Projects, project)
					state.ActiveProject = project.ID
					return nil
				}) {
					dialog.Close()
					a.compare = false
					a.notice("")
					a.renderProject()
				}
			}),
		),
	)
}

func (a *desktop) confirm(title, text string, done func()) {
	a.ui.Message().Title(title).Text(text).Confirm("Delete").Cancel("Cancel").
		OnConfirm(done).Open(a.window)
}

func (a *desktop) discard(view studio.View) {
	for _, r := range view.Revisions {
		if cancel, ok := a.live[r.ID]; ok {
			cancel()
		}
		if err := a.runner.Remove(r.ID); err != nil {
			a.notice("A preview file could not be removed.")
		}
	}
}

func (a *desktop) briefDialog() {
	ui := a.ui
	p, _ := a.active()
	brief, notes := p.Brief, p.Decisions
	dialog := ui.Dialog().ID("brief-dialog").Title("Project brief & notes").Width(650).Height(530)
	status := a.text("")
	briefField := ui.TextArea().ID("project-brief").Height(0).Grow(1).Value(brief).Wrap(true).OnChange(func(value string) { brief = value })
	notesField := ui.TextArea().ID("project-notes").Height(0).Grow(1).Value(notes).Wrap(true).OnChange(func(value string) { notes = value })
	a.form(dialog,
		a.heading("Original brief").Names(briefField), briefField,
		a.heading("Assumptions and decisions").Names(notesField), notesField,
		status,
		ui.Row().Gap(8).Justify(nv.JustifyEnd).Children(ui.Button().Text("Cancel").OnClick(dialog.Close),
			ui.Button().ID("save-brief").Text("Save").OnClick(func() {
				if len(brief) > 4000 || len(notes) > 2800 {
					status.Text("Use up to 4,000 bytes for the brief and 2,800 for notes.")
					return
				}
				current, _ := a.active()
				if notes != p.Decisions && current.Decisions != p.Decisions {
					status.Text("The agent updated these notes. Reopen this dialog to see them before saving.")
					return
				}
				if a.change(func(w *studio.Workspace) error {
					project := w.Project(p.ID)
					project.Brief = strings.TrimSpace(brief)
					if notes != p.Decisions {
						project.Decisions = strings.TrimSpace(notes)
					}
					return nil
				}) {
					dialog.Close()
				}
			}),
		),
	)
}

func (a *desktop) newViewDialog() { a.editView(true) }

func (a *desktop) viewDialog() { a.editView(false) }

func (a *desktop) editView(create bool) {
	ui := a.ui
	p, v := a.active()
	dialogTitle, name := "Manage view", v.Name
	if create {
		dialogTitle, name = "New view", ""
	}
	dialog := ui.Dialog().ID("view-dialog").Title(dialogTitle).Width(440).Height(210)
	status := a.text("")
	save := func() {
		value := strings.TrimSpace(name)
		if value == "" || len(value) > 64 {
			status.Text("Enter a view name of up to 64 bytes.")
			return
		}
		for _, other := range p.Views {
			if (create || other.ID != v.ID) && strings.EqualFold(value, other.Name) {
				status.Text("A view already uses that name.")
				return
			}
		}
		if a.change(func(w *studio.Workspace) error {
			project := w.Project(p.ID)
			if create {
				view := studio.View{ID: studio.NewID(), Name: value}
				project.Views = append(project.Views, view)
				project.ActiveView = view.ID
			} else {
				project.View(v.ID).Name = value
			}
			return nil
		}) {
			dialog.Close()
			a.compare = false
			a.renderDesign()
			a.renderActivity()
		}
	}
	buttons := ui.Row().Gap(8).Justify(nv.JustifyEnd).Children(
		ui.Button().Text("Cancel").OnClick(dialog.Close),
		ui.Button().ID("save-view").Text("Save view").OnClick(save),
	)
	if !create {
		buttons.Insert(0, ui.Button().ID("delete-view").Text("Delete…").Enabled(len(p.Views) > 1 && a.work[p.ID] == nil).
			OnClick(func() {
				dialog.Close()
				a.confirm("Delete view?", "Delete "+v.Name+" and all of its revisions?", func() {
					if a.change(func(w *studio.Workspace) error {
						project := w.Project(p.ID)
						project.Views = slices.DeleteFunc(project.Views, func(view studio.View) bool { return view.ID == v.ID })
						project.ActiveView = project.Views[0].ID
						return nil
					}) {
						a.discard(*v)
						a.compare = false
						a.renderDesign()
						a.renderActivity()
					}
				})
			}))
	}
	a.form(dialog, a.field("view-name", "View name", name, "For example, Settings", func(value string) { name = value }), status, buttons)
}

func (a *desktop) historyDialog() {
	ui := a.ui
	p, _ := a.active()
	dialog := ui.Dialog().ID("history-dialog").Title("Project history").Width(670).Height(570)
	search := ""
	limit := 60
	results := ui.Column().Gap(12).Align(nv.AlignStretch)
	var update func()
	update = func() {
		results.Clear()
		matches, more := studio.Search(p.Chat, search, 0, limit)
		if len(matches) == 0 {
			results.Child(a.text("No messages match."))
			return
		}
		for _, m := range matches {
			msg := p.Chat[m.Index-1]
			results.Children(a.heading(fmt.Sprintf("%d · %s · %s", m.Index, m.Role, m.View)),
				a.text(m.Text), ui.Button().Text("Copy message").OnClick(func() { ui.CopyText(msg.Text) }), ui.Separator())
		}
		if more {
			results.Child(ui.Button().Text("More results").OnClick(func() { limit += 60; update() }))
		}
	}
	update()
	a.form(dialog,
		a.field("search-history", "Search saved messages", "", "Find a decision, design or phrase", func(value string) {
			search = value
			limit = 60
			update()
		}),
		ui.ScrollView().Height(0).Grow(1).Child(results),
		ui.Row().Justify(nv.JustifyEnd).Child(ui.Button().Text("Close").OnClick(dialog.Close)),
	)
}

func (a *desktop) sourceDialog(revision studio.Revision) {
	ui := a.ui
	p, v := a.active()
	dialog := ui.Dialog().ID("source-dialog").Title("Go source · " + v.Name).Width(920).Height(680)
	source := revision.Source
	status := a.text("")
	editor := ui.TextArea().ID("source-editor").AccessibleLabel("main.go source code").Height(0).Grow(1).
		Wrap(false).Value(source).OnChange(func(value string) { source = value })
	build := func(only bool) {
		if strings.TrimSpace(source) == "" {
			status.Text("Enter the Go source to build.")
			return
		}
		dialog.Close()
		a.buildManual(*p, *v, revision, source, only)
	}
	a.form(dialog, editor, status,
		ui.Row().Gap(8).Justify(nv.JustifyEnd).Children(
			ui.Button().Text("Copy source").OnClick(func() { ui.CopyText(source) }),
			ui.Button().Text("Close").OnClick(dialog.Close),
			ui.Button().ID("build-only").Text("Build only").Enabled(a.work[p.ID] == nil).OnClick(func() { build(true) }),
			ui.Button().ID("build-source").Text("Build & preview").Enabled(a.work[p.ID] == nil).OnClick(func() { build(false) }),
		),
	)
}

func (a *desktop) buildManual(p studio.Project, v studio.View, base studio.Revision, source string, only bool) {
	if a.work[p.ID] != nil {
		return
	}
	ctx, cancel := context.WithCancel(a.ctx)
	job := &work{cancel: cancel, status: "Building Go source…", target: targetDescription(&v)}
	a.work[p.ID] = job
	a.renderActivity()
	a.workers.Add(1)
	go func() {
		defer a.workers.Done()
		defer cancel()
		_, err := a.publish(ctx, p.ID, v.ID, base.ID, job, assistant.Publish{
			Parent: base.ID, Summary: "Manual Go source edit.", Source: source,
			Width: base.Width, Height: base.Height, BuildOnly: only,
		})
		a.ui.Post(func() { a.finishJob(p.ID, v.Name, job, "", err) })
	}()
}

func (a *desktop) providerDialog() {
	ui := a.ui
	p, _ := a.active()
	dialog := ui.Dialog().ID("provider-settings").Title("Agent settings").Width(590).Height(570)
	editor := ui.Column().Gap(10).Align(nv.AlignStretch)
	profiles := []string{"New profile"}
	current := p.ProfileID
	lookup := map[string]string{"New profile": ""}
	selected := profiles[0]
	for _, profile := range a.store.State().Profiles {
		profiles = append(profiles, profile.Name)
		lookup[profile.Name] = profile.ID
		if profile.ID == current {
			selected = profile.Name
		}
	}
	render := func(id string) {
		profile := a.store.State().Profile(id)
		if profile.ID == studio.DemoProfile {
			profile = studio.Profile{Provider: "openai", ContextLimit: assistant.DefaultContext}
		}
		provider := assistant.ProviderByID(profile.Provider)
		var choices []string
		for _, entry := range assistant.Providers {
			choices = append(choices, entry.Label)
		}
		value := strconv.Itoa(profile.ContextLimit)
		model := ui.TextInput().ID("model-id").Placeholder(provider.Example).Value(profile.Model).
			OnChange(func(value string) { profile.Model = value })
		endpoint := ui.TextInput().ID("endpoint").Placeholder(provider.URL).Value(profile.Endpoint).
			OnChange(func(value string) { profile.Endpoint = value })
		key := ui.TextInput().ID("key-env").Placeholder(provider.KeyEnv).Value(profile.KeyEnv).
			OnChange(func(value string) { profile.KeyEnv = value })
		vision := ui.Checkbox().ID("profile-vision").Text("Model accepts preview images").
			Checked(profile.Vision).Visible(profile.Provider == "compatible").OnChange(func(value bool) { profile.Vision = value })
		providerPicker := ui.Select().ID("provider").Options(choices...).Value(provider.Label).OnChange(func(label string) {
			for _, entry := range assistant.Providers {
				if entry.Label == label {
					profile.Provider = entry.ID
					model.Placeholder(entry.Example)
					endpoint.Placeholder(entry.URL)
					key.Placeholder(entry.KeyEnv)
					vision.Visible(entry.ID == "compatible")
					return
				}
			}
		})
		status := a.text("")
		buttons := ui.Row().Gap(8).Justify(nv.JustifyEnd).Children(ui.Button().Text("Cancel").OnClick(dialog.Close),
			ui.Button().ID("save-profile").Text("Save & use").OnClick(func() {
				profile.Name = strings.TrimSpace(profile.Name)
				profile.Model = strings.TrimSpace(profile.Model)
				profile.Endpoint = strings.TrimSpace(profile.Endpoint)
				profile.KeyEnv = strings.TrimSpace(profile.KeyEnv)
				profile.ContextLimit, _ = strconv.Atoi(strings.TrimSpace(value))
				if err := assistant.ValidateProfile(profile); err != nil {
					status.Text(err.Error())
					return
				}
				for _, other := range a.store.State().Profiles {
					if other.ID != id && strings.EqualFold(other.Name, profile.Name) {
						status.Text("A model profile already uses that name.")
						return
					}
				}
				if strings.EqualFold(profile.Name, "Offline demo") || strings.EqualFold(profile.Name, "New profile") {
					status.Text("Choose another profile name.")
					return
				}
				if a.change(func(w *studio.Workspace) error {
					if id == "" {
						profile.ID = studio.NewID()
						w.Profiles = append(w.Profiles, profile)
					} else {
						for i := range w.Profiles {
							if w.Profiles[i].ID == id {
								w.Profiles[i] = profile
								break
							}
						}
					}
					w.Project(p.ID).ProfileID = profile.ID
					return nil
				}) {
					dialog.Close()
					a.renderProject()
				}
			}))
		if id != "" {
			buttons.Insert(0, ui.Button().ID("delete-profile").Text("Delete…").OnClick(func() {
				dialog.Close()
				a.confirm("Delete model profile?", "Projects using this profile will switch to Offline demo.", func() {
					if a.change(func(w *studio.Workspace) error {
						w.Profiles = slices.DeleteFunc(w.Profiles, func(other studio.Profile) bool { return other.ID == id })
						for i := range w.Projects {
							if w.Projects[i].ProfileID == id {
								w.Projects[i].ProfileID = studio.DemoProfile
							}
						}
						return nil
					}) {
						a.renderProject()
					}
				})
			}))
		}
		editor.Clear().Children(
			a.field("profile-name", "Profile name", profile.Name, "For example, Local design model", func(value string) { profile.Name = value }),
			ui.Label().Text("Provider").Names(providerPicker), providerPicker,
			ui.Label().Text("Model ID").Names(model), model,
			ui.Label().Text("API base URL").Names(endpoint), endpoint,
			ui.Label().Text("API key environment variable").Names(key), key,
			a.field("context-limit", "Model context window in tokens", value, "", func(text string) { value = text }),
			vision, status, buttons,
		)
	}
	picker := ui.Select().ID("profile-picker").Options(profiles...).Value(selected).
		OnChange(func(value string) { render(lookup[value]) })
	render(lookup[selected])
	a.form(dialog, ui.Label().Text("Saved model profiles").Names(picker), picker, ui.Separator(),
		ui.ScrollView().Height(0).Grow(1).Child(editor),
	)
}
