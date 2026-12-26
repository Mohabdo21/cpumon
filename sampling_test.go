package main

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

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
	if window := at.Sub(start); window < minSampleWindow {
		t.Fatalf("first sample covers only %v, want at least %v", window, minSampleWindow)
	}
}
