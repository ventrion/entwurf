package runner

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"image"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	BindingVersion = "v0.2.0"
	binding        = "github.com/ventrion/nativane/bindings/go"
	MaxSource      = 48_000
)

type Runner struct {
	Dir        string
	GoRoot     string
	Bindings   string
	NativeLib  string
	SystemLibs string
	SystemData string
	Inspector  string
}

type Size struct {
	Width, Height int
}

func (s Size) Valid() bool {
	return s.Width >= 320 && s.Width <= 1600 && s.Height >= 240 && s.Height <= 1050
}

func (r Runner) Check() error {
	if runtime.GOOS != "linux" {
		return errors.New("isolated live previews are available on Linux")
	}
	for _, name := range []string{"bwrap", "prlimit", "Xvfb", "xdotool", "import"} {
		if _, err := exec.LookPath(name); err != nil {
			return fmt.Errorf("preview requires %s: %w", name, err)
		}
	}
	for _, path := range []string{filepath.Join(r.GoRoot, "bin/go"), filepath.Join(r.Bindings, "go.mod"), r.NativeLib} {
		if !filepath.IsAbs(path) {
			return errors.New("set ENTWURF_GOROOT, ENTWURF_BINDINGS and ENTWURF_NATIVE_LIB with make run")
		}
		if _, err := os.Stat(path); err != nil {
			return err
		}
	}
	return nil
}

func (r Runner) artifact(id, file string) string {
	return filepath.Join(r.Dir, "revisions", id, file)
}

func validID(id string) bool {
	return id != "" && id != "." && id != ".." && filepath.Base(id) == id
}

func (r Runner) Snapshot(id string) ([]byte, error) {
	if !validID(id) {
		return nil, errors.New("invalid revision ID")
	}
	return os.ReadFile(r.artifact(id, "preview.png"))
}

func (r Runner) Components(id string) (string, error) {
	if !validID(id) {
		return "", errors.New("invalid revision ID")
	}
	data, err := os.ReadFile(r.artifact(id, "components.txt"))
	return string(data), err
}

func validateSource(source string) error {
	if len(source) == 0 || len(source) > MaxSource {
		return fmt.Errorf("the Go source must contain 1–%d bytes", MaxSource)
	}
	file, err := parser.ParseFile(token.NewFileSet(), "main.go", source, parser.ImportsOnly)
	if err != nil {
		return err
	}
	if file.Name.Name != "main" {
		return errors.New("the design must declare package main")
	}
	for _, imported := range file.Imports {
		name, _ := strconv.Unquote(imported.Path.Value)
		if name == "C" {
			return errors.New("import C is unavailable in generated designs")
		}
	}
	return nil
}

