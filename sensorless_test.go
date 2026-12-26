package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
)

type fakeCPU struct{ pkg, core, siblings string }

func topologyMock(cpus []fakeCPU) (mockFileReader, []int) {
	files := map[string]string{}
	ids := make([]int, len(cpus))
	for cpu, c := range cpus {
		ids[cpu] = cpu
		base := fmt.Sprintf("/sys/devices/system/cpu/cpu%d/topology/", cpu)
		files[base+"core_id"] = c.core
		files[base+"physical_package_id"] = c.pkg
		if c.siblings != "" {
			files[base+"core_cpus_list"] = c.siblings
		}
	}
	return mkMock(files), ids
}

func rowLabels(temps []HwmonTemp) []string {
	labels := make([]string, len(temps))
	for i, temp := range temps {
		labels[i] = temp.displayLabel
	}
	return labels
}

func TestCoresWithoutTemperatureSensorsAreShown(t *testing.T) {
	// Ryzen layout: two SMT cores, k10temp exposes only Tctl and Tccd1.
	fr, ids := topologyMock([]fakeCPU{
		{"0", "0", "0,2"}, {"0", "1", "1,3"}, {"0", "0", "0,2"}, {"0", "1", "1,3"},
	})
	fr.files["tctl"] = "55000"
	fr.files["tccd1"] = "50000"
	coreMap, topo := mapCPUCoreIDs(fr, ids)
	if !classifyByThreshold(map[int]int64{0: 166, 1: 231}, 10, &topo, "AMD") {
		t.Fatal("preferred-core classification failed")
	}
	temps := []HwmonTemp{{Input: "tctl", LabelName: "Tctl"}, {Input: "tccd1", LabelName: "Tccd1"}}
	prepareThermalOrder(temps, &topo)
	temps = addSensorlessCores(temps, coreMap, &topo)

	var buf []CoreStatus
	cores, err := readThermalFromHwmon(fr, temps,
		map[int]string{0: "4.2 GHz", 1: "5.1 GHz"}, map[int]float64{0: 12, 1: 91}, &buf)
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	writeCoreGrid(&out, cores, SessionStats{}, 200, topo)
	got := regexp.MustCompile(`Tctl|Tccd1|(Non-p|P)referred Cores|[PE]-Cores|Core \d|\d\.\d GHz|\d+%|---`).
		FindAllString(out.String(), -1)
	want := []string{
		"Tctl", "Tccd1",
		"Preferred Cores", "Core 1", "5.1 GHz", "91%", "---",
		"Non-preferred Cores", "Core 0", "4.2 GHz", "12%", "---",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("AMD grid = %q, want %q\n%s", got, want, out.String())
	}
}

func TestAddSensorlessCoreRows(t *testing.T) {
	for _, tt := range []struct {
		name  string
		cpus  []fakeCPU
		temps []HwmonTemp
		want  []string
	}{
		{
			name:  "every core has a sensor",
			cpus:  []fakeCPU{{"0", "0", ""}, {"0", "4", ""}},
			temps: []HwmonTemp{{Input: "h/a", LabelName: "Core 0"}, {Input: "h/b", LabelName: "Core 4"}},
			want:  []string{"Core 0", "Core 4"},
		},
		{
			name:  "one core has no sensor",
			cpus:  []fakeCPU{{"0", "0", ""}, {"0", "4", ""}},
			temps: []HwmonTemp{{Input: "h/a", LabelName: "Core 0"}},
			want:  []string{"Core 0", "Core 4"},
		},
		{
			name: "no temperature sensors at all",
			cpus: []fakeCPU{{"0", "0", ""}, {"0", "1", ""}},
			want: []string{"Core 0", "Core 1"},
		},
		{
			name: "core IDs repeat across packages",
			cpus: []fakeCPU{{"0", "0", "0"}, {"1", "0", "1"}},
			want: []string{"Core 0 (package 0)", "Core 0 (package 1)"},
		},
		{
			name: "core IDs repeat across ARM clusters",
			cpus: []fakeCPU{{"0", "0", "0"}, {"0", "1", "1"}, {"0", "0", "2"}},
			want: []string{"Core 0", "Core 1", "CPU 2"},
		},
		{
			name:  "sensor cannot be matched to a core",
			cpus:  []fakeCPU{{"0", "0", ""}, {"0", "bad", ""}},
			temps: []HwmonTemp{{Input: "h/a", LabelName: "Core 0"}},
			want:  []string{"Core 0"},
		},
		{
			name: "unreadable core ID without sensors",
			cpus: []fakeCPU{{"0", "0", ""}, {"0", "bad", ""}},
			want: []string{"Core 0", "CPU 1"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			fr, ids := topologyMock(tt.cpus)
			coreMap, topo := mapCPUCoreIDs(fr, ids)
			prepareThermalOrder(tt.temps, &topo)
			got := rowLabels(addSensorlessCores(tt.temps, coreMap, &topo))
			if !slices.Equal(got, tt.want) {
				t.Fatalf("rows = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestFailedTemperatureKeepsCoreFreqAndUsage(t *testing.T) {
	fr := mkMock(map[string]string{"t_input": "junk", "t_crit": "100000"})
	temps := []HwmonTemp{{Input: "t_input", LabelName: "Core 0", Crit: "t_crit"}}
	prepareThermalOrder(temps, &CoreTopology{})
	var buf []CoreStatus
	cores, err := readThermalFromHwmon(
		fr,
		temps,
		map[int]string{0: "3.0 GHz"},
		map[int]float64{0: 40},
		&buf,
	)
	if err != nil || len(cores) != 1 {
		t.Fatalf("cores = %+v, %v; want one row", cores, err)
	}
	c := cores[0]
	if c.Freq != "3.0 GHz" || c.Usage != 40 || c.Temp != "---" || c.TempC != -1 ||
		c.CoreLimit != "" {
		t.Fatalf("row = %+v; want live freq and usage with no temperature", c)
	}
}
