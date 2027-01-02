// Package demo provides reviewed, deterministic Go designs for trial runs.
package demo

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/ventrion/entwurf/internal/runner"
)

type Candidate struct {
	Name, Source, Summary string
	Size                  runner.Size
}

func Designs(prompt, view string, size runner.Size) []Candidate {
	if !size.Valid() {
		size = runner.Size{Width: 820, Height: 540}
	}
	query := strings.ToLower(prompt)
	if strings.Contains(query, "file browser") || strings.Contains(query, "file manager") {
		return []Candidate{makeCandidate("File browser", "A folder list and searchable files share one window.", size, fileBrowser)}
	}
	if strings.Contains(query, "combine") || strings.Contains(query, "detail pane") || strings.Contains(query, "this order") {
		return []Candidate{dashboardCandidate(view, "queue_detail",
			"Kept urgent decisions in queue order and added a persistent detail pane.", size)}
	}
	if strings.Contains(query, "three") || strings.Contains(query, "3 alternatives") {
		return []Candidate{
			dashboardCandidate("Project table", "table", "Sortable columns show the whole portfolio. Decision review takes an extra click.", size),
			dashboardCandidate("Decision queue", "queue", "Due decisions come first. Portfolio status takes a filter change.", size),
			dashboardCandidate("Project explorer", "explorer", "A list and detail pane keep decisions in context. The list shows fewer fields.", size),
		}
	}
	if strings.Contains(query, "dashboard") || strings.Contains(query, "queue") {
		return []Candidate{dashboardCandidate(view, "queue", "The queue groups urgent decisions and opens a summary for the selected project.", size)}
	}
	return []Candidate{makeCandidate(view,
		"Created an interactive starter view from the brief.", size, strings.ReplaceAll(starter, "%BRIEF%", strconv.Quote(clip(prompt))))}
}

func clip(s string) string {
	runes := []rune(s)
	return string(runes[:min(len(runes), 240)])
}

func dashboardCandidate(name, layout, summary string, size runner.Size) Candidate {
	body := strings.ReplaceAll(dashboard, "%LAYOUT%", strconv.Quote(layout))
	return makeCandidate(name, summary, size, body)
}

func makeCandidate(name, summary string, size runner.Size, body string) Candidate {
	source := strings.NewReplacer(
		"%TITLE%", strconv.Quote(name),
		"%WIDTH%", fmt.Sprint(size.Width),
		"%HEIGHT%", fmt.Sprint(size.Height),
	).Replace(body)
	return Candidate{Name: name, Source: source, Summary: summary, Size: size}
}

const starter = `package main

import (
	"log"

	nv "github.com/ventrion/nativane/bindings/go"
)

func main() {
	err := nv.NewApp("dev.entwurf.Starter").Run(func(ui nv.UI) error {
		state := ui.Label().ID("result").Text("Ready")
		input := ui.TextInput().ID("name").Placeholder("Name your design").Grow(1)
		name := ""
		input.OnChange(func(value string) { name = value })
		ui.Window().Title(%TITLE%).Width(%WIDTH%).Height(%HEIGHT%).Child(
			ui.Column().Padding(24).Gap(14).Align(nv.AlignStretch).Children(
				ui.Label().Style(nv.TextStyleTitle).Text(%TITLE%),
				ui.Label().Wrap(true).Text(%BRIEF%),
				ui.Separator(),
				ui.Row().Gap(8).Children(input, ui.Button().ID("apply").Text("Apply").OnClick(func() {
					if name != "" {
						state.Text("Selected: " + name)
					}
				})),
				state,
			),
		)
		return nil
	})
	if err != nil {
		log.Fatal(err)
	}
}
`