func (r Runner) Build(ctx context.Context, id, source string, size Size, progress func(string)) error {
	if !validID(id) {
		return errors.New("invalid revision ID")
	}
	if err := validateSource(source); err != nil {
		return err
	}
	if !size.Valid() {
		return errors.New("preview size must be within 320×240 and 1600×1050")
	}
	if err := r.Check(); err != nil {
		return err
	}

	compile, cancelCompile := context.WithTimeout(ctx, 90*time.Second)
	defer cancelCompile()
	staging, err := os.MkdirTemp(r.Dir, "build-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	cache := filepath.Join(r.Dir, "build-cache")
	if err := os.MkdirAll(cache, 0700); err != nil {
		return err
	}
	module := exportModule + "\nreplace " + binding + " => /bindings\n"
	if err := os.WriteFile(filepath.Join(staging, "go.mod"), []byte(module), 0600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(staging, "main.go"), []byte(source), 0600); err != nil {
		return err
	}

	progress("Building Go source…")
	args := r.sandbox(true)
	linker := "-L/native"
	if r.SystemLibs != "" {
		args = append(args, "--ro-bind", r.SystemLibs, "/extra-lib")
		linker += " -Wl,-rpath-link,/extra-lib"
	}
	args = append(args,
		"--ro-bind", r.GoRoot, "/go", "--ro-bind", r.Bindings, "/bindings",
		"--ro-bind", r.NativeLib, "/native/libnativane_ffi.so",
		"--bind", staging, "/work", "--bind", cache, "/cache", "--chdir", "/work",
		"--setenv", "PATH", "/go/bin:/usr/bin:/bin",
		"--setenv", "GOROOT", "/go", "--setenv", "GOCACHE", "/cache",
		"--setenv", "GOENV", "off", "--setenv", "GOTOOLCHAIN", "local",
		"--setenv", "GOWORK", "off", "--setenv", "GOPROXY", "off",
		"--setenv", "CGO_ENABLED", "1",
		"--setenv", "CGO_LDFLAGS", linker,
		"--", "/usr/bin/prlimit", "--cpu=85", "--fsize=67108864", "--nofile=256",
		"--", "/go/bin/go", "build", "-buildvcs=false", "-trimpath", "-p=2", "-o", "design", ".")
	diagnostic := &tail{limit: 9000}
	cmd := exec.CommandContext(compile, "bwrap", args...)
	cmd.Env = displayEnvironment()
	cmd.Stdout, cmd.Stderr = diagnostic, diagnostic
	if err := cmd.Run(); err != nil {
		if compile.Err() != nil {
			return fmt.Errorf("build: %w", compile.Err())
		}
		return fmt.Errorf("build: %w\n%s", err, diagnostic.String())
	}
	cancelCompile()

	progress("Capturing native preview…")
	preview, cancelPreview := context.WithTimeout(ctx, 15*time.Second)
	defer cancelPreview()
	screen, err := r.startDisplay(preview, staging, size, false)
	if err != nil {
		return err
	}
	defer screen.stop()
	process, err := r.startDesign(preview, filepath.Join(staging, "design"), screen)
	if err != nil {
		return err
	}
	defer process.stop()

	frame, err := screenshot(preview, screen.env, process)
	if err != nil {
		return err
	}
	out := filepath.Dir(r.artifact(id, "design"))
	if err := os.MkdirAll(out, 0700); err != nil {
		return err
	}
	if err := os.WriteFile(r.artifact(id, "preview.png"), frame, 0600); err != nil {
		return err
	}
	if tree := process.components(preview); tree != "" {
		_ = os.WriteFile(r.artifact(id, "components.txt"), []byte(tree), 0600)
	}
	return os.Rename(filepath.Join(staging, "design"), r.artifact(id, "design"))
}

// Live opens the revision in a nested X server whose only client is the preview.
// Closing its outer window tears down the sandbox and the nested display.
func (r Runner) Live(ctx context.Context, id string, size Size, started func()) error {
	if !validID(id) || !size.Valid() {
		return errors.New("invalid revision ID or preview dimensions")
	}
	if _, err := exec.LookPath("Xephyr"); err != nil {
		return errors.New("install Xephyr to interact with a preview")
	}
	dir, err := os.MkdirTemp(r.Dir, "live-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	screen, err := r.startDisplay(ctx, dir, size, true)
	if err != nil {
		return err
	}
	defer screen.stop()
	var wm *child
	if _, err := exec.LookPath("openbox"); err == nil {
		cmd := exec.CommandContext(ctx, "openbox", "--sm-disable")
		cmd.Env = screen.env
		wm, _ = start(cmd)
		if wm != nil {
			defer wm.stop()
		}
	}
	app, err := r.startDesign(ctx, r.artifact(id, "design"), screen)
	if err != nil {
		return err
	}
	defer app.stop()
	ready, cancel := context.WithTimeout(ctx, 10*time.Second)
	_, err = screenshot(ready, screen.env, app)
	cancel()
	if err != nil {
		return endedPreview(screen, app, err)
	}
	started()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-screen.done:
		return nil
	case <-app.done:
		return endedPreview(screen, app, app.err)
	}
}

func endedPreview(screen *display, app *child, failure error) error {
	if failure == nil {
		return nil
	}
	timer := time.NewTimer(300 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-screen.done:
		return nil
	case <-timer.C:
	}
	select {
	case <-app.done:
		if app.err == nil {
			return nil
		}
	default:
	}
	return fmt.Errorf("live preview: %w\n%s", failure, app.log.String())
}

func (r Runner) sandbox(build bool) []string {
	args := []string{
		"--unshare-all", "--unshare-user", "--unshare-net", "--unshare-pid", "--disable-userns",
		"--die-with-parent", "--new-session", "--cap-drop", "ALL",
		"--clearenv", "--proc", "/proc", "--dev", "/dev", "--tmpfs", "/tmp",
		"--dir", "/home/preview", "--setenv", "HOME", "/home/preview",
		"--setenv", "LANG", "C.UTF-8", "--setenv", "GOMAXPROCS", "2",
		"--setenv", "TMPDIR", "/tmp", "--hostname", "entwurf-preview",
	}
	if build {
		args = append(args, "--ro-bind", "/usr", "/usr")
	} else {
		args = append(args, "--ro-bind", "/usr/lib", "/usr/lib", "--ro-bind", "/usr/share", "/usr/share",
			"--ro-bind-try", "/usr/lib64", "/usr/lib64",
			"--ro-bind", "/usr/bin/prlimit", "/usr/bin/prlimit")
	}
	for _, path := range []string{"/lib", "/lib64", "/bin"} {
		if link, err := os.Readlink(path); err == nil {
			args = append(args, "--symlink", link, path)
		} else if build || path != "/bin" {
			args = append(args, "--ro-bind-try", path, path)
		}
	}
	return append(args, "--ro-bind-try", "/etc/alternatives", "/etc/alternatives",
		"--ro-bind-try", "/etc/ld.so.cache", "/etc/ld.so.cache",
		"--ro-bind-try", "/etc/fonts", "/etc/fonts")
}

type display struct {
	*child
	env     []string
	number  string
	auth    string
	inspect bool
}

func (r Runner) startDisplay(ctx context.Context, dir string, size Size, visible bool) (*display, error) {
	auth := filepath.Join(dir, "Xauthority")
	cookie := make([]byte, 16)
	if _, err := rand.Read(cookie); err != nil {
		return nil, err
	}
	if err := writeCookie(auth, "", cookie); err != nil {
		return nil, err
	}
	read, write, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer read.Close()
	defer write.Close()

	dimensions := fmt.Sprintf("%dx%d", size.Width, size.Height)
	name := "Xvfb"
	args := []string{"-screen", "0", dimensions + "x24"}
	if visible {
		name = "Xephyr"
		args = []string{"-screen", dimensions, "-resizeable", "-title", "Entwurf live preview"}
	}
	args = append(args, "-displayfd", "3", "-auth", auth, "-nolisten", "tcp", "-extension", "MIT-SHM")
	serverArgs := append([]string{"--as=1073741824", "--", name}, args...)
	cmd := exec.CommandContext(ctx, "prlimit", serverArgs...)
	cmd.ExtraFiles = []*os.File{write}
	cmd.Env = displayEnvironment()
	server, err := start(cmd)
	if err != nil {
		return nil, err
	}
	write.Close()
	_ = read.SetReadDeadline(time.Now().Add(6 * time.Second))
	line, err := bufio.NewReader(read).ReadString('\n')
	if err != nil {
		server.stop()
		return nil, fmt.Errorf("start %s: %w\n%s", name, err, server.log.String())
	}
	number := strings.TrimSpace(line)
	if _, err := strconv.ParseUint(number, 10, 16); err != nil {
		server.stop()
		return nil, fmt.Errorf("invalid X display %q", number)
	}
	if err := writeCookie(auth, number, cookie); err != nil {
		server.stop()
		return nil, err
	}
	env := append(displayEnvironment(), "DISPLAY=:"+number, "XAUTHORITY="+auth, "HOME="+dir, "XDG_CONFIG_HOME="+dir)
	return &display{child: server, env: env, number: number, auth: auth,
		inspect: filepath.IsAbs(r.Inspector) && !visible}, nil
}

// FamilyWild lets the same credential match from the sandbox hostname.
func writeCookie(path, number string, cookie []byte) error {
	record := binary.BigEndian.AppendUint16(nil, 65535)
	for _, field := range [][]byte{nil, []byte(number), []byte("MIT-MAGIC-COOKIE-1"), cookie} {
		record = binary.BigEndian.AppendUint16(record, uint16(len(field)))
		record = append(record, field...)
	}
	return os.WriteFile(path, record, 0600)
}

func displayEnvironment() []string {
	var env []string
	for _, name := range []string{"PATH", "LD_LIBRARY_PATH", "DISPLAY", "XAUTHORITY", "XDG_DATA_DIRS", "LANG"} {
		if value, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+value)
		}
	}
	return env
}

