package runner_test

import (
	"context"
	"os"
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
		if err := r.Build(ctx, id, design.Source, size, func(status string) { t.Log(status) }); err != nil {
			t.Fatal(err)
		}
		if png, err := r.Snapshot(id); err != nil || len(png) < 1024 {
			t.Fatalf("snapshot: %d bytes, %v", len(png), err)
		}
	}
	invalid := "package main\nfunc main(){ missingSymbol() }"
	if err := r.Build(ctx, "failure", invalid, size, func(string) {}); err == nil || !strings.Contains(err.Error(), "missingSymbol") {
		t.Fatalf("want compiler diagnostic, got %v", err)
	}
	if _, err := r.Snapshot("Decision-queue"); err != nil {
		t.Fatalf("working revision lost: %v", err)
	}
}
