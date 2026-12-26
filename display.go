package main

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	defaultPowerWarn = 15.0
	defaultPowerCrit = 28.0
	defaultHotC      = 80.0
	envPowerWarn     = "CPUMON_POWER_WARN"
	envPowerCrit     = "CPUMON_POWER_CRIT"
)

// ANSI escape codes - zeroed when NO_COLOR is set
var (
	ansiReset   = "\033[0m"
	ansiBold    = "\033[1m"
	ansiDim     = "\033[2m"
	ansiRed     = "\033[31m"
	ansiGreen   = "\033[32m"
	ansiYellow  = "\033[33m"
	ansiDefault = "\033[39m"
)

func init() {
	if os.Getenv("NO_COLOR") != "" {
		ansiReset = ""
		ansiBold = ""
		ansiDim = ""
		ansiRed = ""
		ansiGreen = ""
		ansiYellow = ""
		ansiDefault = ""
	}
}

func powerThresholds() (warn, crit float64) {
	warn, crit = defaultPowerWarn, defaultPowerCrit
	if v, err := strconv.ParseFloat(os.Getenv(envPowerWarn), 64); err == nil && v > 0 {
		warn = v
	}
	if v, err := strconv.ParseFloat(os.Getenv(envPowerCrit), 64); err == nil && v > 0 {
		crit = v
	}
	return
}

func display(m Metrics, interval time.Duration, offset int) int {
	_, rows := termSize()
	frame, offset := fitRows(render(m, interval), rows, offset)
	fmt.Print("\033[H\033[2J" + frame)
	return offset
}

func fitRows(frame string, rows, offset int) (string, int) {
	// A newline on the bottom row would scroll the screen.
	frame = strings.TrimSuffix(frame, "\n")
	lines := strings.Split(frame, "\n")
	if rows <= 0 || len(lines) <= rows {
		return frame, 0
	}
	body := lines[:len(lines)-1]
	visible := rows - 1
	offset = max(0, min(offset, len(body)-visible))
	status := fmt.Sprintf("  %sLines %d-%d of %d (j/k or arrows to scroll, q or Ctrl+C to exit)%s",
		ansiDim, min(offset+1, offset+visible), offset+visible, len(body), ansiReset)
	return strings.Join(append(slices.Clone(body[offset:offset+visible]), status), "\n"), offset
}

func render(m Metrics, interval time.Duration) string {
	width, _ := termSize()

	var b strings.Builder
	b.Grow(2048)

	writeSystemInfo(&b, m)
	writeCPUPerformance(&b, m, width)
	writePower(&b, m)
	writeCPUStatus(&b, m, width)
	writeThrottle(&b, m.Throttle)
	writeFan(&b, m.FanStatus)

	fmt.Fprintf(
		&b,
		"  %sRefreshing every %v... (q or Ctrl+C to exit)%s\n",
		ansiDim,
		interval,
		ansiReset,
	)

	return b.String()
}

func writeSystemInfo(b *strings.Builder, m Metrics) {
	writeHeader(b, "System Information")
	writeField(b, "Device", m.DeviceModel)
	writeField(b, "CPU", m.CPUModel)
	writeField(b, "Kernel", m.Kernel)
	writeField(b, "Uptime", m.Uptime)
	if m.LoadAvg != "N/A" {
		writeField(b, "Load Avg", m.LoadAvg)
	}
	b.WriteByte('\n')
}

func writeCPUPerformance(b *strings.Builder, m Metrics, width int) {
	if m.Governor == "N/A" && m.EnergyBias == "N/A" && m.TurboBoost == "N/A" && m.AvgFreq == "N/A" {
		return
	}
	writeHeader(b, "CPU Performance")
	if m.Governor != "N/A" {
		writeField(b, "Governor", m.Governor)
	}
	if m.EnergyBias != "N/A" {
		writeField(b, "Energy Bias", m.EnergyBias)
	}
	if m.TurboBoost != "N/A" {
		writeField(b, "Turbo Boost", m.TurboBoost)
	}
	if m.AvgFreq != "N/A" {
		writeField(b, "Avg Freq", m.AvgFreq)
	}
	if m.CPUUsage >= 0 {
		barWidth := min(max((width-30)/2, 10), 40)
		writeUsageBar(b, m.CPUUsage, barWidth, m.Stats.PeakCPU)
	}
	b.WriteByte('\n')
}

func writePower(b *strings.Builder, m Metrics) {
	if !m.Power.Available || len(m.Power.Zones) == 0 {
		return
	}
	writeHeader(b, "Power Consumption")
	warn, crit := powerThresholds()
	for _, z := range m.Power.Zones {
		color := ansiDefault
		if z.Name == "Package" && z.Watts > crit {
			color = ansiRed
		} else if z.Name == "Package" && z.Watts > warn {
			color = ansiYellow
		}
		label := z.Name
		if z.Package != "" && !strings.HasPrefix(label, "package-") {
			label += " " + z.Package
		}
		fmt.Fprintf(b, "  %s%-14s%s %s%5.1f W%s\n",
			ansiDim, label+":", ansiReset, color, z.Watts, ansiReset)
	}
	b.WriteByte('\n')
}

