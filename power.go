package main

import (
	"path/filepath"
	"strings"
	"time"
)

type RAPLZone struct {
	Name       string
	Package    string // set only when the system has several packages
	EnergyPath string
	MaxRangeUJ int64
	prevUJ     int64
	prevTime   time.Time
}

type PowerReading struct {
	Available bool
	Zones     []PowerZone
}

type PowerZone struct {
	Name       string
	Package    string
	Watts      float64
	EnergyPath string
	EnergyJ    float64
	Elapsed    time.Duration
}

type raplState struct {
	zones []RAPLZone
}

func discoverRAPL(fr FileReader) []RAPLZone {
	matches, _ := filepath.Glob("/sys/class/powercap/intel-rapl:*/energy_uj")
	if len(matches) == 0 {
		matches, _ = filepath.Glob("/sys/class/powercap/intel-rapl/intel-rapl:*/energy_uj")
	}
	return readRAPLZones(fr, matches)
}

func readRAPLZones(fr FileReader, matches []string) []RAPLZone {
	if len(matches) == 0 {
		return nil
	}

	zones := make([]RAPLZone, 0, len(matches))
	packages := make(map[string]bool)
	for _, ePath := range matches {
		dir := filepath.Dir(ePath)
		name, err := fr.Read(filepath.Join(dir, "name"))
		if err != nil || name == "" {
			continue
		}
		energy, ok := readInt(fr, ePath)
		if !ok || energy < 0 {
			continue
		}
		now := time.Now()
		pkg := raplPackage(fr, dir)
		if pkg != "" {
			packages[pkg] = true
		}
		zones = append(zones, RAPLZone{
			Name:       formatRAPLName(name),
			Package:    pkg,
			EnergyPath: ePath,
			MaxRangeUJ: readMaxEnergyRange(fr, dir),
			prevUJ:     energy,
			prevTime:   now,
		})
	}
	if len(packages) < 2 {
		for i := range zones {
			zones[i].Package = ""
		}
	}
	return zones
}

// raplPackage returns the package ID of a zone: intel-rapl:1:0 is a subzone of intel-rapl:1,
// whose name is package-<id>.
func raplPackage(fr FileReader, dir string) string {
	parts := strings.SplitN(filepath.Base(dir), ":", 3)
	if len(parts) < 2 {
		return ""
	}
	name, err := fr.Read(filepath.Join(filepath.Dir(dir), parts[0]+":"+parts[1], "name"))
	if err != nil {
		return ""
	}
	id, ok := strings.CutPrefix(strings.ToLower(name), "package-")
	if !ok {
		return ""
	}
	return id
}

// readMaxEnergyRange returns the counter wrap width in uJ, defaulting to 32-bit.
func readMaxEnergyRange(fr FileReader, dir string) int64 {
	if v, ok := readInt(fr, filepath.Join(dir, "max_energy_range_uj")); ok && v > 0 {
		return v
	}
	return 1 << 32
}

// energyDelta returns the forward energy delta, correcting for counter wraparound.
func energyDelta(cur, prev, maxRange int64) int64 {
	delta := cur - prev
	if delta < 0 {
		if maxRange <= 0 {
			maxRange = 1 << 32
		}
		delta = ((delta % maxRange) + maxRange) % maxRange
	}
	return delta
}

func formatRAPLName(name string) string {
	lower := strings.ToLower(name)
	if suffix, ok := strings.CutPrefix(lower, "package-"); ok && suffix != "" {
		for _, digit := range suffix {
			if digit < '0' || digit > '9' {
				return name
			}
		}
		return "Package"
	}
	switch lower {
	case "core":
		return "Cores"
	case "uncore":
		return "Uncore"
	case "dram":
		return "DRAM"
	case "psys":
		return "Platform"
	default:
		return name
	}
}

func (s *raplState) Read(fr FileReader) PowerReading {
	return s.readAt(fr, time.Now())
}

func (s *raplState) readAt(fr FileReader, now time.Time) PowerReading {
	if len(s.zones) == 0 {
		return PowerReading{}
	}

	result := PowerReading{
		Available: true,
		Zones:     make([]PowerZone, 0, len(s.zones)),
	}

	for i := range s.zones {
		z := &s.zones[i]
		cur, ok := readInt(fr, z.EnergyPath)
		if !ok || cur < 0 {
			continue
		}

		if z.prevTime.IsZero() {
			z.prevUJ, z.prevTime = cur, now
			continue
		}
		dt := now.Sub(z.prevTime)
		if dt <= 0 {
			continue
		}

		delta := energyDelta(cur, z.prevUJ, z.MaxRangeUJ)
		energyJ := float64(delta) / 1e6
		watts := energyJ / dt.Seconds()
		z.prevUJ, z.prevTime = cur, now

		result.Zones = append(result.Zones, PowerZone{
			Name:       z.Name,
			Package:    z.Package,
			Watts:      watts,
			EnergyPath: z.EnergyPath,
			EnergyJ:    energyJ,
			Elapsed:    dt,
		})
	}

	return result
}
