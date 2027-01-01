package studio

import (
	"errors"
	"strings"
	"testing"
)

func TestProjectStateSurvivesReopenAndKeepsHistoriesSeparate(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	first := s.State().ActiveProject
	second := NewProject("Separate project")
	if err := s.Update(func(w *Workspace) error {
		p := w.Project(first)
		p.Brief, p.Decisions = "Original brief", "Key decision"
		p.Chat = append(p.Chat, Message{Role: "You", Text: "Retain the original"})
		p.Views[0].Selected = "ready"
		p.Views[0].Revisions = []Revision{{ID: "ready", Status: Ready}, {ID: "interrupted", Status: Building}}
		w.Projects = append(w.Projects, second)
		w.ActiveProject = second.ID
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	state := s.State()
	if state.ActiveProject != second.ID || len(state.Project(second.ID).Chat) != 0 {
		t.Fatal("new project carried history or active project was lost")
	}
	project := state.Project(first)
	view := project.View(project.ActiveView)
	matches, _ := Search(project.Chat, "original", 0, 5)
	if project.Brief != "Original brief" || project.Decisions != "Key decision" || view.Selected != "ready" ||
		view.Revisions[1].Status != Failed || len(matches) != 1 {
		t.Fatalf("reopened project lost state: %+v", project)
	}
	rejected := errors.New("cancel transaction")
	if err := s.Update(func(w *Workspace) error {
		w.Project(first).Chat[0].Text = "Should remain unchanged"
		return rejected
	}); err != rejected || strings.Contains(s.State().Projects[0].Chat[0].Text, "unchanged") {
		t.Fatalf("rollback failed: %v", err)
	}
}
