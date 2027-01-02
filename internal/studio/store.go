package studio

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const DemoProfile = "demo"

type Profile struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Provider     string `json:"provider"`
	Model        string `json:"model"`
	Endpoint     string `json:"endpoint,omitempty"`
	KeyEnv       string `json:"keyEnv,omitempty"`
	ContextLimit int    `json:"contextLimit"`
	Vision       bool   `json:"vision,omitempty"`
}

type Workspace struct {
	Version       int       `json:"version"`
	ActiveProject string    `json:"activeProject"`
	Profiles      []Profile `json:"profiles,omitempty"`
	Projects      []Project `json:"projects"`
}

type Project struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Brief      string    `json:"brief,omitempty"`
	Decisions  string    `json:"decisions,omitempty"`
	ProfileID  string    `json:"profileId"`
	ActiveView string    `json:"activeView"`
	Views      []View    `json:"views"`
	Chat       []Message `json:"chat,omitempty"`
}

type Message struct {
	Role string    `json:"role"`
	Text string    `json:"text"`
	View string    `json:"view,omitempty"`
	At   time.Time `json:"at"`
}

type View struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Selected  string     `json:"selected,omitempty"`
	Revisions []Revision `json:"revisions,omitempty"`
}

type Revision struct {
	ID         string    `json:"id"`
	Parent     string    `json:"parent,omitempty"`
	References []string  `json:"references,omitempty"`
	Source     string    `json:"source"`
	Summary    string    `json:"summary"`
	Width      int       `json:"width"`
	Height     int       `json:"height"`
	Status     string    `json:"status"`
	Build      string    `json:"build,omitempty"`
	Preview    string    `json:"preview,omitempty"`
	Stage      string    `json:"stage,omitempty"`
	Diagnostic string    `json:"diagnostic,omitempty"`
	At         time.Time `json:"at"`
}

const (
	Building           = "Building"
	Ready              = "Ready"
	Failed             = "Failed"
	Compiled           = "Compiled"
	BuildUnavailable   = "Build unavailable"
	PreviewUnavailable = "Preview unavailable"
	PreviewFailed      = "Preview failed"
)

func (r Revision) HasBuild() bool {
	return r.Build == "passed" || r.Status == Ready
}

func NewID() string { return strings.ToLower(rand.Text()) }

func NewProject(name string) Project {
	view := View{ID: NewID(), Name: "Main window"}
	return Project{
		ID: NewID(), Name: name, ProfileID: DemoProfile, ActiveView: view.ID,
		Views: []View{view},
	}
}

func (w *Workspace) Project(id string) *Project {
	for i := range w.Projects {
		if w.Projects[i].ID == id {
			return &w.Projects[i]
		}
	}
	return nil
}

func (w Workspace) Profile(id string) Profile {
	for _, p := range w.Profiles {
		if p.ID == id {
			return p
		}
	}
	return Profile{ID: DemoProfile, Name: "Offline demo", Provider: DemoProfile, ContextLimit: 32768}
}

func (p *Project) View(id string) *View {
	for i := range p.Views {
		if p.Views[i].ID == id {
			return &p.Views[i]
		}
	}
	return nil
}

func (p *Project) Revision(id string) *Revision {
	if id == "" {
		return nil
	}
	for i := range p.Views {
		if revision := p.Views[i].Revision(id); revision != nil {
			return revision
		}
	}
	return nil
}

func (v *View) Revision(id string) *Revision {
	for i := range v.Revisions {
		if v.Revisions[i].ID == id {
			return &v.Revisions[i]
		}
	}
	return nil
}

func (w Workspace) clone() Workspace {
	w.Profiles = slices.Clone(w.Profiles)
	w.Projects = slices.Clone(w.Projects)
	for i := range w.Projects {
		p := &w.Projects[i]
		p.Chat = slices.Clone(p.Chat)
		p.Views = slices.Clone(p.Views)
		for j := range p.Views {
			p.Views[j].Revisions = slices.Clone(p.Views[j].Revisions)
		}
	}
	return w
}

type Store struct {
	dir   string
	state Workspace
}

func Open(dir string) (*Store, error) {
	s := &Store{dir: dir}
	data, err := os.ReadFile(filepath.Join(dir, "workspace.json"))
	if errors.Is(err, os.ErrNotExist) {
		p := NewProject("Untitled project")
		s.state = Workspace{Version: 1, ActiveProject: p.ID, Projects: []Project{p}}
		return s, s.save(s.state)
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &s.state); err != nil {
		return nil, fmt.Errorf("read workspace: %w", err)
	}
	if s.state.Version != 1 {
		return nil, fmt.Errorf("unsupported workspace version %d", s.state.Version)
	}
	active := s.state.Project(s.state.ActiveProject)
	if active == nil || active.View(active.ActiveView) == nil {
		return nil, errors.New("workspace has no active project or view")
	}
	clean := s.state.clone()
	recovered := false
	for i := range clean.Projects {
		for j := range clean.Projects[i].Views {
			for k := range clean.Projects[i].Views[j].Revisions {
				r := &clean.Projects[i].Views[j].Revisions[k]
				if r.Status == Building {
					r.Status = Failed
					r.Diagnostic = "Entwurf closed before the build finished."
					recovered = true
				}
				if r.Status == Failed && r.Diagnostic == "isolated live previews are available on Linux" {
					r.Status, r.Build, r.Preview, r.Stage = PreviewUnavailable, "unknown", "unavailable", "preview setup"
					r.Diagnostic = "An earlier Entwurf version stopped before compilation. Build status is unknown. Use Edit Go to check the source again."
					recovered = true
				}
			}
		}
	}
	if recovered {
		if err := s.save(clean); err != nil {
			return nil, err
		}
		s.state = clean
	}
	return s, nil
}

// State returns a read-only snapshot. Transactions copy before publishing changes.
func (s *Store) State() Workspace { return s.state }

func (s *Store) Dir() string { return s.dir }

func (s *Store) Update(change func(*Workspace) error) error {
	next := s.state.clone()
	if err := change(&next); err != nil {
		return err
	}
	if err := s.save(next); err != nil {
		return err
	}
	s.state = next
	return nil
}

func (s *Store) save(state Workspace) error {
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(s.dir, ".workspace-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.Write(data)
	if writeErr == nil {
		writeErr = f.Sync()
	}
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(s.dir, "workspace.json"))
}
