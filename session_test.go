package main

import (
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

func TestUpdateStatsFreqAndFan(t *testing.T) {
	m := &Monitor{}

	m.updateStats(50, nil, PowerReading{}, 2400000, 1500)
	m.updateStats(80, nil, PowerReading{}, 4200000, 1800)

	if m.stats.FreqSamples != 2 || m.stats.TotalFreq != 6600000 || m.stats.PeakFreq != 4200000 {
		t.Errorf("freq stats = %d samples, %d total, %d peak; want 2, 6600000, 4200000",
			m.stats.FreqSamples, m.stats.TotalFreq, m.stats.PeakFreq)
	}
	if m.stats.FanSamples != 2 || m.stats.TotalFan != 3300 || m.stats.PeakFan != 1800 {
		t.Errorf("fan stats = %d samples, %d total, %d peak; want 2, 3300, 1800",
			m.stats.FanSamples, m.stats.TotalFan, m.stats.PeakFan)
	}

	// Zero frequency and negative fan speed mean "no data this sample".
	m.updateStats(10, nil, PowerReading{}, 0, -1)
	if m.stats.FreqSamples != 2 || m.stats.FanSamples != 2 {
		t.Errorf("zero values must be skipped, got freq=%d fan=%d",
			m.stats.FreqSamples, m.stats.FanSamples)
	}
	if m.stats.Samples != 3 {
		t.Errorf("Samples = %d, want 3 (all samples count)", m.stats.Samples)
	}
}

func TestUpdateStatsCPUValidSamples(t *testing.T) {
	m := &Monitor{stats: SessionStats{StartTime: time.Now()}}
	for _, usage := range []float64{-1, 40, -1, 80, 0} {
		m.updateStats(usage, nil, PowerReading{}, 0, -1)
	}
	if m.stats.Samples != 5 || m.stats.CPUSamples != 3 ||
		m.stats.TotalCPU != 120 || m.stats.PeakCPU != 80 {
		t.Fatalf("CPU stats = %+v, want 5 ticks, 3 valid samples, 120 total, 80 peak", m.stats)
	}
	out := captureStdout(t, func() { printSessionSummary(m.stats) })
	if !strings.Contains(out, "avg 40.0%  peak 80.0%") {
		t.Errorf("CPU average includes unavailable readings:\n%s", out)
	}
}

func TestUpdateStatsMissingCPU(t *testing.T) {
	m := &Monitor{stats: SessionStats{StartTime: time.Now()}}
	m.updateStats(-1, nil, PowerReading{}, 0, -1)
	out := captureStdout(t, func() { printSessionSummary(m.stats) })
	if strings.Contains(out, "CPU Usage:") {
		t.Errorf("summary reports unavailable CPU readings:\n%s", out)
	}
}

func TestSessionPowerMeanUsesMeasuredEnergyAndTime(t *testing.T) {
	start := time.Unix(100, 0)
	m := &Monitor{stats: SessionStats{StartTime: time.Now()}}
	rapl := raplState{zones: []RAPLZone{{
		Name: formatRAPLName("package-2"), EnergyPath: "/package", prevTime: start,
	}}}
	fr := mkMock(map[string]string{})
	for _, sample := range []struct {
		seconds time.Duration
		energy  string
	}{
		{1, "10000000"},
		{2, "invalid"},
		{3, "-1"},
		{4, "50000000"},
		{5, ""},
	} {
		fr.files["/package"] = sample.energy
		power := rapl.readAt(fr, start.Add(sample.seconds*time.Second))
		m.updateStats(-1, nil, power, 0, -1)
	}
	if m.stats.TotalEnergyJ != 50 || m.stats.PowerDuration != 4*time.Second {
		t.Fatalf("power totals = %+v, want 50 J over 4 s", m.stats)
	}
	out := captureStdout(t, func() { printSessionSummary(m.stats) })
	if !strings.Contains(out, "avg 12.5 W  peak 13.3 W") {
		t.Fatalf("power summary must use 50 J / 4 s, not mean sample watts:\n%s", out)
	}
}

func TestSessionPowerKeepsOnePackage(t *testing.T) {
	for _, selected := range []string{"/package0", "/package1"} {
		t.Run(selected, func(t *testing.T) {
			start := time.Unix(100, 0)
			m := &Monitor{stats: SessionStats{StartTime: time.Now()}}
			rapl := raplState{zones: []RAPLZone{
				{Name: "Package", EnergyPath: "/package0", prevTime: start},
				{Name: "Package", EnergyPath: "/package1", prevTime: start},
			}}
			other := "/package1"
			if selected == other {
				other = "/package0"
			}
			fr := mkMock(map[string]string{selected: "10000000"})
			m.updateStats(-1, nil, rapl.readAt(fr, start.Add(time.Second)), 0, -1)

			delete(fr.files, selected)
			fr.files[other] = "200000000"
			m.updateStats(-1, nil, rapl.readAt(fr, start.Add(2*time.Second)), 0, -1)
			out := captureStdout(t, func() { printSessionSummary(m.stats) })
			if !strings.Contains(out, "avg 10.0 W  peak 10.0 W") {
				t.Fatalf("failed package switched the session to another socket:\n%s", out)
			}

			fr.files[selected] = "30000000"
			fr.files[other] = "300000000"
			m.updateStats(-1, nil, rapl.readAt(fr, start.Add(3*time.Second)), 0, -1)
			out = captureStdout(t, func() { printSessionSummary(m.stats) })
			if !strings.Contains(out, "avg 10.0 W  peak 10.0 W") {
				t.Fatalf("recovered package did not retain its session identity:\n%s", out)
			}
			if m.stats.PowerInput != selected || m.stats.TotalEnergyJ != 30 ||
				m.stats.PowerDuration != 3*time.Second {
				t.Fatalf("power totals = %+v, want only selected package %s", m.stats, selected)
			}
		})
	}
}

func TestSessionPowerZeroEnergyIsMeasured(t *testing.T) {
	start := time.Unix(100, 0)
	m := &Monitor{stats: SessionStats{StartTime: time.Now()}}
	rapl := raplState{zones: []RAPLZone{{
		Name: "Package", EnergyPath: "/package", prevTime: start,
	}}}
	fr := mkMock(map[string]string{"/package": "0"})
	m.updateStats(-1, nil, rapl.readAt(fr, start.Add(time.Second)), 0, -1)
	out := captureStdout(t, func() { printSessionSummary(m.stats) })
	if !strings.Contains(out, "avg 0.0 W  peak 0.0 W") {
		t.Fatalf("zero energy interval must be included in power summary:\n%s", out)
	}
}

func TestSessionPowerOmitsUnmeasuredIntervals(t *testing.T) {
	for _, zone := range []PowerZone{
		{Name: "Cores", EnergyPath: "/cores", EnergyJ: 1, Elapsed: time.Second},
		{Name: "Package", EnergyJ: 1, Elapsed: time.Second},
		{Name: "Package", EnergyPath: "/package", EnergyJ: 1},
		{Name: "Package", EnergyPath: "/package", EnergyJ: 1, Elapsed: -time.Second},
		{Name: "Package", EnergyPath: "/package", EnergyJ: -1, Elapsed: time.Second},
	} {
		m := &Monitor{stats: SessionStats{StartTime: time.Now()}}
		m.updateStats(-1, nil, PowerReading{Available: true, Zones: []PowerZone{zone}}, 0, -1)
		if m.stats.PowerInput != "" || m.stats.PowerDuration != 0 || m.stats.TotalEnergyJ != 0 {
			t.Fatalf("unmeasured interval %+v changed power totals: %+v", zone, m.stats)
		}
		out := captureStdout(t, func() { printSessionSummary(m.stats) })
		if strings.Contains(out, "Power:") {
			t.Fatalf("summary reports unmeasured interval %+v:\n%s", zone, out)
		}
	}
}

func TestUpdateStatsTemperatureChannel(t *testing.T) {
	fr := mkMock(map[string]string{})
	temps := []HwmonTemp{
		{Input: "hwmon0/temp1_input", LabelName: "Package", coreID: -1},
		{Input: "hwmon0/temp2_input", LabelName: "Package", coreID: -1},
	}
	m := &Monitor{stats: SessionStats{StartTime: time.Now()}}
	prepareThermalOrder(temps, &m.topology)
	m.updateStats(-1, nil, PowerReading{}, 0, -1)
	m.updateStats(-1, []CoreStatus{{IsPackage: true, TempC: -1}}, PowerReading{}, 0, -1)
	m.updateStats(-1, []CoreStatus{{TempC: 50}}, PowerReading{}, 0, -1)
	out := captureStdout(t, func() { printSessionSummary(m.stats) })
	if strings.Contains(out, "Temperature:") {
		t.Fatalf("summary reports unavailable package temperature:\n%s", out)
	}

	tests := []struct {
		name     string
		first    string
		second   string
		wantMin  float64
		wantPeak float64
		history  string
	}{
		{"first valid channel", "", "40000", 40, 40, "+40.0°C"},
		{"selected channel missing", "10000", "", 40, 40, ""},
		{"selected channel invalid", "10000", "-1000", 40, 40, ""},
		{"both channels present", "99000", "45000", 40, 45, "+45.0°C"},
		{"zero temperature", "99000", "0", 0, 45, "+0.0°C"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fr.files[temps[0].Input] = tt.first
			fr.files[temps[1].Input] = tt.second
			cores, err := readThermalFromHwmon(fr, temps, nil, nil, &m.coreBuf)
			if err != nil {
				t.Fatalf("read thermal: %v", err)
			}
			m.updateStats(-1, cores, PowerReading{}, 0, -1)
			if m.stats.MinTemp != tt.wantMin || m.stats.PeakTemp != tt.wantPeak {
				t.Errorf("temperature history = %.0f/%.0f, want %.0f/%.0f",
					m.stats.MinTemp, m.stats.PeakTemp, tt.wantMin, tt.wantPeak)
			}
			var b strings.Builder
			writeCoreGrid(&b, cores, m.stats, 80, CoreTopology{})
			found := false
			for line := range strings.SplitSeq(b.String(), "\n") {
				if !strings.Contains(line, "°C /") {
					continue
				}
				if tt.history == "" || !strings.Contains(line, tt.history) || found {
					t.Errorf("history shown on wrong channel: %q", line)
				}
				found = true
			}
			if found != (tt.history != "") {
				t.Errorf("history presence = %t, want %t:\n%s", found, tt.history != "", b.String())
			}
		})
	}
	if m.stats.TempInput != temps[1].Input {
		t.Errorf("temperature source = %q, want %q", m.stats.TempInput, temps[1].Input)
	}
}

