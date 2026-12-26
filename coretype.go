package main

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
)

type CoreClass int

const (
	CoreClassUnknown CoreClass = iota
	CoreClassPerformance
	CoreClassEfficiency
)

type CoreTopology struct {
	Classes map[int]CoreClass
	// Core keys are the lowest logical CPU ID for each package/core pair.
	CoreIDs      map[coreIdentity]int
	Hybrid       bool
	Vendor       string
	label        string
	packageCount int
	complete     bool
}

// prepareThermalOrder caches core IDs and groups sensors before sampling or rendering.
func prepareThermalOrder(temps []HwmonTemp, topo *CoreTopology) {
	prepareThermalIdentities(temps, topo)
	sortThermalOrder(temps, topo)
	topo.label = coreClassLabel(*topo)
}

// AMD k10temp and ARM cpu_thermal expose no per-core sensors. Call after prepareThermalOrder.
func addSensorlessCores(temps []HwmonTemp, coreMap map[int]int, topo *CoreTopology) []HwmonTemp {
	sensed := make(map[int]bool)
	for _, temp := range temps {
		if temp.coreID < 0 {
			continue
		}
		if temp.coreKey < 0 {
			// This sensor's core is unknown, so extra rows could list the same core twice.
			return temps
		}
		sensed[temp.coreKey] = true
	}
	identities := make(map[int]coreIdentity, len(topo.CoreIDs))
	for identity, key := range topo.CoreIDs {
		identities[key] = identity
	}
	for _, key := range slices.Compact(slices.Sorted(maps.Values(coreMap))) {
		if sensed[key] {
			continue
		}
		row := HwmonTemp{coreID: key, coreKey: key, displayLabel: fmt.Sprintf("CPU %d", key)}
		if identity, ok := identities[key]; ok {
			row.coreID = identity.CoreID
			row.displayLabel = fmt.Sprintf("Core %d", identity.CoreID)
			if topo.packageCount > 1 {
				row.displayLabel += fmt.Sprintf(" (package %d)", identity.PackageID)
			}
		}
		temps = append(temps, row)
	}
	sortThermalOrder(temps, topo)
	return temps
}

func sortThermalOrder(temps []HwmonTemp, topo *CoreTopology) {
	sort.SliceStable(temps, func(i, j int) bool {
		a, b := temps[i].coreID, temps[j].coreID
		if (a < 0) != (b < 0) {
			return a < 0
		}
		if a < 0 || !topo.Hybrid {
			return false
		}
		aClass := topo.Classes[temps[i].coreKey]
		bClass := topo.Classes[temps[j].coreKey]
		if aClass != bClass {
			if aClass == CoreClassUnknown {
				return false
			}
			if bClass == CoreClassUnknown {
				return true
			}
			return aClass < bClass
		}
		return a < b
	})
}

func prepareThermalIdentities(temps []HwmonTemp, topo *CoreTopology) {
	packages := thermalDevicePackages(temps, topo)
	for i := range temps {
		temp := &temps[i]
		temp.coreID = extractCoreID(temp.LabelName)
		temp.coreKey = temp.coreID
		temp.displayLabel = temp.LabelName
		dir := filepath.Dir(temp.Input)
		packageID, matched := packages[dir]
		if temp.coreID >= 0 && topo.CoreIDs != nil {
			temp.coreKey = -1
			if matched {
				temp.coreKey = topo.CoreIDs[coreIdentity{PackageID: packageID, CoreID: temp.coreID}]
			}
		}
		if temp.coreID >= 0 && topo.packageCount > 1 {
			if matched {
				temp.displayLabel = fmt.Sprintf("%s (package %d)", temp.LabelName, packageID)
			}
		}
		temp.faultPath = strings.TrimSuffix(temp.Input, "_input") + "_fault"
	}
	disambiguateThermalLabels(temps)
}

func disambiguateThermalLabels(temps []HwmonTemp) {
	dirs := make(map[string]string)
	duplicates := make(map[string]bool)
	for _, temp := range temps {
		dir := filepath.Dir(temp.Input)
		if previous, exists := dirs[temp.displayLabel]; exists && previous != dir {
			duplicates[temp.displayLabel] = true
		}
		dirs[temp.displayLabel] = dir
	}
	for i := range temps {
		temp := &temps[i]
		if duplicates[temp.displayLabel] {
			temp.displayLabel = fmt.Sprintf(
				"%s (%s)",
				temp.displayLabel,
				filepath.Base(filepath.Dir(temp.Input)),
			)
		}
	}
}

