package main

import (
	"strings"
	"testing"
	"time"
)

func TestGridFitsPackageQualifiedCoreLabels(t *testing.T) {
	cores := []CoreStatus{
		{Label: "Core 0 (package 0)", Temp: "+45.0°C"},
		{Label: "Core 0 (package 1)", Temp: "+46.0°C"},
	}
	var b strings.Builder
	writeCoreRows(&b, cores, 85)
	if strings.Count(b.String(), "\n") != 2 {
		t.Fatalf("package-qualified rows would wrap: %q", b.String())
	}
}

func TestTemperatureColorFollowsSensorLimits(t *testing.T) {
	for _, tt := range []struct {
		name        string
		high, crit  string
		yellow, red float64
	}{
		{"no limits", "", "", 60, 80},
		{"invalid limits", "0", "-1", 60, 80},
		{"high below critical", "80000", "100000", 60, 80},
		{"high equals critical", "100000", "100000", 70, 90},
		{"high only", "70000", "", 50, 70},
		{"critical only", "", "105000", 75, 95},
	} {
		t.Run(tt.name, func(t *testing.T) {
			fr := mkMock(map[string]string{"input": "50000", "max": tt.high, "crit": tt.crit})
			temps := []HwmonTemp{{Input: "input", LabelName: "Core 0", Max: "max", Crit: "crit"}}
			prepareThermalOrder(temps, &CoreTopology{})
			var buf []CoreStatus
			cores, err := readThermalFromHwmon(fr, temps, nil, nil, &buf)
			if err != nil {
				t.Fatal(err)
			}
			for temp, want := range map[float64]string{
				tt.yellow - 0.1: ansiGreen, tt.yellow: ansiYellow,
				tt.red - 0.1: ansiYellow, tt.red: ansiRed, -1: ansiDefault,
			} {
				if got := tempColor(temp, cores[0].HotC); got != want {
					t.Errorf("color at %.1f = %q, want %q", temp, got, want)
				}
			}
		})
	}
}

func TestRenderFullMetrics(t *testing.T) {
	m := Metrics{
		DeviceModel: "ThinkPad X1",
		CPUModel:    "Intel Core i7",
		Kernel:      "6.12.0",
		Uptime:      "2 days, 3 hours, 4 min",
		LoadAvg:     "0.45 0.50 0.39",
		Governor:    "powersave",
		EnergyBias:  "default",
		TurboBoost:  "Enabled",
		AvgFreq:     "3.4GHz",
		CPUUsage:    42.5,
		Throttle: ThrottleInfo{
			Available:        true,
			PackageCount:     "3",
			PackageTotalTime: "2 sec",
			PackageMaxTime:   "500 ms",
			CoreCount:        "7",
			CoreTotalTime:    "1 min 2 sec",
			CoreMaxTime:      "1000 ms",
		},
		Cores: []CoreStatus{
			{
				Label:     "Package",
				Temp:      "+65.0°C",
				Limit:     "(crit = +100.0°C)",
				TempC:     65,
				IsPackage: true,
			},
			{
				Label:     "Core 0",
				Freq:      "3.4GHz",
				Usage:     55.5,
				Temp:      "+55.0°C",
				CoreLimit: "H85/C100",
				TempC:     55,
			},
		},
		Power: PowerReading{
			Available: true,
			Zones: []PowerZone{
				{Name: "Package", Watts: 30.5},
				{Name: "Cores", Watts: 12.0},
			},
		},
		FanStatus: "fan1: 4200 RPM\nfan2: 3100 RPM",
		Stats: SessionStats{
			PeakCPU:   88.8,
			PeakTemp:  90,
			MinTemp:   40,
			Samples:   10,
			StartTime: time.Now(),
		},
		Topology: CoreTopology{
			Hybrid: true, Vendor: "Intel",
			Classes: map[int]CoreClass{0: CoreClassPerformance},
		},
	}

	out := render(m, time.Second)

	for _, want := range []string{
		"-- System Information --",
		"ThinkPad X1",
		"Intel Core i7",
		"6.12.0",
		"2 days, 3 hours, 4 min",
		"0.45 0.50 0.39",
		"-- CPU Performance --",
		"powersave",
		"default",
		"Enabled",
		"3.4GHz",
		"42.5%",
		"peak: 88.8%",
		"-- Power Consumption --",
		"Package:",
		"30.5 W",
		"Cores:",
		"-- CPU Status [1P + 0E (hybrid)] --",
		"+65.0°C",
		"(crit = +100.0°C)",
		"56%",
		"H85/C100",
		"-- Thermal Throttling (worst CPU since boot) --",
		"Pkg Events",
		"3",
		"Core Total Time",
		"1 min 2 sec",
		"-- Fan Status --",
		"fan1: 4200 RPM",
		"fan2: 3100 RPM",
		"Refreshing every",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("render() missing %q in:\n%s", want, out)
		}
	}
}

func TestRenderMinimalMetrics(t *testing.T) {
	m := Metrics{
		DeviceModel: "VM",
		CPUModel:    "Virtual CPU",
		Kernel:      "6.12.0",
		Uptime:      "5 min",
		Governor:    "N/A",
		EnergyBias:  "N/A",
		TurboBoost:  "N/A",
		AvgFreq:     "N/A",
		LoadAvg:     "N/A",
	}

	out := render(m, time.Second)

	for _, want := range []string{
		"-- System Information --",
		"VM",
		"Refreshing every",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("render() missing %q in:\n%s", want, out)
		}
	}

	for _, absent := range []string{
		"Load Avg",
		"-- CPU Performance --",
		"-- Power Consumption --",
		"-- CPU Status --",
		"-- Thermal Throttling (worst CPU since boot) --",
		"-- Fan Status --",
	} {
		if strings.Contains(out, absent) {
			t.Errorf("render() should not contain %q in:\n%s", absent, out)
		}
	}
}

func TestRenderPowerWithoutPackageZone(t *testing.T) {
	m := Metrics{
		Power: PowerReading{
			Available: true,
			Zones:     []PowerZone{{Name: "DRAM", Watts: 4.2}},
		},
	}

	out := render(m, time.Second)

	if !strings.Contains(out, "DRAM:") || !strings.Contains(out, "4.2 W") {
		t.Errorf("render() power section wrong:\n%s", out)
	}
}
