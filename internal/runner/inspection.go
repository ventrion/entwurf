package runner

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"
)

type Action struct {
	Command string `json:"command" description:"click, set-value, toggle, focus, submit, scroll-to, or node."`
	Target  string `json:"target" description:"Node ID or path from inspect_preview or an earlier exercise."`
	Value   string `json:"value,omitempty" description:"Value for set-value or row key for scroll-to."`
}

type Observation struct {
	Actions string `json:"actions,omitempty"`
	Tree    string `json:"tree,omitempty"`
	Issues  string `json:"issues,omitempty"`
	Log     string `json:"runtime_log,omitempty"`
	Frame   []byte `json:"-"`
}

func (r Runner) Feedback(id, section string) (string, error) {
	file := map[string]string{"tree": "components.txt", "issues": "issues.txt", "log": "runtime.log"}[section]
	if !validID(id) || file == "" {
		return "", fmt.Errorf("choose a valid revision and tree, issues, or log")
	}
	data, err := os.ReadFile(r.artifact(id, file))
	return string(data), err
}

func (r Runner) Exercise(ctx context.Context, id string, size Size, actions []Action) (Observation, error) {
	if !validID(id) || !size.Valid() || len(actions) > 5 {
		return Observation{}, fmt.Errorf("select a valid preview revision and provide up to five actions")
	}
	for _, action := range actions {
		switch action.Command {
		case "click", "set-value", "toggle", "focus", "submit", "scroll-to", "node":
		default:
			return Observation{}, fmt.Errorf("unsupported preview action %q", action.Command)
		}
		if action.Target == "" || strings.HasPrefix(action.Target, "-") ||
			strings.ContainsRune(action.Target+action.Value, 0) || len(action.Target) > 300 || len(action.Value) > 1200 {
			return Observation{}, fmt.Errorf("invalid target or value for preview action %s", action.Command)
		}
	}
	if err := r.checkInspection(ctx); err != nil {
		return Observation{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()
	dir, err := r.stage()
	if err != nil {
		return Observation{}, err
	}
	defer os.RemoveAll(dir)
	screen, err := r.startDisplay(ctx, dir, size, false)
	if err != nil {
		return Observation{}, err
	}
	defer screen.stop()
	process, err := r.startDesign(ctx, r.artifact(id, "design"), screen, actions...)
	if err != nil {
		return Observation{}, err
	}
	defer process.stop()
	result := process.observations(ctx)
	result.Log = process.log.String()
	if result.Tree == "" {
		return result, fmt.Errorf("the Nativane inspector did not produce a widget tree")
	}
	result.Frame, _ = screenshot(ctx, screen.env, process)
	return result, nil
}

const designCommand = "/usr/bin/prlimit --cpu=45 --as=3221225472 --fsize=8388608 --nofile=96 --nproc=128 -- /design"

// Both inspector peers run in the same private namespace. The action arguments
// are passed as positional values and never evaluated as shell code.
const inspectionScript = "\n" + designCommand + ` >&2 &
app=$!
attempt=0
while [ "$attempt" -lt 12 ] && kill -0 "$app" 2>/dev/null; do
	if /inspector --pid "$app" tree >/dev/null 2>&1; then
		printf '\n__entwurf_actions__\n'
		index=0
		while [ "$#" -ge 3 ]; do
			index=$((index + 1))
			printf 'Action %s (%s %s):\n' "$index" "$1" "$2"
			if [ "$1" = set-value ] || { [ "$1" = scroll-to ] && [ -n "$3" ]; }; then
				/inspector --pid "$app" "$1" "$2" -- "$3" 2>&1
			else
				/inspector --pid "$app" "$1" "$2" 2>&1
			fi
			status=$?
			printf 'Exit status: %s\n' "$status"
			shift 3
			if [ "$status" -ne 0 ]; then break; fi
		done
		printf '\n__entwurf_tree__\n'
		/inspector --pid "$app" tree 2>/dev/null
		printf '\n__entwurf_issues__\n'
		/inspector --pid "$app" issues 2>&1
		printf '\n__entwurf_complete__\n'
		break
	fi
	attempt=$((attempt + 1))
	/inspect-sleep 0.1
done
wait "$app"
`

func (p *child) observations(ctx context.Context) Observation {
	if p.tree == nil {
		return Observation{}
	}
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	poll := time.NewTicker(60 * time.Millisecond)
	defer poll.Stop()
	for {
		if text, _, complete := strings.Cut(p.tree.String(), "\n__entwurf_complete__"); complete {
			actions, tree, _ := strings.Cut(text, "\n__entwurf_tree__")
			tree, issues, _ := strings.Cut(tree, "\n__entwurf_issues__")
			actions = strings.TrimPrefix(actions, "__entwurf_actions__")
			return Observation{Actions: strings.TrimSpace(actions), Tree: strings.TrimSpace(tree), Issues: strings.TrimSpace(issues)}
		}
		select {
		case <-ctx.Done():
			return Observation{}
		case <-timer.C:
			return Observation{}
		case <-p.done:
			return Observation{}
		case <-poll.C:
		}
	}
}
