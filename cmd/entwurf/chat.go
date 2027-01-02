package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ventrion/entwurf/internal/assistant"
	"github.com/ventrion/entwurf/internal/runner"
	"github.com/ventrion/entwurf/internal/studio"
	nv "github.com/ventrion/nativane/bindings/go"
)

const chatPage = 30

func (a *desktop) fillPrompt(text string) {
	p, _ := a.active()
	a.drafts[p.ID] = text
	a.composer.Value(text)
	a.renderActivity()
	a.composer.Focus()
}

func (a *desktop) renderChat(scroll bool) {
	p, _ := a.active()
	a.log.Clear()
	n := max(chatPage, a.showing[p.ID])
	if len(p.Chat) == 0 {
		a.log.Children(a.heading("Project conversation"),
			a.text("Describe a design or ask for alternatives. This project’s conversation is saved as you work."),
		)
	}
	if len(p.Chat) > n {
		a.log.Child(a.ui.Button().ID("earlier-messages").Text("Load earlier messages").OnClick(func() {
			a.showing[p.ID] = n + chatPage
			a.renderChat(false)
		}))
	}
	for i, m := range p.Chat[max(0, len(p.Chat)-n):] {
		label := m.Role
		if m.View != "" {
			label += " · " + m.View
		}
		a.log.Child(a.ui.Column().Gap(4).Align(nv.AlignStretch).Children(
			a.heading(label).Wrap(true),
			a.text(m.Text).ID(fmt.Sprintf("chat-message-%d", max(0, len(p.Chat)-n)+i+1)),
		))
	}
	a.renderActivity()
	if scroll {
		a.chatTail.ScrollIntoView()
	}
}

func targetDescription(v *studio.View) string {
	for i, r := range v.Revisions {
		if r.ID == v.Selected {
			return fmt.Sprintf("%s · r%d", v.Name, i+1)
		}
	}
	return v.Name
}

func (a *desktop) renderActivity() {
	p, v := a.active()
	a.target.Text("Target · " + targetDescription(v))
	job := a.work[p.ID]
	a.send.Enabled(job == nil && strings.TrimSpace(a.drafts[p.ID]) != "")
	a.stop.Visible(job != nil)
	a.profiles.Enabled(job == nil)
	if job == nil {
		a.stream.Visible(false)
		a.activity.Visible(false)
		return
	}
	a.stream.Text(job.text).Visible(job.text != "")
	a.activity.Text(job.status + " · " + job.target).Visible(job.status != "")
}

func (a *desktop) sendPrompt() {
	p, v := a.active()
	if a.work[p.ID] != nil {
		return
	}
	prompt := strings.TrimSpace(a.drafts[p.ID])
	if prompt == "" {
		return
	}
	if len(prompt) > 4000 {
		a.notice("Keep each message under 4,000 bytes.")
		return
	}
	project, target := p.ID, v.ID
	if !a.change(func(w *studio.Workspace) error {
		p := w.Project(project)
		if p.Brief == "" {
			p.Brief = prompt
		}
		p.Chat = append(p.Chat, studio.Message{Role: "You", Text: prompt, View: v.Name, At: time.Now()})
		return nil
	}) {
		return
	}
	state := a.store.State()
	profile := state.Profile(p.ProfileID)
	pinned := *state.Project(project)
	// The message being sent is separate from the archived turns.
	pinned.Chat = pinned.Chat[:len(pinned.Chat)-1]
	s := assistant.Session{Project: pinned, View: *v, Profile: profile,
		Snapshot: a.runner.Snapshot, Components: a.runner.Components, Runtime: &a.runner}
	ctx, cancel := context.WithTimeout(a.ctx, 6*time.Minute)
	job := &work{cancel: cancel, status: "Agent is working…", target: targetDescription(v)}
	a.work[project] = job
	s.Progress = func(status string) {
		a.updateJob(project, job, func() { job.status = status })
	}
	a.notice("")
	a.drafts[project] = ""
	a.showing[project] = chatPage
	a.composer.Value("")
	a.renderChat(true)

	base := v.Selected
	s.Publish = func(ctx context.Context, design assistant.Publish) (assistant.BuildResult, error) {
		result, err := a.publish(ctx, project, target, base, job, design)
		if err == nil && result.View == v.Name && result.Build == runner.Passed {
			base = result.Revision
		}
		return result, err
	}
	knownNotes := pinned.Decisions
	s.Decide = func(ctx context.Context, notes string) error {
		newNotes := strings.TrimSpace(notes)
		err := onUI(ctx, a.ui, func() error {
			return a.store.Update(func(w *studio.Workspace) error {
				project := w.Project(project)
				if project.Decisions != knownNotes {
					return errors.New("project notes changed while this request was running; the original update was preserved")
				}
				project.Decisions = newNotes
				return nil
			})
		})
		if err == nil {
			knownNotes = newNotes
		}
		return err
	}
	a.workers.Add(1)
	go func() {
		defer a.workers.Done()
		defer cancel()
		answer, err := assistant.Run(ctx, s, prompt, func(text string) {
			a.updateJob(project, job, func() { job.text = text })
		})
		a.ui.Post(func() { a.finishJob(project, v.Name, job, answer, err) })
	}()
}