func (r Runner) startDesign(ctx context.Context, binary string, screen *display) (*child, error) {
	socket := "/tmp/.X11-unix/X" + screen.number
	args := append(r.sandbox(false),
		"--ro-bind", binary, "/design",
		"--ro-bind", r.NativeLib, "/native/libnativane_ffi.so",
		"--ro-bind", screen.auth, "/auth",
		"--ro-bind", socket, socket,
		"--setenv", "DISPLAY", ":"+screen.number,
		"--setenv", "XAUTHORITY", "/auth",
		"--setenv", "GDK_BACKEND", "x11",
		"--setenv", "GTK_A11Y", "none",
		"--setenv", "GTK_THEME", "Adwaita:dark",
		"--setenv", "LIBGL_ALWAYS_SOFTWARE", "1",
		"--setenv", "LD_LIBRARY_PATH", "/native")
	if r.SystemLibs != "" {
		args = append(args, "--ro-bind", r.SystemLibs, "/extra-lib",
			"--setenv", "LD_LIBRARY_PATH", "/native:/extra-lib")
	}
	if r.SystemData != "" {
		args = append(args, "--ro-bind", r.SystemData, "/extra-share",
			"--setenv", "XDG_DATA_DIRS", "/extra-share:/usr/share")
	}
	run := []string{"/usr/bin/prlimit", "--cpu=45", "--as=3221225472",
		"--fsize=8388608", "--nofile=96", "--nproc=128", "--", "/design"}
	var tree *tail
	if screen.inspect {
		if shell, err := exec.LookPath("sh"); err == nil {
			if sleep, err := exec.LookPath("sleep"); err == nil {
				args = append(args, "--ro-bind", shell, "/inspect-sh", "--ro-bind", sleep, "/inspect-sleep",
					"--ro-bind", r.Inspector, "/inspector", "--dir", "/inspect",
					"--setenv", "XDG_RUNTIME_DIR", "/inspect", "--setenv", "NATIVANE_INSPECT", "1")
				run = append([]string{"/inspect-sh", "-c", inspectionScript, "inspection"}, run...)
				tree = &tail{limit: 40000}
			}
		}
	}
	args = append(args, "--")
	args = append(args, run...)
	cmd := exec.CommandContext(ctx, "bwrap", args...)
	cmd.Env = displayEnvironment()
	if tree != nil {
		cmd.Stdout = tree
	}
	process, err := start(cmd)
	if err == nil {
		process.tree = tree
	}
	return process, err
}

