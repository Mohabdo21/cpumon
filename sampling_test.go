package main

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

func TestCollectRefreshesPerformanceSettings(t *testing.T) {
	fr := mkMock(map[string]string{
		cpuGovernorPath: "powersave", cpuEnergyBiasPath: "power", intelNoTurboPath: "1",
	})
	m := Monitor{fr: fr}
	if got := m.collect(); got.Governor != "powersave" || got.EnergyBias != "power" ||
		got.TurboBoost != "Disabled" {
		t.Fatalf("initial settings = %q, %q, %q", got.Governor, got.EnergyBias, got.TurboBoost)
	}
	fr.files[cpuGovernorPath] = "performance"
	fr.files[cpuEnergyBiasPath] = "balance_performance"
	fr.files[intelNoTurboPath] = "0"
	got := m.collect()
	if got.Governor != "performance" || got.EnergyBias != "balance_performance" ||
		got.TurboBoost != "Enabled" {
		t.Fatalf("settings after change = %q, %q, %q", got.Governor, got.EnergyBias, got.TurboBoost)
	}
}

type firstReadRecorder struct {
	mockFileReader
	stop context.CancelFunc
	at   *time.Time
}

func (r firstReadRecorder) Read(path string) (string, error) {
	if path == procStatPath && r.at.IsZero() {
		*r.at = time.Now()
		r.stop()
	}
	return r.mockFileReader.Read(path)
}

func TestRunWaitsForUsableFirstSample(t *testing.T) {
	stdin, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stdin
	os.Stdin = stdin
	t.Cleanup(func() {
		os.Stdin = orig
		_ = stdin.Close()
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var at time.Time
	m := &Monitor{fr: firstReadRecorder{mkMock(nil), cancel, &at}}
	start := time.Now()
	out := captureStdout(t, func() {
		if err := m.Run(ctx, time.Hour); err != nil {
			t.Error(err)
		}
	})
	if at.IsZero() || !strings.Contains(out, "(1 samples)") {
		t.Fatalf("monitor did not take exactly one sample:\n%s", out)
	}
	hide, show := strings.Index(out, "\x1b[?25l"), strings.LastIndex(out, "\x1b[?25h")
	if hide < 0 || show < hide {
		t.Fatalf("cursor must be hidden and then restored:\n%q", out)
	}
	if window := at.Sub(start); window < minSampleWindow {
		t.Fatalf("first sample covers only %v, want at least %v", window, minSampleWindow)
	}
}
