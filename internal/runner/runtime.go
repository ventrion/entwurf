package runner

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	Passed      = "passed"
	Failed      = "failed"
	Unavailable = "unavailable"
	Skipped     = "skipped"
)

type Report struct {
	Build      string `json:"build"`
	Preview    string `json:"preview"`
	Stage      string `json:"stage"`
	Diagnostic string `json:"diagnostic,omitempty"`
}

func failure(stage string, err error) Report {
	state := Failed
	if stage == "setup" {
		state = Unavailable
	}
	return Report{Build: state, Preview: Skipped, Stage: stage, Diagnostic: err.Error()}
}

func (r Report) withPreview(state, stage string, err error) Report {
	r.Preview, r.Stage = state, stage
	if err != nil {
		r.Diagnostic = err.Error()
	}
	return r
}

type Capability struct {
	Available bool   `json:"available"`
	Detail    string `json:"detail"`
}

type Health struct {
	Platform   string     `json:"platform"`
	Bindings   string     `json:"expected_bindings"`
	Build      Capability `json:"build"`
	Snapshot   Capability `json:"snapshot"`
	Live       Capability `json:"live"`
	Inspection Capability `json:"inspection"`
}

func (r Runner) Health(ctx context.Context) Health {
	h := Health{Platform: runtime.GOOS + "/" + runtime.GOARCH, Bindings: BindingVersion}
	h.Build = capability(r.checkBuild(), "Go compiler, local Nativane bindings and native library found")
	previewErr := r.checkPreview(ctx)
	h.Snapshot = capability(previewErr, "isolated Xvfb snapshot available")
	h.Live = capability(r.checkLive(ctx), "isolated Xephyr window available")
	h.Inspection = capability(r.checkInspection(ctx), "Nativane component inspection and widget actions available")
	if h.Snapshot.Available {
		if err := r.checkGTK(ctx); err != nil {
			h.Snapshot, h.Live, h.Inspection = capability(err, ""), capability(err, ""), capability(err, "")
		}
	}
	if h.Snapshot.Available {
		probe, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		dir, err := r.stage()
		if err == nil {
			defer os.RemoveAll(dir)
			var screen *display
			screen, err = r.startDisplay(probe, dir, Size{Width: 320, Height: 240}, false)
			if err == nil {
				screen.stop()
			}
		}
		if err != nil {
			h.Snapshot = capability(err, "")
			h.Inspection = capability(err, "")
		}
	}
	return h
}

func capability(err error, ready string) Capability {
	if err != nil {
		return Capability{Detail: err.Error()}
	}
	return Capability{Available: true, Detail: ready}
}

func binaryName() string {
	if runtime.GOOS == "windows" {
		return "design.exe"
	}
	return "design"
}

func (r Runner) goBinary() string {
	name := "go"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(r.GoRoot, "bin", name)
}

func (r Runner) checkBindings() error {
	if r.Bindings == "" || !filepath.IsAbs(r.Bindings) {
		return fmt.Errorf("set ENTWURF_BINDINGS to the local Nativane %s Go module directory", BindingVersion)
	}
	data, err := os.ReadFile(filepath.Join(r.Bindings, "go.mod"))
	if err != nil {
		return fmt.Errorf("local Nativane %s Go module: %w", BindingVersion, err)
	}
	if !strings.HasPrefix(string(data), "module "+binding+"\n") && !strings.HasPrefix(string(data), "module "+binding+"\r\n") {
		return fmt.Errorf("ENTWURF_BINDINGS must point to the %s module", binding)
	}
	return nil
}

func (r Runner) checkBuild() error {
	if !filepath.IsAbs(r.GoRoot) {
		return fmt.Errorf("set ENTWURF_GOROOT to the Go 1.27 or newer toolchain directory")
	}
	if _, err := os.Stat(r.goBinary()); err != nil {
		return fmt.Errorf("Go compiler: %w", err)
	}
	if err := r.checkBindings(); err != nil {
		return err
	}
	if err := r.checkNativeLibrary(); err != nil {
		return err
	}
	if _, err := exec.LookPath(compilerName()); err != nil {
		return fmt.Errorf("C compiler for the Nativane Go binding: %w", err)
	}
	return nil
}

