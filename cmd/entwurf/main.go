package main

import (
	"context"
	"encoding/json"
	"flag"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"

	"github.com/ventrion/entwurf/internal/runner"
	"github.com/ventrion/entwurf/internal/studio"
	nv "github.com/ventrion/nativane/bindings/go"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	data := flag.String("data-dir", os.Getenv("ENTWURF_DATA_DIR"), "workspace data directory")
	health := flag.Bool("runtime-status", false, "show compiler and preview capabilities without opening a project")
	flag.Parse()
	if *data == "" {
		config, err := os.UserConfigDir()
		if err != nil {
			return err
		}
		*data = filepath.Join(config, "entwurf")
	}
	if runtime.GOOS == "linux" && os.Getenv("GTK_THEME") == "" {
		_ = os.Setenv("GTK_THEME", "Adwaita:dark")
	}
	dir, err := filepath.Abs(*data)
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	r := runner.Runner{
		Dir: dir, GoRoot: os.Getenv("ENTWURF_GOROOT"), Bindings: os.Getenv("ENTWURF_BINDINGS"),
		NativeLib: os.Getenv("ENTWURF_NATIVE_LIB"), SystemLibs: os.Getenv("ENTWURF_SYSTEM_LIBS"),
		SystemData: os.Getenv("ENTWURF_SYSTEM_DATA"), Inspector: os.Getenv("ENTWURF_INSPECTOR"),
	}
	if *health {
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		return encoder.Encode(r.Health(ctx))
	}
	unlock, err := lockWorkspace(dir)
	if err != nil {
		return err
	}
	defer unlock()
	store, err := studio.Open(dir)
	if err != nil {
		return err
	}
	var app *desktop
	err = nv.NewApp("dev.ventrion.Entwurf").OnError(func(err *nv.Error) {
		log.Printf("native UI: %v", err)
	}).Run(func(ui nv.UI) error {
		app = newDesktop(ctx, ui, store, r)
		app.mount()
		go func() {
			<-ctx.Done()
			ui.Quit()
		}()
		return nil
	})
	cancel()
	if app != nil {
		app.workers.Wait()
	}
	return err
}
