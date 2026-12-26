package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestThrottleReportsWorstCPUAndSession(t *testing.T) {
	path := func(cpu int, name string) string { return fmt.Sprintf(cpuThrottleDir, cpu) + name }
	files := map[string]string{}
	for cpu := range 3 {
		for _, name := range []string{
			pkgThrottleCount, pkgThrottleTotal, pkgThrottleMax,
			coreThrottleCount, coreThrottleTotal, coreThrottleMax,
		} {
			files[path(cpu, name)] = "0"
		}
	}
	files[path(1, coreThrottleCount)] = "10"
	fr := mkMock(files)
	state := discoverThrottle(fr, map[int]int{0: 0, 1: 1, 2: 2})

	idle := readThrottleInfo(fr, state)
	if idle.CoreCount != "10" || idle.CoreSession != 0 || idle.PackageCount != "0" {
		t.Fatalf("idle = %+v; want 10 earlier core events and none this session", idle)
	}

	files[path(2, coreThrottleCount)] = "4"
	files[path(2, coreThrottleTotal)] = "2500"
	files[path(2, coreThrottleMax)] = "900"
	files[path(1, pkgThrottleCount)] = "7"
	files[path(2, pkgThrottleCount)] = "7"
	got := readThrottleInfo(fr, state)
	want := ThrottleInfo{
		Available:    true,
		PackageCount: "7", PackageSession: 7, PackageTotalTime: "0 ms", PackageMaxTime: "0 ms",
		CoreCount: "10", CoreSession: 4, CoreTotalTime: "2 seconds", CoreMaxTime: "900 ms",
	}
	if got != want {
		t.Fatalf("throttle = %+v, want %+v", got, want)
	}

	var out strings.Builder
	writeThrottle(&out, got)
	if !strings.Contains(out.String(), "10 (+4 this session)") {
		t.Fatalf("session events not displayed:\n%s", out.String())
	}
}

func TestThrottleUnavailableAndPartial(t *testing.T) {
	if info := readThrottleInfo(
		mkMock(nil),
		discoverThrottle(mkMock(nil), map[int]int{0: 0}),
	); info.Available {
		t.Fatalf("missing counters reported as available: %+v", info)
	}

	dir := fmt.Sprintf(cpuThrottleDir, 3)
	fr := mkMock(map[string]string{dir + coreThrottleCount: "5"})
	state := discoverThrottle(fr, map[int]int{0: 0, 3: 3})
	info := readThrottleInfo(fr, state)
	if !info.Available || info.CoreCount != "5" || info.PackageCount != "N/A" ||
		info.CoreMaxTime != "N/A" {
		t.Fatalf("core-only counters = %+v", info)
	}

	fr.files[dir+coreThrottleCount] = "1"
	if info = readThrottleInfo(fr, state); info.CoreSession != 0 {
		t.Fatalf("session events after counter reset = %d, want 0", info.CoreSession)
	}
	fr.errs[dir+coreThrottleCount] = errors.New("unreadable")
	if info = readThrottleInfo(fr, state); info.CoreCount != "N/A" {
		t.Fatalf("unreadable counter = %q, want N/A", info.CoreCount)
	}
}