func writeCPUStatus(b *strings.Builder, m Metrics, width int) {
	if len(m.Cores) == 0 {
		return
	}
	title := "CPU Status"
	if label := coreClassLabel(m.Topology); label != "" {
		title = fmt.Sprintf("CPU Status [%s]", label)
	}
	writeHeader(b, title)
	writeCoreGrid(b, m.Cores, m.Stats, width, m.Topology)
	b.WriteByte('\n')
}

func writeThrottle(b *strings.Builder, t ThrottleInfo) {
	if !t.Available {
		return
	}
	writeHeader(b, "Thermal Throttling (worst CPU since boot)")
	writeThrottleField(b, "Pkg Events", t.PackageCount, t.PackageSession)
	writeThrottleField(b, "Pkg Total Time", t.PackageTotalTime, 0)
	writeThrottleField(b, "Pkg Max Event", t.PackageMaxTime, 0)
	writeThrottleField(b, "Core Events", t.CoreCount, t.CoreSession)
	writeThrottleField(b, "Core Total Time", t.CoreTotalTime, 0)
	writeThrottleField(b, "Core Max Event", t.CoreMaxTime, 0)
	b.WriteByte('\n')
}

func writeFan(b *strings.Builder, fan string) {
	if fan == "" {
		return
	}
	writeHeader(b, "Fan Status")
	for line := range strings.SplitSeq(fan, "\n") {
		if line != "" {
			fmt.Fprintf(b, "  %s%s%s\n", ansiDefault, line, ansiReset)
		}
	}
	b.WriteByte('\n')
}

func writeHeader(b *strings.Builder, title string) {
	fmt.Fprintf(b, "  %s-- %s --%s\n", ansiBold, title, ansiReset)
}

func writeField(b *strings.Builder, label, value string) {
	fmt.Fprintf(
		b,
		"  %s%-14s%s %s%s%s\n",
		ansiDim,
		label+":",
		ansiReset,
		ansiDefault,
		value,
		ansiReset,
	)
}

func writeUsageBar(b *strings.Builder, pct float64, width int, peak float64) {
	n := max(min(int(pct/100*float64(width)+0.5), width), 0)

	color := ansiGreen
	if pct >= 80 {
		color = ansiRed
	} else if pct >= 50 {
		color = ansiYellow
	}

	fmt.Fprintf(b, "  %s%-14s%s %s[%s%s%s%s]%s %s%4.1f%%%s  %speak: %.1f%%%s\n",
		ansiDim, "CPU Usage:", ansiReset,
		ansiDim,
		color+ansiBold, strings.Repeat("█", n),
		ansiReset+ansiDim, strings.Repeat("░", width-n),
		ansiReset,
		color, pct, ansiReset,
		ansiDim, peak, ansiReset)
}

func writeCoreGrid(
	b *strings.Builder,
	cores []CoreStatus,
	stats SessionStats,
	width int,
	topo CoreTopology,
) {
	for _, c := range cores {
		if !c.IsPackage {
			continue
		}
		tc := tempColor(c.TempC, c.HotC)
		peakStr := ""
		if stats.TempInput != "" && c.Input == stats.TempInput && c.TempC >= 0 {
			peakStr = fmt.Sprintf("  %s[%.0f°C / %.0f°C]%s",
				ansiDim, stats.MinTemp, stats.PeakTemp, ansiReset)
		}
		if c.Limit != "" {
			fmt.Fprintf(b, "  %s%-14s%s %s%s%s  %s%s%s%s\n",
				ansiDim, c.Label+":", ansiReset,
				tc, c.Temp, ansiReset,
				ansiDim, c.Limit, ansiReset,
				peakStr)
		} else {
			fmt.Fprintf(b, "  %s%-14s%s %s%s%s%s\n",
				ansiDim, c.Label+":", ansiReset,
				tc, c.Temp, ansiReset,
				peakStr)
		}
	}

	writeOrderedCoreGroups(b, cores, width, topo)
}

func writeOrderedCoreGroups(b *strings.Builder, cores []CoreStatus, width int, topo CoreTopology) {
	start := 0
	for start < len(cores) && cores[start].IsPackage {
		start++
	}
	cores = cores[start:]
	if len(cores) == 0 {
		return
	}
	if !topo.Hybrid {
		writeCoreRows(b, cores, width)
		return
	}
	performance, efficiency := "P-Cores", "E-Cores"
	if topo.Vendor == "AMD" {
		performance, efficiency = "Preferred Cores", "Non-preferred Cores"
	}
	for len(cores) > 0 {
		class := topo.Classes[cores[0].coreID]
		title := "Other Cores"
		switch class {
		case CoreClassPerformance:
			title = performance
		case CoreClassEfficiency:
			title = efficiency
		}
		split := 1
		for split < len(cores) && topo.Classes[cores[split].coreID] == class {
			split++
		}
		writeCoreGroup(b, title, cores[:split], width)
		cores = cores[split:]
	}
}

