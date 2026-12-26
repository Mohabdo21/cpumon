package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	minSampleWindow = 100 * time.Millisecond
	// The counters are cumulative, so reading them less often loses no events. The value is just
	// under 1s so that ticker jitter cannot skip a refresh at the default interval.
	throttleRefresh = 900 * time.Millisecond
)

type Monitor struct {
	fr           FileReader
	cpuModel     string
	deviceModel  string
	cpuFreqs     []CPUFreqInfo
	hwmonTemps   []HwmonTemp
	fanFiles     []string
	fanLabels    map[string]string
	thinkpadFan  bool
	throttle     throttleState
	throttleInfo ThrottleInfo
	throttleNext time.Time
	kernel       string
	prevStat     CPUTimes
	prevCore     map[int]CPUTimes
	curCoreBuf   map[int]CPUTimes
	coreDeltaBuf map[int]cpuDelta
	coreUsageBuf map[int]float64
	cpuCoreMap   map[int]int

	coreFreqBuf map[int]string
	coreBuf     []CoreStatus
	lineBuf     []string

	stats    SessionStats
	topology CoreTopology
	rapl     raplState
}

func NewMonitor() (*Monitor, error) {
	fr := sysFileReader{}

	cpuCoreMap, topology := discoverCPUCoreMap(fr, "/sys")
	cpuFreqs := discoverCPUTopology(cpuCoreMap)
	hwmonTemps := discoverCPUTemps(fr, "/sys")
	fanFiles := discoverFanFiles("/sys")
	thinkpadFan := fileExists(thinkpadFanPath)
	throttle := discoverThrottle(fr, cpuCoreMap)

	prevStat, prevCore := readProcStat(fr, nil)

	m := &Monitor{
		fr:           fr,
		cpuModel:     readCPUModel(fr),
		deviceModel:  readDeviceModel(fr),
		cpuFreqs:     cpuFreqs,
		hwmonTemps:   hwmonTemps,
		fanFiles:     fanFiles,
		fanLabels:    make(map[string]string, len(fanFiles)),
		thinkpadFan:  thinkpadFan,
		throttle:     throttle,
		kernel:       readOrNA(fr, kernelReleasePath),
		prevStat:     prevStat,
		prevCore:     prevCore,
		curCoreBuf:   make(map[int]CPUTimes, len(prevCore)),
		coreDeltaBuf: make(map[int]cpuDelta, len(prevCore)),
		coreUsageBuf: make(map[int]float64, len(prevCore)),
		cpuCoreMap:   cpuCoreMap,
		coreFreqBuf:  make(map[int]string, 32),
		coreBuf:      make([]CoreStatus, 0, 32),
		lineBuf:      make([]string, 0, 32),
	}

	m.topology = discoverCoreClasses(fr, m.cpuCoreMap, topology)
	prepareThermalOrder(m.hwmonTemps, &m.topology)
	m.hwmonTemps = addSensorlessCores(m.hwmonTemps, m.cpuCoreMap, &m.topology)

	m.rapl = raplState{zones: discoverRAPL(fr)}

	hasFreq := len(cpuFreqs) > 0
	hasThermal := len(hwmonTemps) > 0
	hasFan := thinkpadFan || len(fanFiles) > 0

	if !hasFreq && !hasThermal && !hasFan && len(throttle.dirs) == 0 {
		return nil, ErrNoMonitorData
	}

	return m, nil
}

func (m *Monitor) collect() Metrics {
	avgFreq, avgFreqKHZ := readFrequencies(m.fr, m.cpuFreqs, m.coreFreqBuf)

	cur, curCore := readProcStat(m.fr, m.curCoreBuf)
	usage := calcUsage(m.prevStat, cur)
	m.prevStat = cur
	coreUsage := calcPerCoreUsage(m.prevCore, curCore, m.cpuCoreMap, m.coreDeltaBuf, m.coreUsageBuf)
	m.curCoreBuf = m.prevCore
	m.prevCore = curCore

	cores, _ := readCPUThermal(
		m.fr,
		m.hwmonTemps,
		m.coreFreqBuf,
		coreUsage,
		&m.coreBuf,
	)
	fanStatus, fanRPM, _ := readFanStatus(m.fr, m.fanFiles, m.fanLabels, m.thinkpadFan, &m.lineBuf)
	power := m.rapl.Read(m.fr)

	if now := time.Now(); !now.Before(m.throttleNext) {
		m.throttleInfo = readThrottleInfo(m.fr, m.throttle)
		m.throttleNext = now.Add(throttleRefresh)
	}

	m.updateStats(usage, cores, power, avgFreqKHZ, fanRPM)

	return Metrics{
		DeviceModel: m.deviceModel,
		CPUModel:    m.cpuModel,
		Kernel:      m.kernel,
		Uptime:      readUptime(m.fr),
		LoadAvg:     readLoadAvg(m.fr),
		Governor:    readOrNA(m.fr, cpuGovernorPath),
		EnergyBias:  readOrNA(m.fr, cpuEnergyBiasPath),
		TurboBoost:  readTurboBoost(m.fr),
		AvgFreq:     avgFreq,
		CPUUsage:    usage,
		Cores:       cores,
		Throttle:    m.throttleInfo,
		FanStatus:   fanStatus,
		Power:       power,
		Stats:       m.stats,
		Topology:    m.topology,
	}
}

