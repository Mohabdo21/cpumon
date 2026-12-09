package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeCPUHwmonDevice(t *testing.T, root, name, driver string, labels []string) string {
	t.Helper()
	device := filepath.Join(root, "devices", "platform", name, "hwmon", name)
	class := filepath.Join(root, "class", "hwmon", name)
	for _, dir := range []string{device, filepath.Dir(class)} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{"name": driver}
	for i, label := range labels {
		files[fmt.Sprintf("temp%d_label", i+1)] = label
		files[fmt.Sprintf("temp%d_input", i+1)] = fmt.Sprint(40000 + i*1000)
	}
	for name, value := range files {
		if err := os.WriteFile(filepath.Join(device, name), []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(device, class); err != nil {
		t.Fatal(err)
	}
	return class
}

func TestDiscoverAllCPUTemps(t *testing.T) {
	root := t.TempDir()
	first := writeCPUHwmonDevice(t, root, "hwmon0", "coretemp", []string{"Package id 0", "Core 0"})
	writeCPUHwmonDevice(t, root, "hwmon1", "coretemp", []string{"Package id 0", "Core 0"})
	writeCPUHwmonDevice(t, root, "hwmon2", "k10temp", []string{"Tctl", "Tdie"})
	writeCPUHwmonDevice(t, root, "hwmon3", "zenpower", []string{"Tctl", "Tdie"})
	writeCPUHwmonDevice(t, root, "hwmon4", "soc_cpu_thermal", []string{"CPU"})
	writeCPUHwmonDevice(t, root, "hwmon5", "acpitz", []string{"ACPI"})
	writeCPUHwmonDevice(t, root, "hwmon6", "nvme", []string{"SSD"})
	if err := os.Symlink(first, filepath.Join(root, "class", "hwmon", "hwmon99")); err != nil {
		t.Fatal(err)
	}
	temps := discoverCPUTemps(sysFileReader{}, root)
	if len(temps) != 9 {
		t.Fatalf(
			"got %d channels, want all nine CPU channels without aliases: %v",
			len(temps),
			temps,
		)
	}
	prepareThermalOrder(temps, &CoreTopology{})
	var buf []CoreStatus
	cores, err := readCPUThermal(sysFileReader{}, temps, nil, nil, &buf)
	if err != nil {
		t.Fatal(err)
	}
	labels := map[string]bool{}
	devices := map[string]bool{}
	for _, core := range cores {
		if !strings.HasPrefix(
			core.Input,
			filepath.Join(root, "class", "hwmon")+string(filepath.Separator),
		) {
			t.Fatalf("discovery included a device alias: %q", core.Input)
		}
		if labels[core.Label] {
			t.Fatalf("duplicate package/core/AMD display label: %q", core.Label)
		}
		labels[core.Label] = true
		devices[filepath.Base(filepath.Dir(core.Input))] = true
	}
	if len(devices) != 5 || devices["hwmon5"] || devices["hwmon6"] || devices["hwmon99"] {
		t.Fatalf("wrong CPU device tier or aliases: %v", devices)
	}
}

func TestDiscoverCPUHwmonFallback(t *testing.T) {
	root := t.TempDir()
	writeCPUHwmonDevice(t, root, "hwmon0", "acpitz", []string{"CPU"})
	writeCPUHwmonDevice(t, root, "hwmon1", "acpitz", []string{"CPU"})
	writeCPUHwmonDevice(t, root, "hwmon2", "nvme", []string{"SSD"})
	temps := discoverCPUTemps(sysFileReader{}, root)
	if len(temps) != 2 {
		t.Fatalf("acpitz fallback channels = %v", temps)
	}
	prepareThermalOrder(temps, &CoreTopology{})
	if temps[0].displayLabel == temps[1].displayLabel {
		t.Fatalf("fallback device labels collide: %v", temps)
	}
}

func TestDiscoverCPUCoreMapEmpty(t *testing.T) {
	for _, root := range []string{t.TempDir(), filepath.Join(t.TempDir(), "[")} {
		coreMap, topo := discoverCPUCoreMap(mkMock(nil), root)
		if len(coreMap) != 0 || topo.Classes == nil {
			t.Fatalf("empty or failed glob produced uninitialized topology: %+v", topo)
		}
		if !classifyByThreshold(map[int]int64{0: 10, 1: 100}, 10, &topo, "AMD") {
			t.Fatal("empty topology cannot receive core classes")
		}
	}
}