// Nativane authenticates both peers on its Unix socket. Run the inspector
// alongside the design so that both ends have visible PIDs in the same namespace.
const inspectionScript = `
"$@" >&2 &
app=$!
attempt=0
while [ "$attempt" -lt 12 ] && kill -0 "$app" 2>/dev/null; do
	if /inspector --pid "$app" tree 2>/dev/null; then
		printf '\n__entwurf_tree_complete__\n'
		break
	fi
	attempt=$((attempt + 1))
	/inspect-sleep 0.1
done
wait "$app"
`

func (p *child) components(ctx context.Context) string {
	if p.tree == nil {
		return ""
	}
	timer := time.NewTimer(1500 * time.Millisecond)
	defer timer.Stop()
	poll := time.NewTicker(60 * time.Millisecond)
	defer poll.Stop()
	for {
		if tree, _, complete := strings.Cut(p.tree.String(), "\n__entwurf_tree_complete__"); complete {
			return strings.TrimSpace(tree)
		}
		select {
		case <-ctx.Done():
			return ""
		case <-timer.C:
			return ""
		case <-p.done:
			return ""
		case <-poll.C:
		}
	}
}

func screenshot(ctx context.Context, env []string, design *child) ([]byte, error) {
	poll := time.NewTicker(120 * time.Millisecond)
	defer poll.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("no native window to capture: %w\n%s", ctx.Err(), design.log.String())
		case <-design.done:
			return nil, fmt.Errorf("design closed before showing a window\n%s", design.log.String())
		case <-poll.C:
		}
		find := exec.CommandContext(ctx, "xdotool", "search", "--onlyvisible", "--name", ".")
		find.Env = env
		output, err := find.Output()
		windows := strings.Fields(string(output))
		if err != nil || len(windows) == 0 {
			continue
		}
		window := windows[len(windows)-1]
		if _, err := strconv.ParseUint(window, 10, 32); err != nil {
			continue
		}
		capture := exec.CommandContext(ctx, "import", "-silent", "-window", window, "png:-")
		capture.Env = env
		data, err := capture.Output()
		if err == nil {
			config, err := png.DecodeConfig(bytes.NewReader(data))
			if err != nil || config.Width > 1600 || config.Height > 1050 {
				continue
			}
			frame, err := png.Decode(bytes.NewReader(data))
			if err == nil && painted(frame) {
				return data, nil
			}
		}
	}
}

