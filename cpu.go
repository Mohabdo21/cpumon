package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

var (
	cpuNumRe  = regexp.MustCompile(`cpu(\d+)`)
	coreNumRe = regexp.MustCompile(`Core\s*(\d+)`)
)

func discoverCPUTopology(coreMap map[int]int) []CPUFreqInfo {
	matches, err := filepath.Glob("/sys/devices/system/cpu/cpu[0-9]*/cpufreq/scaling_cur_freq")
	if err != nil || len(matches) == 0 {
		return nil
	}
	return cpuFrequencyTopology(matches, coreMap)
}

func cpuFrequencyTopology(matches []string, coreMap map[int]int) []CPUFreqInfo {
	sort.Strings(matches)
	seen := make(map[int]bool)
	var infos []CPUFreqInfo

	for _, freqPath := range matches {
		m := cpuNumRe.FindStringSubmatch(freqPath)
		if m == nil {
			continue
		}

		cpuNum, err := strconv.Atoi(m[1])
		if err != nil {
			continue
		}
		coreID, ok := coreMap[cpuNum]
		if !ok {
			coreID = cpuNum
		}
		if !seen[coreID] {
			seen[coreID] = true
			infos = append(infos, CPUFreqInfo{Path: freqPath, CoreID: coreID})
		}
	}
	return infos
}

func discoverCPUCoreMap(fr FileReader, sysRoot string) (map[int]int, CoreTopology) {
	matches, err := filepath.Glob(filepath.Join(sysRoot, "devices/system/cpu/cpu[0-9]*"))
	if err != nil || len(matches) == 0 {
		return nil, CoreTopology{Classes: make(map[int]CoreClass)}
	}
	cpus := make([]int, 0, len(matches))
	for _, path := range matches {
		sub := cpuNumRe.FindStringSubmatch(path)
		if sub == nil {
			continue
		}
		cpuNum, err := strconv.Atoi(sub[1])
		if err != nil {
			continue
		}
		if online, err := fr.Read(filepath.Join(path, "online")); err == nil && online == "0" {
			continue
		}
		cpus = append(cpus, cpuNum)
	}
	return mapCPUCoreIDs(fr, cpus)
}

func mapCPUCoreIDs(fr FileReader, cpus []int) (map[int]int, CoreTopology) {
	sort.Ints(cpus)
	coreMap := make(map[int]int, len(cpus))
	topo := CoreTopology{
		Classes:  make(map[int]CoreClass),
		CoreIDs:  make(map[coreIdentity]int),
		complete: true,
	}
	packages := make(map[int]bool)
	for _, cpu := range cpus {
		coreMap[cpu] = cpu
		identity, ok := readCPUIdentity(fr, cpu)
		if !ok {
			topo.complete = false
			continue
		}
		key, exists := topo.CoreIDs[identity]
		if !exists {
			key = cpu
			topo.CoreIDs[identity] = key
		}
		coreMap[cpu] = key
		packages[identity.PackageID] = true
	}
	topo.packageCount = len(packages)
	if topo.packageCount > 1 && packages[-1] {
		topo.complete = false
	}
	return coreMap, topo
}

func readCPUIdentity(fr FileReader, cpu int) (coreIdentity, bool) {
	base := fmt.Sprintf("/sys/devices/system/cpu/cpu%d/topology/", cpu)
	raw, err := fr.Read(base + "core_id")
	if err != nil {
		return coreIdentity{}, false
	}
	coreID, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || coreID < 0 {
		return coreIdentity{}, false
	}
	identity := coreIdentity{PackageID: -1, CoreID: coreID}
	raw, err = fr.Read(base + "physical_package_id")
	if errors.Is(err, os.ErrNotExist) {
		return identity, true
	}
	if err != nil {
		return coreIdentity{}, false
	}
	packageID, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || packageID < -1 {
		return coreIdentity{}, false
	}
	identity.PackageID = packageID
	return identity, true
}

func discoverHwmonCPUs(fr FileReader, sysRoot string) []string {
	paths, err := filepath.Glob(filepath.Join(sysRoot, "class/hwmon/hwmon*"))
	if err != nil {
		return nil
	}
	var primary, fallback []string
	seen := make(map[string]bool)
	for _, path := range paths {
		name, err := fr.Read(filepath.Join(path, "name"))
		if err != nil {
			continue
		}
		driver := strings.ToLower(strings.TrimSpace(name))
		isFallback := strings.Contains(driver, "acpitz")
		if !isFallback && !strings.Contains(driver, "coretemp") &&
			!strings.Contains(driver, "k10temp") &&
			!strings.Contains(driver, "zenpower") &&
			!strings.Contains(driver, "cpu_thermal") {
			continue
		}
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil || seen[resolved] {
			continue
		}
		seen[resolved] = true
		if isFallback {
			fallback = append(fallback, path)
		} else {
			primary = append(primary, path)
		}
	}
	if len(primary) > 0 {
		return primary
	}
	return fallback
}