func thermalDevicePackages(temps []HwmonTemp, topo *CoreTopology) map[string]int {
	deviceCores := make(map[string]map[int]bool)
	for _, temp := range temps {
		if id := extractCoreID(temp.LabelName); id >= 0 {
			dir := filepath.Dir(temp.Input)
			if deviceCores[dir] == nil {
				deviceCores[dir] = make(map[int]bool)
			}
			deviceCores[dir][id] = true
		}
	}
	packages := make(map[string]int)
	for dir, cores := range deviceCores {
		if id, ok := matchThermalPackage(cores, topo); ok {
			packages[dir] = id
		}
	}
	return packages
}

func discoverCoreClasses(fr FileReader, coreMap map[int]int, topo CoreTopology) CoreTopology {
	if detectIntelHybrid(fr, coreMap, &topo) {
		return topo
	}
	if detectAMDPreferred(fr, coreMap, &topo) {
		return topo
	}
	return topo
}

func matchThermalPackage(cores map[int]bool, topo *CoreTopology) (int, bool) {
	if !topo.complete {
		return -1, false
	}
	candidates := make(map[int]bool)
	for identity := range topo.CoreIDs {
		candidates[identity.PackageID] = true
	}
	// coretemp labels contain logical die IDs, not physical package IDs.
	// Only join when the device's complete core set identifies one package.
	for packageID := range candidates {
		for coreID := range cores {
			if _, exists := topo.CoreIDs[coreIdentity{PackageID: packageID, CoreID: coreID}]; !exists {
				delete(candidates, packageID)
				break
			}
		}
	}
	if len(candidates) == 1 {
		for packageID := range candidates {
			return packageID, true
		}
	}
	return -1, false
}

func classifyByThreshold(
	values map[int]int64,
	minSpread int64,
	topo *CoreTopology,
	vendor string,
) bool {
	if len(values) < 2 {
		return false
	}

	var lo, hi int64
	for _, v := range values {
		if lo == 0 || v < lo {
			lo = v
		}
		if v > hi {
			hi = v
		}
	}

	if hi-lo < minSpread {
		return false
	}

	mid := (lo + hi) / 2
	for id, v := range values {
		if v >= mid {
			topo.Classes[id] = CoreClassPerformance
		} else {
			topo.Classes[id] = CoreClassEfficiency
		}
	}
	topo.Hybrid = true
	topo.Vendor = vendor
	return true
}

func detectIntelHybrid(fr FileReader, coreMap map[int]int, topo *CoreTopology) bool {
	baseFreqs := make(map[int]int64)
	seen := make(map[int]bool)

	for cpu, coreID := range coreMap {
		if seen[coreID] {
			continue
		}
		seen[coreID] = true

		path := fmt.Sprintf("/sys/devices/system/cpu/cpu%d/cpufreq/base_frequency", cpu)
		if freq, ok := readInt(fr, path); ok && freq > 0 {
			baseFreqs[coreID] = freq
		}
	}

	return classifyByThreshold(baseFreqs, 200000, topo, "Intel")
}

func detectAMDPreferred(fr FileReader, coreMap map[int]int, topo *CoreTopology) bool {
	matches, _ := filepath.Glob(
		"/sys/devices/system/cpu/cpu[0-9]*/cpufreq/amd_pstate_prefcore_ranking",
	)
	if len(matches) == 0 {
		return false
	}

	rankings := make(map[int]int64)
	seen := make(map[int]bool)

	for cpu, coreID := range coreMap {
		if seen[coreID] {
			continue
		}
		seen[coreID] = true

		path := fmt.Sprintf(
			"/sys/devices/system/cpu/cpu%d/cpufreq/amd_pstate_prefcore_ranking",
			cpu,
		)
		if rank, ok := readInt(fr, path); ok {
			rankings[coreID] = rank
		}
	}

	return classifyByThreshold(rankings, 10, topo, "AMD")
}

func extractCoreID(label string) int {
	m := coreNumRe.FindStringSubmatch(label)
	if m == nil {
		return -1
	}
	id, err := strconv.Atoi(m[1])
	if err != nil {
		return -1
	}
	return id
}

func coreClassLabel(topo CoreTopology) string {
	if topo.label != "" {
		return topo.label
	}
	if !topo.Hybrid {
		return ""
	}

	var p, e int
	for _, c := range topo.Classes {
		switch c {
		case CoreClassPerformance:
			p++
		case CoreClassEfficiency:
			e++
		}
	}

	switch topo.Vendor {
	case "AMD":
		// Rankings reflect silicon quality, not core type:
		// https://docs.kernel.org/admin-guide/pm/amd-pstate.html
		return fmt.Sprintf("%d preferred + %d non-preferred", p, e)
	default:
		return fmt.Sprintf("%dP + %dE (hybrid)", p, e)
	}
}