func (m *Monitor) updateStats(
	usage float64,
	cores []CoreStatus,
	power PowerReading,
	avgFreqKHZ int64,
	fanRPM int64,
) {
	if usage >= 0 {
		if usage > m.stats.PeakCPU {
			m.stats.PeakCPU = usage
		}
		m.stats.TotalCPU += usage
		m.stats.CPUSamples++
	}

	for _, c := range cores {
		if !c.IsPackage || c.TempC < 0 || c.Input == "" {
			continue
		}
		if m.stats.TempInput == "" {
			m.stats.TempInput = c.Input
			m.stats.PeakTemp = c.TempC
			m.stats.MinTemp = c.TempC
		}
		if c.Input != m.stats.TempInput {
			continue
		}
		m.stats.PeakTemp = max(m.stats.PeakTemp, c.TempC)
		m.stats.MinTemp = min(m.stats.MinTemp, c.TempC)
		break
	}

	m.accumPower(power)
	m.accumFreq(avgFreqKHZ)
	m.accumFan(fanRPM)

	m.stats.Samples++
}

func (m *Monitor) accumPower(power PowerReading) {
	if !power.Available {
		return
	}
	for _, z := range power.Zones {
		if z.Name != "Package" || z.EnergyPath == "" || z.Elapsed <= 0 || z.EnergyJ < 0 {
			continue
		}
		if m.stats.PowerInput == "" {
			m.stats.PowerInput = z.EnergyPath
		}
		if z.EnergyPath != m.stats.PowerInput {
			continue
		}
		m.stats.PeakPower = max(m.stats.PeakPower, z.Watts)
		m.stats.TotalEnergyJ += z.EnergyJ
		m.stats.PowerDuration += z.Elapsed
		break
	}
}

func (m *Monitor) accumFreq(kHz int64) {
	if kHz <= 0 {
		return
	}
	if kHz > m.stats.PeakFreq {
		m.stats.PeakFreq = kHz
	}
	m.stats.TotalFreq += kHz
	m.stats.FreqSamples++
}

func (m *Monitor) accumFan(rpm int64) {
	if rpm < 0 {
		return
	}
	if rpm > m.stats.PeakFan {
		m.stats.PeakFan = rpm
	}
	m.stats.TotalFan += rpm
	m.stats.FanSamples++
}

func (m *Monitor) Run(ctx context.Context, interval time.Duration) error {
	m.stats.StartTime = time.Now()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	scroll := make(chan int)
	stopKeys := watchKeys(ctx, cancel, scroll)
	defer stopKeys()

	winCh := make(chan os.Signal, 1)
	signal.Notify(winCh, syscall.SIGWINCH)
	defer signal.Stop(winCh)

	orig, rawErr := enableRawMode()
	if rawErr == nil {
		defer restoreTermMode(orig)
	}

	// The CPU and energy baselines were read moments ago; sampling now would record a false peak.
	select {
	case <-ctx.Done():
		return nil
	case <-time.After(minSampleWindow):
	}

	// Auto-wrap is off so that each line takes exactly one row.
	fmt.Print("\033[?1049h\033[?25l\033[?7l")
	defer func() { printSessionSummary(m.stats) }()
	defer fmt.Print("\033[?7h\033[?25h\033[?1049l")

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	last := m.collect()
	offset := display(last, interval, 0)

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			last = m.collect()
			offset = display(last, interval, offset)
		case <-winCh:
			offset = display(last, interval, offset)
		case lines := <-scroll:
			offset = display(last, interval, offset+lines)
		}
	}
}

// watchKeys cancels ctx on SIGINT/SIGTERM or q/Q/Ctrl+C, sends scroll steps, and returns signal cleanup.
func watchKeys(ctx context.Context, cancel context.CancelFunc, scroll chan<- int) func() {
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)

	keyCh := make(chan byte, 1)
	var wg sync.WaitGroup
	wg.Go(func() {
		select {
		case <-sigCh:
			cancel()
		case <-keyCh:
			cancel()
		case <-ctx.Done():
		}
	})
	// Don't join the key reader: closing stdin can't interrupt a blocked TTY read.
	stdin := os.Stdin
	go func() {
		var buf [1]byte
		var key, seq string
		for {
			n, err := stdin.Read(buf[:])
			if n == 1 {
				key, seq = nextKey(seq, buf[0])
				if key == "q" || key == "Q" || key == "\x03" {
					keyCh <- buf[0]
					return
				}
				if lines := scrollLines(key); lines != 0 {
					select {
					case scroll <- lines:
					case <-ctx.Done():
						return
					}
				}
			}
			if err != nil {
				return
			}
		}
	}()

	return func() {
		signal.Stop(sigCh)
		wg.Wait()
	}
}

// nextKey returns an empty key until an escape sequence is complete, so that the final
// byte of a function key (F2 is ESC O Q or ESC [ 1 ; 2 Q) is not taken for a letter.
func nextKey(seq string, b byte) (key, pending string) {
	switch {
	case b == 0x03:
		return "\x03", ""
	case b == 0x1b:
		return "", "\x1b"
	case seq == "\x1b" && (b == '[' || b == 'O'),
		strings.HasPrefix(seq, "\x1b[") && b < 0x40:
		return "", seq + string(rune(b))
	case seq == "\x1b":
		return string(rune(b)), ""
	}
	return seq + string(rune(b)), ""
}

func scrollLines(key string) int {
	switch key {
	case "j", "\x1b[B":
		return 1
	case "k", "\x1b[A":
		return -1
	}
	return 0
}