func TestPrintSessionSummaryZeroTemperature(t *testing.T) {
	m := &Monitor{stats: SessionStats{StartTime: time.Now()}}
	fr := mkMock(map[string]string{"temp1_input": "0"})
	temps := []HwmonTemp{{Input: "temp1_input", LabelName: "Package", coreID: -1}}
	prepareThermalOrder(temps, &m.topology)
	cores, err := readThermalFromHwmon(fr, temps, nil, nil, &m.coreBuf)
	if err != nil {
		t.Fatalf("read thermal: %v", err)
	}
	m.updateStats(-1, cores, PowerReading{}, 0, -1)
	out := captureStdout(t, func() { printSessionSummary(m.stats) })
	if !strings.Contains(out, "min 0°C  peak 0°C") {
		t.Errorf("summary omits valid zero temperature:\n%s", out)
	}
}

func TestCollectFanSummaryRejectsInvalidReadings(t *testing.T) {
	for _, source := range []string{"thinkpad", "hwmon"} {
		t.Run(source, func(t *testing.T) {
			fr := mkMock(map[string]string{"hwmon0/name": "thinkpad"})
			m := Monitor{
				fr: fr, thinkpadFan: source == "thinkpad",
				coreFreqBuf: make(map[int]string), curCoreBuf: make(map[int]CPUTimes),
				coreDeltaBuf: make(map[int]cpuDelta), coreUsageBuf: make(map[int]float64),
				fanLabels: make(map[string]string),
			}
			if source == "hwmon" {
				m.fanFiles = []string{"hwmon0/fan1_input"}
			}
			for _, reading := range []string{"3000", "65535", "0", "junk", "-1", "6000"} {
				fr.files[thinkpadFanPath] = "status: enabled\nspeed: " + reading + "\nlevel: auto\n"
				fr.files["hwmon0/fan1_input"] = reading
				metrics := m.collect()
				if strings.Contains(metrics.FanStatus, "65535") {
					t.Errorf("invalid reading displayed: %q", metrics.FanStatus)
				}
			}
			delete(fr.files, thinkpadFanPath)
			delete(fr.files, "hwmon0/fan1_input")
			metrics := m.collect()
			if metrics.FanStatus != "N/A" {
				t.Errorf("failed reading status = %q, want N/A", metrics.FanStatus)
			}
			if m.stats.FanSamples != 3 || m.stats.TotalFan != 9000 || m.stats.PeakFan != 6000 {
				t.Fatalf("fan stats = %d samples, %d total, %d peak; want 3, 9000, 6000",
					m.stats.FanSamples, m.stats.TotalFan, m.stats.PeakFan)
			}
			out := captureStdout(t, func() { printSessionSummary(m.stats) })
			if !strings.Contains(out, "avg 3000 RPM  peak 6000 RPM") {
				t.Errorf("incorrect fan summary: %s", out)
			}
		})
	}
}