func (r Runner) checkNativeLibrary() error {
	if !filepath.IsAbs(r.NativeLib) {
		return fmt.Errorf("set ENTWURF_NATIVE_LIB to the absolute path of the platform's Nativane library")
	}
	if _, err := os.Stat(r.NativeLib); err != nil {
		return fmt.Errorf("Nativane native library: %w", err)
	}
	return nil
}

func compilerName() string {
	if runtime.GOOS == "windows" {
		return "gcc"
	}
	return "cc"
}

func (r Runner) checkPreview(ctx context.Context) error {
	if runtime.GOOS != "linux" {
		return fmt.Errorf("isolated native preview requires Linux; this Entwurf is running on %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	if err := r.checkNativeLibrary(); err != nil {
		return err
	}
	if err := requireTools("isolated snapshot", "bwrap", "prlimit", "Xvfb", "xdotool", "import"); err != nil {
		return err
	}
	return r.checkSandbox(ctx)
}

func (r Runner) checkSandbox(ctx context.Context) error {
	if err := requireTools("Linux sandbox", "bwrap", "prlimit"); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	args := append(r.sandbox(false), "--ro-bind", "/usr/bin/true", "/usr/bin/true", "--", "/usr/bin/true")
	cmd := exec.CommandContext(ctx, "bwrap", args...)
	cmd.Env = displayEnvironment()
	output := &tail{limit: 1000}
	cmd.Stderr = output
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("Linux namespace isolation: %w %s", err, output.String())
	}
	return nil
}

func (r Runner) checkGTK(ctx context.Context) error {
	ldd, err := exec.LookPath("ldd")
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, ldd, r.NativeLib)
	cmd.Env = displayEnvironment()
	if r.SystemLibs != "" {
		cmd.Env = append(cmd.Env, "LD_LIBRARY_PATH="+r.SystemLibs)
	}
	output := &tail{limit: 6000}
	cmd.Stdout, cmd.Stderr = output, output
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("Nativane GTK library dependency check: %w %s", err, output.String())
	}
	for line := range strings.SplitSeq(output.String(), "\n") {
		if strings.Contains(line, "=> not found") {
			return fmt.Errorf("Nativane GTK library dependency missing: %s", strings.TrimSpace(line))
		}
	}
	return nil
}

func (r Runner) checkLive(ctx context.Context) error {
	if err := r.checkPreview(ctx); err != nil {
		return err
	}
	if err := requireTools("live preview", "Xephyr"); err != nil {
		return err
	}
	if os.Getenv("DISPLAY") == "" {
		return fmt.Errorf("live preview requires a host X11 or XWayland DISPLAY")
	}
	probe, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(probe, "xdotool", "getdisplaygeometry")
	cmd.Env = displayEnvironment()
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("cannot access host X11 display %s: %w", os.Getenv("DISPLAY"), err)
	}
	return nil
}

func (r Runner) checkInspection(ctx context.Context) error {
	if err := r.checkPreview(ctx); err != nil {
		return err
	}
	return r.inspectorInstalled()
}

func (r Runner) inspectorInstalled() error {
	if !filepath.IsAbs(r.Inspector) {
		return fmt.Errorf("set ENTWURF_INSPECTOR to the absolute path of the Nativane CLI")
	}
	if _, err := exec.LookPath(r.Inspector); err != nil {
		return fmt.Errorf("Nativane inspector: %w", err)
	}
	return requireTools("Nativane inspection", "sh", "sleep")
}

func requireTools(feature string, names ...string) error {
	var missing []string
	for _, name := range names {
		if _, err := exec.LookPath(name); err != nil {
			missing = append(missing, name)
		}
	}
	if len(missing) != 0 {
		return fmt.Errorf("%s requires %s on PATH", feature, strings.Join(missing, ", "))
	}
	return nil
}
