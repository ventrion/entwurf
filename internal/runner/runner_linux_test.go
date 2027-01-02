package runner_test

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ventrion/entwurf/internal/demo"
	"github.com/ventrion/entwurf/internal/runner"
)

func TestIsolatedPreview(t *testing.T) {
	if os.Getenv("ENTWURF_TEST_UI") != "1" {
		t.Skip("set ENTWURF_TEST_UI=1 with the preview SDK and tools installed")
	}
	r := runner.Runner{
		Dir: t.TempDir(), GoRoot: os.Getenv("ENTWURF_GOROOT"), Bindings: os.Getenv("ENTWURF_BINDINGS"),
		NativeLib: os.Getenv("ENTWURF_NATIVE_LIB"), SystemLibs: os.Getenv("ENTWURF_SYSTEM_LIBS"),
		SystemData: os.Getenv("ENTWURF_SYSTEM_DATA"), Inspector: os.Getenv("ENTWURF_INSPECTOR"),
	}
	ctx, cancel := context.WithTimeout(t.Context(), 110*time.Second)
	defer cancel()
	size := runner.Size{Width: 820, Height: 540}
	for _, design := range demo.Designs("engineering dashboard with three alternatives", "Main window", size) {
		id := strings.ReplaceAll(design.Name, " ", "-")
		if outcome := r.Build(ctx, id, design.Source, size, func(status string) { t.Log(status) }); outcome.Preview != runner.Passed {
			t.Fatalf("build and preview: %+v", outcome)
		}
		if png, err := r.Snapshot(id); err != nil || len(png) < 1024 {
			t.Fatalf("snapshot: %d bytes, %v", len(png), err)
		}
	}
	if r.Inspector != "" {
		if tree, err := r.Components("Decision-queue"); err != nil || !strings.Contains(tree, "Engineering decisions") {
			t.Fatalf("native component tree unavailable: %v", err)
		}
	}
	assertIsolation(t, ctx, r, size)

	invalid := "package main\nfunc main(){ missingSymbol() }"
	if result := r.Build(ctx, "failure", invalid, size, func(string) {}); result.Stage != "compiler" || !strings.Contains(result.Diagnostic, "missingSymbol") {
		t.Fatalf("want compiler diagnostic, got %+v", result)
	}
	if _, err := r.Snapshot("Decision-queue"); err != nil {
		t.Fatalf("working revision lost: %v", err)
	}
	doc, err := r.API(ctx, "OpenDialog.OnConfirm")
	if err != nil || !strings.Contains(doc, "func (n OpenDialog) OnConfirm") {
		t.Fatalf("binding API lookup: %q, %v", doc, err)
	}
	missingDisplay := t.TempDir()
	for _, name := range []string{"bwrap", "prlimit", "cc"} {
		path, err := exec.LookPath(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(path, filepath.Join(missingDisplay, name)); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", missingDisplay)
	if health := r.Health(ctx); !health.Build.Available || health.Snapshot.Available || !strings.Contains(health.Snapshot.Detail, "Xvfb") {
		t.Fatalf("wrong health without Xvfb: %+v", health)
	}
	plain := "package main\nfunc main() {}"
	if result := r.Build(ctx, "no-display", plain, size, func(string) {}); result.Build != runner.Passed || result.Preview != runner.Unavailable {
		t.Fatalf("preview gate masked compiler result: %+v", result)
	}
	if result := r.CheckSource(ctx, invalid); result.Build != runner.Failed || result.Preview != runner.Skipped || !strings.Contains(result.Diagnostic, "missingSymbol") {
		t.Fatalf("build-only compiler diagnostic: %+v", result)
	}
}

func assertIsolation(t *testing.T, ctx context.Context, r runner.Runner, size runner.Size) {
	t.Helper()
	t.Setenv("ENTWURF_TEST_SECRET", "fixture")
	marker := filepath.Join(r.Dir, "private.txt")
	if err := os.WriteFile(marker, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	base := demo.Designs("A starter window", "Isolation", size)[0].Source
	base = strings.Replace(base, `"log"`, `"log"; "os"; "net"; "time"`, 1)
	check := fmt.Sprintf(`
		if os.Getenv("ENTWURF_TEST_SECRET") != "" { panic("host credential inherited") }
		if _, err := os.ReadFile(%q); err == nil { panic("host workspace exposed") }
		if conn, err := net.DialTimeout("tcp", %q, 300*time.Millisecond); err == nil {
			conn.Close()
			panic("host network exposed")
		}
	`, marker, listener.Addr().String())
	source := strings.Replace(base, "func main() {", "func main() {"+check, 1)
	if result := r.Build(ctx, "isolation", source, size, func(string) {}); result.Preview != runner.Passed {
		t.Fatalf("isolated preview: %+v", result)
	}
	if r.Inspector != "" {
		result, err := r.Exercise(ctx, "isolation", size, []runner.Action{
			{Command: "set-value", Target: "name", Value: "Engineering team"},
			{Command: "click", Target: "apply"},
		})
		if err != nil || !strings.Contains(result.Tree, "Selected: Engineering team") ||
			strings.Count(result.Actions, "Exit status: 0") != 2 || result.Issues == "" {
			t.Fatalf("widget exercise: %v\n%+v", err, result)
		}
	}
}