func writeCoreGroup(b *strings.Builder, title string, cores []CoreStatus, width int) {
	if len(cores) == 0 {
		return
	}
	fmt.Fprintf(b, "  %s%s%s\n", ansiDim, title, ansiReset)
	writeCoreRows(b, cores, width)
}

func coreEntryWidth(c CoreStatus) int {
	// Match the padded label, frequency, usage, and temperature in writeCoreEntry.
	w := 2 + max(9, len(c.Label)+1) + 1 + max(10, len(c.Freq)) + 1 + 5 + 1 + 8
	if c.CoreLimit != "" {
		w += 1 + len(c.CoreLimit)
	}
	return w
}

func writeCoreRows(b *strings.Builder, cores []CoreStatus, width int) {
	maxW := 0
	for _, c := range cores {
		if w := coreEntryWidth(c); w > maxW {
			maxW = w
		}
	}
	gap := 4
	cols := min(max(1, (width+gap)/(maxW+gap)), len(cores))
	rows := (len(cores) + cols - 1) / cols
	for r := range rows {
		for c := range cols {
			idx := r + c*rows
			if idx >= len(cores) {
				break
			}
			if c > 0 {
				b.WriteString("    ")
			}
			writeCoreEntry(b, cores[idx])
		}
		b.WriteByte('\n')
	}
}

func writeCoreEntry(b *strings.Builder, c CoreStatus) {
	tc := tempColor(c.TempC, c.HotC)
	freq := c.Freq
	if freq == "" {
		freq = "---"
	}
	usage := "  ---"
	if c.Usage >= 0 {
		uc := ansiGreen
		if c.Usage >= 80 {
			uc = ansiRed
		} else if c.Usage >= 50 {
			uc = ansiYellow
		}
		usage = fmt.Sprintf("%s%4.0f%%%s", uc, c.Usage, ansiReset)
	}
	fmt.Fprintf(b, "  %s%-9s%s %s%-10s%s %s %s%-8s%s",
		ansiDim, c.Label+":", ansiReset,
		ansiDefault, freq, ansiReset,
		usage,
		tc, c.Temp, ansiReset)
	if c.CoreLimit != "" {
		fmt.Fprintf(b, " %s%s%s", ansiDim, c.CoreLimit, ansiReset)
	}
}

func writeThrottleField(b *strings.Builder, label, value string, session int64) {
	color := ansiDefault
	if v, err := strconv.ParseInt(value, 10, 64); err == nil && v > 0 {
		color = ansiRed
	}
	if session > 0 {
		value += fmt.Sprintf(" (+%d this session)", session)
	}
	fmt.Fprintf(b, "  %s%-18s%s %s%s%s\n", ansiDim, label+":", ansiReset, color, value, ansiReset)
}

func tempColor(c, hot float64) string {
	if hot <= 0 {
		hot = defaultHotC
	}
	switch {
	case c < 0:
		return ansiDefault
	case c < hot-20:
		return ansiGreen
	case c < hot:
		return ansiYellow
	default:
		return ansiRed
	}
}

func printSessionSummary(s SessionStats) {
	duration := time.Since(s.StartTime)
	mins := int(duration.Minutes())
	secs := int(duration.Seconds()) % 60

	fmt.Printf("\n%s-- Session Summary --%s\n", ansiBold, ansiReset)
	writeSummaryField("Duration:", fmt.Sprintf("%dm%ds (%d samples)", mins, secs, s.Samples))

	if s.CPUSamples > 0 {
		avgCPU := s.TotalCPU / float64(s.CPUSamples)
		writeSummaryField("CPU Usage:", fmt.Sprintf("avg %.1f%%  peak %.1f%%", avgCPU, s.PeakCPU))
	}

	if s.FreqSamples > 0 {
		avgFreq := s.TotalFreq / s.FreqSamples
		writeSummaryField(
			"CPU Freq:",
			fmt.Sprintf("avg %s  peak %s", formatFreq(avgFreq), formatFreq(s.PeakFreq)),
		)
	}

	if s.TempInput != "" {
		writeSummaryField(
			"Temperature:",
			fmt.Sprintf("min %.0f°C  peak %.0f°C", s.MinTemp, s.PeakTemp),
		)
	}

	if s.PowerDuration > 0 {
		avgPower := s.TotalEnergyJ / s.PowerDuration.Seconds()
		writeSummaryField("Power:", fmt.Sprintf("avg %.1f W  peak %.1f W", avgPower, s.PeakPower))
	}

	if s.FanSamples > 0 {
		avgFan := s.TotalFan / s.FanSamples
		writeSummaryField("Fan Speed:", fmt.Sprintf("avg %d RPM  peak %d RPM", avgFan, s.PeakFan))
	}

	fmt.Println()
}

func writeSummaryField(label, value string) {
	fmt.Printf("  %s%-14s%s %s\n", ansiDim, label, ansiReset, value)
}