func (a *desktop) updateJob(project string, job *work, update func()) {
	a.ui.Post(func() {
		if a.work[project] != job {
			return
		}
		update()
		if a.store.State().ActiveProject == project {
			a.renderActivity()
			a.chatTail.ScrollIntoView()
		}
	})
}

func (a *desktop) finishJob(project, name string, job *work, text string, err error) {
	if a.work[project] != job {
		return
	}
	delete(a.work, project)
	_ = a.change(func(state *studio.Workspace) error {
		p := state.Project(project)
		if p == nil {
			return nil
		}
		if text != "" {
			p.Chat = append(p.Chat, studio.Message{Role: "Agent", Text: text, View: name, At: time.Now()})
		}
		if err != nil {
			message := studio.Clip(err.Error(), 2000)
			if errors.Is(err, context.Canceled) {
				message = "Stopped."
			}
			p.Chat = append(p.Chat, studio.Message{Role: "Status", Text: message, View: name, At: time.Now()})
		}
		return nil
	})
	if a.store.State().ActiveProject == project {
		a.renderChat(true)
	}
}

type pending struct {
	view        string
	stateBefore string
	follow      bool
	rev         studio.Revision
}

func (a *desktop) publish(ctx context.Context, project, target, base string, job *work, in assistant.Publish) (assistant.BuildResult, error) {
	var build pending
	if len(in.Source) > runner.MaxSource || strings.TrimSpace(in.Source) == "" {
		return assistant.BuildResult{}, fmt.Errorf("provide one Go source file of up to %d bytes", runner.MaxSource)
	}
	err := onUI(ctx, a.ui, func() error {
		err := a.store.Update(func(state *studio.Workspace) error {
			p := state.Project(project)
			if p == nil || p.View(target) == nil {
				return errors.New("the target view was removed")
			}
			v := p.View(target)
			vname := strings.TrimSpace(in.View)
			if len(vname) > 64 {
				return errors.New("view names are limited to 64 bytes")
			}
			if vname != "" && vname != v.Name {
				v = nil
				for i := range p.Views {
					if strings.EqualFold(p.Views[i].Name, vname) {
						v = &p.Views[i]
					}
				}
				if v == nil {
					p.Views = append(p.Views, studio.View{ID: studio.NewID(), Name: vname})
					v = &p.Views[len(p.Views)-1]
				}
			}
			parent := in.Parent
			if parent == "" {
				parent = v.Selected
				if v.ID == target {
					parent = base
				}
			}
			if parent != "" && p.Revision(parent) == nil {
				return errors.New("the parent revision is outside the current project")
			}
			if len(in.References) > 8 {
				return errors.New("use up to eight reference revisions")
			}
			for _, ref := range in.References {
				if ref == "" || p.Revision(ref) == nil {
					return fmt.Errorf("unknown reference revision %q", ref)
				}
			}
			width, height := in.Width, in.Height
			if previous := p.Revision(parent); previous != nil {
				if width == 0 {
					width = previous.Width
				}
				if height == 0 {
					height = previous.Height
				}
			}
			if width == 0 {
				width = assistant.DefaultWidth
			}
			if height == 0 {
				height = assistant.DefaultHeight
			}
			if !(runner.Size{Width: width, Height: height}).Valid() {
				return errors.New("preview size must be within 320×240 and 1600×1050")
			}
			rev := studio.Revision{
				ID: studio.NewID(), Parent: parent, References: in.References,
				Source: in.Source, Summary: studio.Clip(strings.TrimSpace(in.Summary), 360),
				Width: width, Height: height, Status: studio.Building, At: time.Now(),
			}
			if rev.Summary == "" {
				rev.Summary = "Updated Go source."
			}
			build = pending{v.ID, v.Selected, v.ID != target || v.Selected == base, rev}
			v.Revisions = append(v.Revisions, rev)
			return nil
		})
		if err == nil && a.store.State().ActiveProject == project {
			a.renderDesign()
		}
		return err
	})
	if err != nil {
		return assistant.BuildResult{}, err
	}
	rev := build.rev
	report := runner.Report{}
	if in.BuildOnly {
		report = a.runner.CheckSource(ctx, rev.Source)
	} else {
		report = a.runner.Build(ctx, rev.ID, rev.Source, runner.Size{Width: rev.Width, Height: rev.Height}, func(status string) {
			a.updateJob(project, job, func() { job.status = status })
		})
	}
	status := revisionStatus(report)
	report.Diagnostic = studio.Clip(report.Diagnostic, 7000)
	result := assistant.BuildResult{Revision: rev.ID, Status: status, Report: report, Width: rev.Width, Height: rev.Height}
	err = onUI(a.ctx, a.ui, func() error {
		err := a.store.Update(func(state *studio.Workspace) error {
			p := state.Project(project)
			v := p.View(build.view)
			result.View = v.Name
			r := v.Revision(rev.ID)
			r.Status, r.Diagnostic = status, report.Diagnostic
			r.Build, r.Preview, r.Stage = report.Build, report.Preview, report.Stage
			if r.HasBuild() {
				selected := v.Revision(v.Selected)
				if build.follow && v.Selected == build.stateBefore &&
					(status == studio.Ready || selected == nil || selected.Status != studio.Ready) {
					v.Selected = rev.ID
				}
				if p.ActiveView == target && v.ID != target && p.View(target).Selected == "" {
					p.ActiveView = v.ID
				}
			}
			line := fmt.Sprintf("r%d · %s", len(v.Revisions), rev.Summary)
			if report.Diagnostic != "" {
				line += "\n" + studio.Clip(report.Diagnostic, 550)
			}
			p.Chat = append(p.Chat, studio.Message{Role: status, Text: line, View: v.Name, At: time.Now()})
			return nil
		})
		job.status = "Agent is working…"
		if err == nil && a.store.State().ActiveProject == project {
			a.renderDesign()
			a.renderChat(true)
		}
		return err
	})
	return result, err
}

func revisionStatus(report runner.Report) string {
	switch {
	case report.Build == runner.Unavailable:
		return studio.BuildUnavailable
	case report.Build == runner.Failed:
		return studio.Failed
	case report.Preview == runner.Unavailable:
		return studio.PreviewUnavailable
	case report.Preview == runner.Failed:
		return studio.PreviewFailed
	case report.Preview == runner.Passed:
		return studio.Ready
	default:
		return studio.Compiled
	}
}

// onUI serializes mutations with user actions and gives the agent a result only
// after the corresponding workspace change is durable.
func onUI(ctx context.Context, ui nv.UI, call func() error) error {
	out := make(chan error, 1)
	var claimed atomic.Bool
	if !ui.Post(func() {
		if !claimed.CompareAndSwap(false, true) {
			return
		}
		if err := ctx.Err(); err != nil {
			out <- err
			return
		}
		out <- call()
	}) {
		return context.Canceled
	}
	select {
	case err := <-out:
		return err
	case <-ctx.Done():
		if claimed.CompareAndSwap(false, true) {
			return ctx.Err()
		}
		return <-out
	}
}