func TestPrintSessionSummaryIncludesFreqAndFan(t *testing.T) {
	// 2 min session, 120 samples at 1s.
	s := SessionStats{
		StartTime:   time.Now().Add(-2 * time.Minute),
		Samples:     120,
		CPUSamples:  120,
		TotalCPU:    6000,
		PeakCPU:     90,
		TotalFreq:   3000000 * 120,
		FreqSamples: 120,
		PeakFreq:    4300000,
		TotalFan:    2500 * 120,
		FanSamples:  120,
		PeakFan:     3400,
	}

	out := captureStdout(t, func() { printSessionSummary(s) })

	for _, want := range []string{
		"-- Session Summary --",
		"2m0s (120 samples)",
		"avg 50.0%  peak 90.0%",
		"avg 3.0 GHz  peak 4.3 GHz",
		"avg 2500 RPM  peak 3400 RPM",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("printSessionSummary() missing %q in:\n%s", want, out)
		}
	}
}

func TestPrintSessionSummaryOmitsFreqAndFanWithoutSamples(t *testing.T) {
	s := SessionStats{
		StartTime: time.Now(),
		Samples:   1,
		TotalCPU:  10,
	}

	out := captureStdout(t, func() { printSessionSummary(s) })

	for _, absent := range []string{"CPU Freq:", "Fan Speed:"} {
		if strings.Contains(out, absent) {
			t.Errorf("printSessionSummary() should not contain %q in:\n%s", absent, out)
		}
	}
}

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	orig := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	os.Stdout = w
	defer func() { os.Stdout = orig }()

	fn()
	if err := w.Close(); err != nil {
		t.Fatalf("close pipe: %v", err)
	}
	data, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read pipe: %v", err)
	}
	return string(data)
}
