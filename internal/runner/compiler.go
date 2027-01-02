package runner

import (
	"context"
	"fmt"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

func (r Runner) stage() (string, error) {
	if err := os.MkdirAll(r.Dir, 0700); err != nil {
		return "", err
	}
	return os.MkdirTemp(r.Dir, "build-")
}

// CheckSource builds in a temporary directory, then discards the binary.
func (r Runner) CheckSource(ctx context.Context, source string) Report {
	dir, err := r.stage()
	if err != nil {
		return failure("setup", err)
	}
	defer os.RemoveAll(dir)
	return r.compile(ctx, dir, source, func(string) {})
}

func (r Runner) compile(ctx context.Context, staging, source string, progress func(string)) Report {
	if err := validateSource(source); err != nil {
		return failure("source", err)
	}
	if err := r.checkBuild(); err != nil {
		return failure("setup", err)
	}
	compile, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	cache := filepath.Join(r.Dir, "build-cache")
	if err := os.MkdirAll(cache, 0700); err != nil {
		return failure("setup", err)
	}
	sandbox := runtime.GOOS == "linux" && r.checkSandbox(compile) == nil
	bindings := r.Bindings
	if sandbox {
		bindings = "/bindings"
	}
	module := exportModule + "\nreplace " + binding + " => " + strconv.Quote(filepath.ToSlash(bindings)) + "\n"
	if err := os.WriteFile(filepath.Join(staging, "go.mod"), []byte(module), 0600); err != nil {
		return failure("setup", err)
	}
	if err := os.WriteFile(filepath.Join(staging, "main.go"), []byte(source), 0600); err != nil {
		return failure("setup", err)
	}
	progress("Building Go source…")
	var cmd *exec.Cmd
	if sandbox {
		cmd = r.sandboxCompiler(compile, staging, cache)
	} else {
		// The host compiler only receives a single validated Go file and the
		// trusted SDK. C imports are rejected, module downloads and Go workspace
		// settings are disabled, and the emitted program is never run here.
		linker := []string{"-L" + filepath.Dir(r.NativeLib)}
		if r.SystemLibs != "" && runtime.GOOS == "linux" {
			linker = append(linker, "-Wl,-rpath-link,"+r.SystemLibs)
		}
		cmd = exec.CommandContext(compile, r.goBinary(), "build", "-mod=readonly", "-buildvcs=false", "-trimpath", "-p=2", "-o", binaryName(), ".")
		cmd.Dir = staging
		cmd.Env = append(compilerEnvironment(),
			"GOROOT="+r.GoRoot, "GOCACHE="+cache, "CGO_ENABLED=1", "CGO_LDFLAGS="+linkerFlags(linker))
	}
	output := &tail{limit: 9000}
	cmd.Stdout, cmd.Stderr = output, output
	if err := cmd.Run(); err != nil {
		if compile.Err() != nil {
			return failure("compiler", compile.Err())
		}
		diagnostic := output.String()
		if sandbox && strings.HasPrefix(diagnostic, "bwrap:") {
			return failure("setup", fmt.Errorf("Linux build sandbox: %s", diagnostic))
		}
		return failure("compiler", fmt.Errorf("%w\n%s", err, diagnostic))
	}
	return Report{Build: Passed, Preview: Skipped, Stage: "compiler"}
}

func (r Runner) sandboxCompiler(ctx context.Context, staging, cache string) *exec.Cmd {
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
		"--setenv", "GOWORK", "off", "--setenv", "GOPROXY", "off", "--setenv", "GOSUMDB", "off",
		"--setenv", "CGO_ENABLED", "1", "--setenv", "CGO_LDFLAGS", linker,
		"--", "/usr/bin/prlimit", "--cpu=85", "--fsize=67108864", "--nofile=256",
		"--", "/go/bin/go", "build", "-mod=readonly", "-buildvcs=false", "-trimpath", "-p=2", "-o", "design", ".")
	cmd := exec.CommandContext(ctx, "bwrap", args...)
	cmd.Env = displayEnvironment()
	return cmd
}

func compilerEnvironment() []string {
	env := []string{"GOENV=off", "GOTOOLCHAIN=local", "GOWORK=off", "GOPROXY=off", "GOSUMDB=off"}
	for _, key := range []string{"PATH", "SystemRoot", "WINDIR", "TMP", "TEMP", "TMPDIR", "SDKROOT", "DEVELOPER_DIR"} {
		if value, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+value)
		}
	}
	return env
}

func linkerFlags(flags []string) string {
	for i, flag := range flags {
		flags[i] = "'" + flag + "'"
	}
	return strings.Join(flags, " ")
}

// API retrieves documentation from the actual local Nativane Go module.
func (r Runner) API(ctx context.Context, symbol string) (string, error) {
	symbol = strings.TrimSpace(symbol)
	if symbol != "" {
		parts := strings.Split(symbol, ".")
		if len(parts) > 2 {
			return "", fmt.Errorf("use an exported name such as TextArea or TextArea.OnChange")
		}
		for _, part := range parts {
			if !token.IsIdentifier(part) || !token.IsExported(part) {
				return "", fmt.Errorf("use an exported name such as TextArea or TextArea.OnChange")
			}
		}
	}
	if err := r.checkBindings(); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	args := []string{"doc", "."}
	if symbol != "" {
		args = append(args, symbol)
	}
	cmd := exec.CommandContext(ctx, r.goBinary(), args...)
	cmd.Dir = r.Bindings
	cmd.Env = append(compilerEnvironment(), "GOROOT="+r.GoRoot, "GOCACHE="+filepath.Join(r.Dir, "build-cache"))
	output := &tail{limit: 6000}
	cmd.Stdout, cmd.Stderr = output, output
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("Nativane Go documentation: %w\n%s", err, output.String())
	}
	return output.String(), nil
}