func painted(frame image.Image) bool {
	b := frame.Bounds()
	if b.Dx() < 100 || b.Dy() < 100 {
		return false
	}
	initial := frame.At(b.Min.X, b.Min.Y)
	for y := b.Min.Y; y < b.Max.Y; y += 3 {
		for x := b.Min.X; x < b.Max.X; x += 3 {
			if frame.At(x, y) != initial {
				return true
			}
		}
	}
	return false
}

type child struct {
	cmd  *exec.Cmd
	log  *tail
	tree *tail
	done chan struct{}
	err  error
}

func start(cmd *exec.Cmd) (*child, error) {
	c := &child{cmd: cmd, log: &tail{limit: 9000}, done: make(chan struct{})}
	if cmd.Stdout == nil {
		cmd.Stdout = c.log
	}
	cmd.Stderr = c.log
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	go func() {
		c.err = cmd.Wait()
		close(c.done)
	}()
	return c, nil
}

func (p *child) stop() {
	select {
	case <-p.done:
		return
	default:
	}
	_ = p.cmd.Process.Signal(syscall.SIGTERM)
	timer := time.NewTimer(350 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-p.done:
	case <-timer.C:
		_ = p.cmd.Process.Kill()
		<-p.done
	}
}

type tail struct {
	mu    sync.Mutex
	limit int
	data  []byte
}

var _ io.Writer = (*tail)(nil)

func (t *tail) Write(data []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(data) >= t.limit {
		t.data = append(t.data[:0], data[len(data)-t.limit:]...)
	} else {
		if extra := len(t.data) + len(data) - t.limit; extra > 0 {
			t.data = t.data[:copy(t.data, t.data[extra:])]
		}
		t.data = append(t.data, data...)
	}
	return len(data), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(string(t.data))
}

const exportModule = "module example.com/entwurf-design\n\ngo 1.27\n\nrequire " + binding + " " + BindingVersion + "\n"

// Export writes the chosen revision as an independently buildable Go module.
func Export(dir, source string) error {
	if err := os.Mkdir(dir, 0755); err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			_ = os.RemoveAll(dir)
		}
	}()
	for path, content := range map[string]string{
		"main.go": source,
		"go.mod":  exportModule,
		"README.md": "# Entwurf design\n\nInstall Go 1.27, a C compiler and the Nativane " + BindingVersion +
			" native library. Use the platform setup in https://nativane.dev/docs/.\n\n" +
			"On Linux, point CGO_LDFLAGS at the directory containing libnativane_ffi.so " +
			"using -L and -Wl,-rpath, then run go mod tidy and go run .\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, path), []byte(content), 0644); err != nil {
			return err
		}
	}
	ok = true
	return nil
}

func (r Runner) Remove(id string) error {
	if !validID(id) {
		return errors.New("invalid revision ID")
	}
	return os.RemoveAll(filepath.Dir(r.artifact(id, "preview.png")))
}