const dashboard = `package main

import (
	"fmt"
	"log"
	"strings"

	nv "github.com/ventrion/nativane/bindings/go"
)

const layout = %LAYOUT%

type project struct {
	name, owner, due, decision string
}

func projects() []project {
	names := []string{"Atlas", "Beacon", "Cedar", "Delta", "Ember", "Fieldwork", "Glacier", "Harbor", "Iris"}
	owners := []string{"Platform", "Developer tools", "Infrastructure", "Product"}
	decisions := []string{"Approve rollout", "Choose migration window", "Confirm owner", "Review proposal"}
	result := make([]project, 67)
	for i := range result {
		due := "This week"
		if i < 9 {
			due = "Today"
		} else if i > 24 {
			due = "Later"
		}
		result[i] = project{fmt.Sprintf("%s %02d", names[i%len(names)], i+1), owners[i%4], due, decisions[i%4]}
	}
	return result
}

func main() {
	err := nv.NewApp("dev.entwurf.Decisions").Run(func(ui nv.UI) error {
		all := projects()
		records := nv.NewRecords(ui, all, func(p project) string { return p.name })
		query, scope, selected := "", "All decisions", ""
		if layout == "queue" || layout == "queue_detail" {
			scope = "Due today"
		}
		initial := fmt.Sprintf("%d projects · 9 decisions due today", len(all))
		count := ui.Label().ID("count").Text(initial)
		title := ui.Label().ID("selection").Style(nv.TextStyleHeading).Text("Select a project")
		detail := ui.Label().ID("detail").Wrap(true).Text("Choose a project to see its next decision.")
		applySelection := func(items []string) {
			if len(items) == 0 { return }
			selected = items[0]
			for _, p := range all {
				if p.name == selected {
					title.Text(p.name)
					detail.Text(p.decision + "\n" + p.owner + " · " + p.due)
					break
				}
			}
		}

		table := ui.Table().ID("projects").Height(0).Grow(1).OnChange(applySelection).Children(
			ui.TableColumn().Text("Project").Grow(1).Sort(nv.SortOrderAscending),
			ui.TableColumn().Text("Team").Width(140),
			ui.TableColumn().Text("Due").Width(100),
			ui.TableColumn().Text("Decision").Grow(1),
		)
		nv.TableRecords(table, records, func(p project) []string { return []string{p.name, p.owner, p.due, p.decision} })
		listRows := ui.Column().Gap(4).Align(nv.AlignStretch)
		list := ui.ScrollView().ID("projects-list").Grow(1).Child(listRows)
		filter := func() {
			var current []project
			for _, p := range all {
				if scope == "Due today" && p.due != "Today" { continue }
				text := strings.ToLower(p.name + " " + p.owner + " " + p.decision)
				if strings.Contains(text, strings.ToLower(query)) { current = append(current, p) }
			}
			records.Set(current)
			listRows.Clear()
			for _, p := range current {
				button := ui.Button().Text(p.name + "  ·  " + p.decision).OnClick(func() { applySelection([]string{p.name}) })
				listRows.Child(button)
			}
			count.Text(fmt.Sprintf("%d of %d projects · 9 decisions due today", len(current), len(all)))
			if selected != "" {
				for _, p := range current {
					if p.name == selected {
						applySelection([]string{selected})
						table.Selection(selected)
						return
					}
				}
			}
			table.Selection()
			title.Text("Select a project")
			detail.Text("Choose a project to see its next decision.")
		}
		search := ui.TextInput().ID("filter").Placeholder("Filter projects, teams or decisions").Grow(1).
			OnChange(func(text string) { query = text; filter() })
		scopeField := ui.Select().ID("scope").Options("All decisions", "Due today").Value(scope).
			OnChange(func(value string) { scope = value; filter() })
		details := ui.Column().Padding(12).Gap(12).Align(nv.AlignStretch).Children(title, detail)
		body := ui.Column().Height(0).Grow(1).Align(nv.AlignStretch).Gap(10)
		switch layout {
		case "table":
			body.Children(table, ui.Separator(), details)
		case "queue":
			body.Children(list.Height(0), ui.Separator(), details)
		default:
			body.Child(ui.Row().Height(0).Grow(1).Gap(14).Align(nv.AlignStretch).Children(
				list.Width(0), details.Width(270).Shrink(1),
			))
		}
		filter()
		ui.Window().Title(%TITLE%).Width(%WIDTH%).Height(%HEIGHT%).Child(
			ui.Column().Padding(22).Gap(12).Align(nv.AlignStretch).Children(
				ui.Label().Style(nv.TextStyleTitle).Text("Engineering decisions"),
				count, ui.Row().Gap(8).Children(search, scopeField), ui.Separator(), body,
			),
		)
		return nil
	})
	if err != nil { log.Fatal(err) }
}
`

const fileBrowser = `package main

import (
	"log"
	"strings"

	nv "github.com/ventrion/nativane/bindings/go"
)

func main() {
	err := nv.NewApp("dev.entwurf.FileBrowser").Run(func(ui nv.UI) error {
		folders := map[string][]string{
			"Documents": {"Brief.md", "Project notes.txt", "Agenda.pdf"},
			"Designs": {"Main window.go", "Settings.go", "Preview.png"},
			"Archive": {"Plan 2026.md", "Previous settings.go"},
		}
		folder, query := "Documents", ""
		selection := ui.Label().ID("file-details").Wrap(true).Text("Select a file to see its name.")
		heading := ui.Label().Style(nv.TextStyleHeading).Text(folder)
		files := ui.Column().Gap(8).Align(nv.AlignStretch)
		update := func() {
			heading.Text(folder)
			files.Clear()
			for _, name := range folders[folder] {
				if strings.Contains(strings.ToLower(name), strings.ToLower(query)) {
					files.Child(ui.Button().Text(name).OnClick(func() { selection.Text(folder + " / " + name) }))
				}
			}
		}
		update()
		input := ui.TextInput().ID("filter").Placeholder("Filter files").OnChange(func(text string) { query = text; update() })
		sidebar := ui.Column().Width(152).Gap(8).Children(ui.Label().Style(nv.TextStyleHeading).Text("Folders"))
		for _, name := range []string{"Documents", "Designs", "Archive"} {
			sidebar.Child(ui.Button().Text(name).OnClick(func() {
				folder = name
				selection.Text("Select a file to see its name.")
				update()
			}))
		}
		ui.Window().Title(%TITLE%).Width(%WIDTH%).Height(%HEIGHT%).Child(
			ui.Column().Padding(22).Gap(14).Align(nv.AlignStretch).Children(
				ui.Label().Style(nv.TextStyleTitle).Text("File browser"), ui.Separator(),
				ui.Row().Gap(20).Grow(1).Children(sidebar, ui.Column().Grow(1).Gap(12).Align(nv.AlignStretch).
					Children(heading, input, files, ui.Separator(), selection)),
			),
		)
		return nil
	})
	if err != nil { log.Fatal(err) }
}
`