func discoverCPUTemps(fr FileReader, sysRoot string) []HwmonTemp {
	var temps []HwmonTemp
	for _, path := range discoverHwmonCPUs(fr, sysRoot) {
		temps = append(temps, discoverHwmonTemps(fr, path)...)
	}
	return temps
}

func readFrequencies(fr FileReader, infos []CPUFreqInfo, coreFreqs map[int]string) (string, int64) {
	clear(coreFreqs)
	if len(infos) == 0 {
		return "N/A", 0
	}

	var total, count int64
	for _, info := range infos {
		kHz, ok := readInt(fr, info.Path)
		if !ok || kHz <= 0 {
			continue
		}

		total += kHz
		count++
		coreFreqs[info.CoreID] = formatFreq(kHz)
	}

	if count == 0 {
		return "N/A", 0
	}

	avg := total / count
	return formatFreq(avg), avg
}

func formatFreq(kHz int64) string {
	if kHz >= 1000000 {
		return fmt.Sprintf("%.1f GHz", float64(kHz)/1000000.0)
	}
	return fmt.Sprintf("%d MHz", kHz/1000)
}

func discoverHwmonTemps(fr FileReader, hwmonPath string) []HwmonTemp {
	if hwmonPath == "" {
		return nil
	}
	matches, _ := filepath.Glob(filepath.Join(hwmonPath, "temp*_input"))
	temps := make([]HwmonTemp, 0, len(matches))
	for _, input := range matches {
		label := "CPU"
		if l, err := fr.Read(strings.Replace(input, "_input", "_label", 1)); err == nil {
			label = l
		}
		temps = append(temps, HwmonTemp{
			Input:     input,
			LabelName: label,
			Crit:      strings.Replace(input, "_input", "_crit", 1),
			Max:       strings.Replace(input, "_input", "_max", 1),
		})
	}
	return temps
}

func readCPUThermal(
	fr FileReader,
	hwmonTemps []HwmonTemp,
	coreFreqs map[int]string,
	coreUsage map[int]float64,
	coreBuf *[]CoreStatus,
) ([]CoreStatus, error) {
	if len(hwmonTemps) > 0 {
		return readThermalFromHwmon(
			fr,
			hwmonTemps,
			coreFreqs,
			coreUsage,
			coreBuf,
		)
	}
	return nil, ErrNoThermalData
}

func readThermalFromHwmon(
	fr FileReader,
	temps []HwmonTemp,
	coreFreqs map[int]string,
	coreUsage map[int]float64,
	coreBuf *[]CoreStatus,
) ([]CoreStatus, error) {
	if len(temps) == 0 {
		return nil, ErrNoThermalData
	}

	cores := (*coreBuf)[:0]
	now := time.Now()
	for i := range temps {
		t := &temps[i]
		if !hwmonFaultClear(fr, t.faultPath) {
			continue
		}
		milli, ok := readInt(fr, t.Input)
		if !ok {
			continue
		}
		tempC := float64(milli) / 1000.0

		label := t.displayLabel
		temp := fmt.Sprintf("+%.1f°C", tempC)
		if !now.Before(t.limitsRefreshAt) {
			refreshThermalLimits(fr, t)
			t.limitsRefreshAt = now.Add(30 * time.Second)
		}

		isPackage := true
		freq := ""
		usage := -1.0
		if t.coreID >= 0 {
			isPackage = false
			coreNum := t.coreKey
			if f, ok := coreFreqs[coreNum]; ok {
				freq = f
			}
			if u, ok := coreUsage[coreNum]; ok {
				usage = u
			}
		}

		cores = append(cores, CoreStatus{
			coreID:    t.coreKey,
			Input:     t.Input,
			Label:     label,
			Freq:      freq,
			Usage:     usage,
			Temp:      temp,
			Limit:     t.limit,
			CoreLimit: t.coreLimit,
			TempC:     tempC,
			IsPackage: isPackage,
		})
	}
	*coreBuf = cores

	if len(cores) == 0 {
		return nil, ErrNoThermalData
	}
	return cores, nil
}

func refreshThermalLimits(fr FileReader, t *HwmonTemp) {
	t.limit, t.coreLimit = "", ""
	crit, critOK := readInt(fr, t.Crit)
	maxTemp, maxOK := readInt(fr, t.Max)
	switch {
	case critOK && crit > 0 && maxOK && maxTemp > 0:
		t.limit = fmt.Sprintf(
			"(high = +%.1f°C, crit = +%.1f°C)",
			float64(maxTemp)/1000,
			float64(crit)/1000,
		)
		t.coreLimit = fmt.Sprintf("H%.0f/C%.0f", float64(maxTemp)/1000, float64(crit)/1000)
	case critOK && crit > 0:
		t.limit = fmt.Sprintf("(crit = +%.1f°C)", float64(crit)/1000)
		t.coreLimit = fmt.Sprintf("C%.0f", float64(crit)/1000)
	case maxOK && maxTemp > 0:
		t.limit = fmt.Sprintf("(high = +%.1f°C)", float64(maxTemp)/1000)
		t.coreLimit = fmt.Sprintf("H%.0f", float64(maxTemp)/1000)
	}
}
