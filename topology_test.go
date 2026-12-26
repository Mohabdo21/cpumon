package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestDiscoverCPUCoreMapOfflineTopology(t *testing.T) {
	for _, tt := range []struct {
		name     string
		online   string
		err      error
		complete bool
	}{
		{"offline", "0", nil, true},
		{"online", "1", nil, false},
		{"missing online flag", "", os.ErrNotExist, false},
		{"unreadable online flag", "", os.ErrPermission, false},
		{"malformed online flag", "bad", nil, false},
		{"invalid signed zero", "-0", nil, false},
		{"empty online flag", "", nil, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			for cpu := range 2 {
				path := filepath.Join(root, "devices/system/cpu", fmt.Sprintf("cpu%d", cpu))
				if err := os.MkdirAll(path, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			onlinePath := filepath.Join(root, "devices/system/cpu/cpu1/online")
			fr := mkMock(map[string]string{
				"/sys/devices/system/cpu/cpu0/topology/core_id":             "0",
				"/sys/devices/system/cpu/cpu0/topology/physical_package_id": "0",
				onlinePath: tt.online,
			})
			fr.errs[onlinePath] = tt.err
			coreMap, topo := discoverCPUCoreMap(fr, root)
			if key, ok := coreMap[0]; !ok || key != 0 {
				t.Fatalf("CPU without online flag was excluded: %v", coreMap)
			}
			wantCPUs := 2
			wantCoreKey := -1
			if tt.complete {
				wantCPUs = 1
				wantCoreKey = 0
			}
			if len(coreMap) != wantCPUs || topo.complete != tt.complete {
				t.Fatalf("core map = %v, complete = %v; want %d CPUs, complete = %v",
					coreMap, topo.complete, wantCPUs, tt.complete)
			}
			temps := []HwmonTemp{{Input: "hwmon0/temp2_input", LabelName: "Core 0"}}
			prepareThermalOrder(temps, &topo)
			if temps[0].coreKey != wantCoreKey {
				t.Fatalf("thermal core key = %d, want %d", temps[0].coreKey, wantCoreKey)
			}
		})
	}
}

func TestPackageQualifiedCores(t *testing.T) {
	files := map[string]string{}
	for cpu := range 4 {
		base := fmt.Sprintf("/sys/devices/system/cpu/cpu%d", cpu)
		files[base+"/topology/core_id"] = "0"
		files[base+"/topology/physical_package_id"] = fmt.Sprint(1 - cpu/2)
		files[base+"/cpufreq/base_frequency"] = fmt.Sprint(3200000 - cpu/2*1200000)
		files[base+"/cpufreq/scaling_cur_freq"] = fmt.Sprint(3600000 - cpu/2*1200000)
	}
	fr := countingFileReader{mockFileReader: mkMock(files), reads: map[string]int{}}
	coreMap, topo := mapCPUCoreIDs(fr, []int{3, 1, 2, 0})
	if len(coreMap) != 4 || coreMap[0] != 0 || coreMap[1] != 0 ||
		coreMap[2] != 2 || coreMap[3] != 2 {
		t.Fatalf("package cores collapsed or SMT split: %v", coreMap)
	}
	infos := cpuFrequencyTopology([]string{
		"/sys/devices/system/cpu/cpu0/cpufreq/scaling_cur_freq",
		"/sys/devices/system/cpu/cpu1/cpufreq/scaling_cur_freq",
		"/sys/devices/system/cpu/cpu2/cpufreq/scaling_cur_freq",
		"/sys/devices/system/cpu/cpu3/cpufreq/scaling_cur_freq",
	}, coreMap)
	freqs := map[int]string{}
	_, avg := readFrequencies(fr, infos, freqs)
	if len(infos) != 2 || len(freqs) != 2 || avg != 3000000 {
		t.Fatalf("frequency topology = %v, freqs = %v, average = %d", infos, freqs, avg)
	}
	prev := map[int]CPUTimes{}
	cur := map[int]CPUTimes{}
	for cpu := range 4 {
		prev[cpu] = CPUTimes{Valid: true}
		cur[cpu] = CPUTimes{Total: 100, Idle: uint64(cpu / 2 * 100), Valid: true}
	}
	usage := calcPerCoreUsage(prev, cur, coreMap, nil, nil)
	if len(usage) != 2 || usage[0] != 100 || usage[2] != 0 {
		t.Fatalf("usage = %v", usage)
	}
	topo = discoverCoreClasses(fr, coreMap, topo)
	if len(topo.Classes) != 2 || topo.Classes[0] != CoreClassPerformance ||
		topo.Classes[2] != CoreClassEfficiency {
		t.Fatalf("classes collapsed across packages: %+v", topo)
	}
	for cpu := range 4 {
		base := fmt.Sprintf("/sys/devices/system/cpu/cpu%d/topology/", cpu)
		for _, name := range []string{"core_id", "physical_package_id"} {
			if count := fr.reads[base+name]; count != 1 {
				t.Fatalf("%s read %d times, want one discovery snapshot", base+name, count)
			}
		}
	}
	temps := []HwmonTemp{
		{Input: "hwmon9/temp1_input", LabelName: "Package id 0"},
		{Input: "hwmon9/temp2_input", LabelName: "Core 0"},
		{Input: "hwmon2/temp1_input", LabelName: "Package id 1"},
		{Input: "hwmon2/temp2_input", LabelName: "Core 0"},
	}
	for _, temp := range temps {
		files[temp.Input] = "50000"
	}
	prepareThermalOrder(temps, &topo)
	var buf []CoreStatus
	cores, err := readThermalFromHwmon(fr, temps, freqs, usage, &buf)
	if err != nil {
		t.Fatal(err)
	}
	labels := map[string]bool{}
	for _, core := range cores {
		if core.IsPackage {
			continue
		}
		if core.Freq != "" || core.Usage != -1 {
			t.Fatalf("ambiguous zone joined to a socket: %+v", core)
		}
		labels[core.Label] = true
	}
	if len(labels) != 2 {
		t.Fatalf("duplicate core labels not distinguished: %v", cores)
	}
}

func TestThermalCoreSetIdentifiesPackage(t *testing.T) {
	files := map[string]string{
		"/sys/devices/system/cpu/cpu0/topology/core_id":             "0",
		"/sys/devices/system/cpu/cpu0/topology/physical_package_id": "1",
		"/sys/devices/system/cpu/cpu1/topology/core_id":             "1",
		"/sys/devices/system/cpu/cpu1/topology/physical_package_id": "1",
		"/sys/devices/system/cpu/cpu2/topology/core_id":             "0",
		"/sys/devices/system/cpu/cpu2/topology/physical_package_id": "0",
		"/sys/devices/system/cpu/cpu3/topology/core_id":             "2",
		"/sys/devices/system/cpu/cpu3/topology/physical_package_id": "0",
	}
	fr := mkMock(files)
	_, topo := mapCPUCoreIDs(fr, []int{0, 1, 2, 3})
	temps := []HwmonTemp{
		{Input: "hwmon9/temp1_input", LabelName: "Package id 0"},
		{Input: "hwmon9/temp2_input", LabelName: "Core 0"},
		{Input: "hwmon9/temp3_input", LabelName: "Core 1"},
		{Input: "hwmon2/temp1_input", LabelName: "Package id 1"},
		{Input: "hwmon2/temp2_input", LabelName: "Core 0"},
		{Input: "hwmon2/temp4_input", LabelName: "Core 2"},
	}
	prepareThermalOrder(temps, &topo)
	for _, temp := range temps {
		switch temp.Input {
		case "hwmon9/temp2_input":
			if temp.coreKey != 0 || temp.displayLabel != "Core 0 (package 1)" {
				t.Fatalf("logical zone 0 misidentified as physical package 0: %+v", temp)
			}
		case "hwmon2/temp2_input":
			if temp.coreKey != 2 || temp.displayLabel != "Core 0 (package 0)" {
				t.Fatalf("logical zone 1 misidentified as physical package 1: %+v", temp)
			}
		}
	}
}

func TestThermalCoreIdentityFallbacks(t *testing.T) {
	for _, pkg := range []string{"", "4"} {
		t.Run("single socket package "+pkg, func(t *testing.T) {
			files := map[string]string{
				"/sys/devices/system/cpu/cpu0/topology/core_id": "7",
				"/sys/devices/system/cpu/cpu1/topology/core_id": "7",
			}
			if pkg != "" {
				files["/sys/devices/system/cpu/cpu0/topology/physical_package_id"] = pkg
				files["/sys/devices/system/cpu/cpu1/topology/physical_package_id"] = pkg
			}
			coreMap, topo := mapCPUCoreIDs(mkMock(files), []int{1, 0})
			if coreMap[0] != coreMap[1] {
				t.Fatalf("single-socket SMT split: %v", coreMap)
			}
			temps := []HwmonTemp{
				{Input: "hwmon8/temp1_input", LabelName: "Package id 99"},
				{Input: "hwmon8/temp2_input", LabelName: "Core 7"},
			}
			prepareThermalOrder(temps, &topo)
			if temps[1].coreKey != 0 || temps[1].displayLabel != "Core 7" {
				t.Fatalf("single socket fallback changed: %+v", temps[1])
			}
		})
	}
}

func TestAMDPackageClassesAndLabels(t *testing.T) {
	files := map[string]string{}
	for cpu := range 2 {
		base := fmt.Sprintf("/sys/devices/system/cpu/cpu%d", cpu)
		files[base+"/topology/core_id"] = "0"
		files[base+"/topology/physical_package_id"] = fmt.Sprint(cpu)
	}
	_, topo := mapCPUCoreIDs(mkMock(files), []int{0, 1})
	if !classifyByThreshold(map[int]int64{0: 100, 1: 200}, 10, &topo, "AMD") {
		t.Fatal("AMD preferred-core classification failed")
	}
	if coreClassLabel(topo) != "1 preferred + 1 non-preferred" {
		t.Fatalf("AMD classes = %+v", topo)
	}
	temps := []HwmonTemp{
		{Input: "hwmon0/temp1_input", LabelName: "Tctl"},
		{Input: "hwmon0/temp2_input", LabelName: "Tdie"},
	}
	prepareThermalOrder(temps, &topo)
	for _, temp := range temps {
		if temp.coreID != -1 || temp.displayLabel != temp.LabelName {
			t.Fatalf("AMD label changed or classified as a core: %+v", temp)
		}
	}
}

func TestIncompleteTopologyDoesNotJoinThermal(t *testing.T) {
	for _, tt := range []struct {
		name  string
		field string
		value string
		err   error
	}{
		{"malformed core", "core_id", "bad", nil},
		{"negative core", "core_id", "-1", nil},
		{"overflow core", "core_id", "18446744073709551616", nil},
		{"unreadable core", "core_id", "", os.ErrPermission},
		{"malformed package", "physical_package_id", "bad", nil},
		{"negative package", "physical_package_id", "-2", nil},
		{"unreadable package", "physical_package_id", "", os.ErrPermission},
		{"mixed missing package", "physical_package_id", "", os.ErrNotExist},
	} {
		t.Run(tt.name, func(t *testing.T) {
			fr := mkMock(map[string]string{
				"/sys/devices/system/cpu/cpu0/topology/core_id":             "0",
				"/sys/devices/system/cpu/cpu0/topology/physical_package_id": "0",
				"/sys/devices/system/cpu/cpu1/topology/core_id":             "0",
				"/sys/devices/system/cpu/cpu1/topology/physical_package_id": "0",
			})
			path := "/sys/devices/system/cpu/cpu1/topology/" + tt.field
			fr.files[path] = tt.value
			fr.errs[path] = tt.err
			coreMap, topo := mapCPUCoreIDs(fr, []int{0, 1})
			if coreMap[0] != 0 || coreMap[1] != 1 {
				t.Fatalf("invalid identity merged cores: %v", coreMap)
			}
			temps := []HwmonTemp{{Input: "hwmon0/temp2_input", LabelName: "Core 0"}}
			prepareThermalOrder(temps, &topo)
			if temps[0].coreKey != -1 {
				t.Fatalf("incomplete topology joined thermal data: %+v", temps[0])
			}
		})
	}
}
