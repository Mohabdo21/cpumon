package main

import (
	"os"
	"testing"
	"time"
)

// raplMaxTest is a real Intel RAPL max_energy_range_uj.
const raplMaxTest = 262143328850

func TestFormatRAPLName(t *testing.T) {
	for name, want := range map[string]string{
		"package-0": "Package", "package-1": "Package", "package-2": "Package",
		"package-17": "Package", "PACKAGE-2": "Package",
		"core": "Cores", "uncore": "Uncore", "dram": "DRAM", "psys": "Platform",
		"Package": "Package", "custom": "custom", "": "",
		"package-": "package-", "package-x": "package-x", "package--2": "package--2",
		"package-+2": "package-+2", "package-2-other": "package-2-other",
	} {
		if got := formatRAPLName(name); got != want {
			t.Errorf("formatRAPLName(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestEnergyDelta(t *testing.T) {
	tests := []struct {
		name string
		cur  int64
		prev int64
		max  int64
		want int64
	}{
		{"normal increase", 200, 100, raplMaxTest, 100},
		{"wrap at hardware range", 5, raplMaxTest - 1, raplMaxTest, 6},
		{"wrap at 32-bit range", 5, (1 << 32) - 1, 1 << 32, 6},
		{"invalid range falls back to 32-bit", 5, (1 << 32) - 1, 0, 6},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := energyDelta(tt.cur, tt.prev, tt.max); got != tt.want {
				t.Fatalf(
					"energyDelta(%d, %d, %d) = %d, want %d",
					tt.cur, tt.prev, tt.max, got, tt.want,
				)
			}
		})
	}
}

func TestRAPLFirstSuccessNeedsBaseline(t *testing.T) {
	for _, initial := range []string{"", "invalid", "-1"} {
		t.Run(initial, func(t *testing.T) {
			fr := mkMock(map[string]string{"/energy_uj": initial})
			s := raplState{zones: []RAPLZone{{Name: "Package", EnergyPath: "/energy_uj"}}}
			got := s.readAt(fr, time.Unix(99, 0))
			if !got.Available || len(got.Zones) != 0 {
				t.Fatalf("invalid first read = %+v, want available without watts", got)
			}
			fr.files["/energy_uj"] = "1000000000"

			got = s.readAt(fr, time.Unix(100, 0))
			if !got.Available || len(got.Zones) != 0 {
				t.Fatalf("first successful read = %+v, want available without watts", got)
			}
			fr.files["/energy_uj"] = "1010000000"
			got = s.readAt(fr, time.Unix(101, 0))
			if len(got.Zones) != 1 || got.Zones[0].Watts != 10 {
				t.Fatalf("second successful read = %+v, want 10 W", got)
			}
		})
	}
}

func TestRAPLRejectsInvalidEnergy(t *testing.T) {
	for _, value := range []string{"", "invalid", "-1"} {
		t.Run(value, func(t *testing.T) {
			fr := mkMock(map[string]string{"/energy_uj": value})
			s := raplState{zones: []RAPLZone{{
				Name: "Package", EnergyPath: "/energy_uj", prevUJ: 100, prevTime: time.Unix(100, 0),
			}}}
			got := s.Read(fr)
			if !got.Available || len(got.Zones) != 0 {
				t.Fatalf("invalid energy read = %+v, want available without watts", got)
			}
		})
	}
}

func TestRAPLRecoveryUsesEachZonesElapsedTime(t *testing.T) {
	failures := []struct {
		name  string
		value string
		err   error
	}{
		{name: "read error", err: os.ErrPermission},
		{name: "invalid", value: "invalid"},
		{name: "negative", value: "-1"},
	}
	for _, failure := range failures {
		t.Run(failure.name, func(t *testing.T) {
			start := time.Unix(100, 0)
			zones := []RAPLZone{
				{Name: "Package", EnergyPath: "/package", prevTime: start},
				{Name: "Cores", EnergyPath: "/cores", prevTime: start},
			}
			fr := mkMock(map[string]string{})
			s := raplState{zones: zones}
			for i, coreEnergy := range []string{"1000000", "2000000"} {
				fr.files["/package"] = failure.value
				fr.files["/cores"] = coreEnergy
				fr.errs["/package"] = failure.err
				got := s.readAt(fr, start.Add(time.Duration(i+1)*time.Second))
				if !got.Available || len(got.Zones) != 1 || got.Zones[0].Name != "Cores" {
					t.Fatalf("failed zone sample %d = %+v, want only Cores", i+1, got)
				}
				if got.Zones[0].Watts != 1 {
					t.Fatalf("Cores sample %d = %v W, want 1 W", i+1, got.Zones[0].Watts)
				}
			}
			delete(fr.errs, "/package")
			fr.files["/package"] = "30000000"
			fr.files["/cores"] = "3000000"
			got := s.readAt(fr, start.Add(3*time.Second))
			if len(got.Zones) != 2 || got.Zones[0].Watts != 10 || got.Zones[1].Watts != 1 {
				t.Fatalf("recovery = %+v, want Package 10 W and Cores 1 W", got)
			}
			fr.files["/package"] = "40000000"
			got = s.readAt(fr, start.Add(4*time.Second))
			if len(got.Zones) != 2 || got.Zones[0].Watts != 10 {
				t.Fatalf("sample after recovery = %+v, want Package 10 W", got)
			}
		})
	}
}

func TestRAPLReusesDiscoveryBaseline(t *testing.T) {
	start := time.Unix(100, 0)
	zones := []RAPLZone{{
		Name: "Package", EnergyPath: "/energy_uj",
		prevUJ: 10000000, prevTime: start,
	}}
	fr := mkMock(map[string]string{})
	s := raplState{zones: zones}
	fr.files["/energy_uj"] = "20000000"
	got := s.readAt(fr, start.Add(time.Second))
	if len(got.Zones) != 1 || got.Zones[0].Watts != 10 {
		t.Fatalf("first sample = %+v, want 10 W from discovery baseline", got)
	}
}

func TestRAPLNonpositiveElapsedTimePreservesBaseline(t *testing.T) {
	start := time.Unix(100, 0)
	s := raplState{zones: []RAPLZone{{
		Name: "Package", EnergyPath: "/energy_uj", prevTime: start,
	}}}
	fr := mkMock(map[string]string{"/energy_uj": "5000000"})
	for _, now := range []time.Time{start, start.Add(-time.Second)} {
		got := s.readAt(fr, now)
		if !got.Available || len(got.Zones) != 0 {
			t.Fatalf("nonpositive interval = %+v, want no watts", got)
		}
	}
	fr.files["/energy_uj"] = "10000000"
	got := s.readAt(fr, start.Add(time.Second))
	if len(got.Zones) != 1 || got.Zones[0].Watts != 10 {
		t.Fatalf("positive interval = %+v, want 10 W from unchanged baseline", got)
	}
}

func TestRAPLNoZonesUnavailable(t *testing.T) {
	s := raplState{}
	got := s.Read(mkMock(nil))
	if got.Available || len(got.Zones) != 0 {
		t.Fatalf("no zones = %+v, want unavailable", got)
	}
}

// TestReadWrapDoesNotProduceNegativeWatts guards the wrap delta against negative watts.
func TestReadWrapDoesNotProduceNegativeWatts(t *testing.T) {
	s := raplState{
		zones: []RAPLZone{{
			Name: "Package", EnergyPath: "/energy_uj", MaxRangeUJ: raplMaxTest,
			prevUJ: raplMaxTest - 1, prevTime: time.Unix(100, 0),
		}},
	}
	fr := mkMock(map[string]string{"/energy_uj": "5"})

	r := s.readAt(fr, time.Unix(101, 0))
	if len(r.Zones) != 1 {
		t.Fatalf("got %d zones, want 1", len(r.Zones))
	}
	if r.Zones[0].Watts != 0.000006 {
		t.Fatalf("watts = %v, want 0.000006 after wrap at %d", r.Zones[0].Watts, raplMaxTest)
	}
}
