//go:build linux

package telemetry

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

type drmCardInfo struct {
	cardDir string
	device  string
	driver  string
}

type fdinfoCounters struct {
	renderNs uint64
	videoNs  uint64
}

type fdinfoSnapshot struct {
	clients map[string]fdinfoCounters
	found   bool
}

type linuxCollector struct {
	hostCollector

	procRoot string
	sysRoot  string
	devRoot  string
	now      func() time.Time
	runNVSMI func(ctx context.Context) (string, error)

	cardScanned bool
	card        *drmCardInfo

	hasPrevGPU   bool
	prevGPUTime  time.Time
	hasPrevRC6   bool
	prevRC6Ms    uint64
	prevFDInfo   fdinfoSnapshot
	hasPrevFDSet bool
}

func newPlatformCollector() platformCollector {
	return newLinuxCollector("/proc", "/sys", "/dev", time.Now, defaultRunNvidiaSMI)
}

func newLinuxCollector(
	procRoot, sysRoot, devRoot string,
	nowFn func() time.Time,
	nvSMIFn func(ctx context.Context) (string, error),
) *linuxCollector {
	if nowFn == nil {
		nowFn = time.Now
	}
	return &linuxCollector{
		hostCollector: newHostCollector(),
		procRoot:      procRoot,
		sysRoot:       sysRoot,
		devRoot:       devRoot,
		now:           nowFn,
		runNVSMI:      nvSMIFn,
	}
}

func (c *linuxCollector) prime(ctx context.Context) {
	c.primeHost(ctx)
	c.ensureCard()
	if c.card != nil && isIntelDriver(c.card.driver) {
		now := c.now()
		c.prevGPUTime = now
		c.hasPrevGPU = true
		if rc6, ok := readIntelRC6ResidencyMs(c.card.cardDir); ok {
			c.prevRC6Ms = rc6
			c.hasPrevRC6 = true
		}
		c.prevFDInfo = scanIntelFDInfo(c.procRoot, c.card.driver)
		c.hasPrevFDSet = true
	}
}

func (c *linuxCollector) sample(ctx context.Context) sampleData {
	now := c.now()
	return sampleData{
		cpu:       c.sampleCPU(ctx),
		gpu:       c.sampleGPU(ctx, now),
		memory:    sampleHostMemory(ctx),
		sampledAt: now.UTC(),
	}
}

func (c *linuxCollector) ensureCard() {
	if c.cardScanned {
		return
	}
	c.cardScanned = true
	c.card = discoverLinuxGPU(c.sysRoot)
}

func (c *linuxCollector) sampleGPU(ctx context.Context, now time.Time) GPUMetrics {
	c.ensureCard()
	if c.card != nil {
		switch c.card.driver {
		case "i915", "xe":
			return c.sampleIntelGPU(now)
		case "amdgpu":
			return sampleAMDGPU(c.card)
		case "nvidia":
			return c.sampleNvidiaGPU(ctx)
		}
	}
	if _, err := os.Stat(filepath.Join(c.devRoot, "nvidia0")); err == nil {
		return c.sampleNvidiaGPU(ctx)
	}
	return GPUMetrics{Available: false}
}

func (c *linuxCollector) sampleIntelGPU(now time.Time) GPUMetrics {
	actFreq := readFirstIntFile(
		filepath.Join(c.card.cardDir, "gt_act_freq_mhz"),
		filepath.Join(c.card.cardDir, "gt/gt0/rps_act_freq_mhz"),
		filepath.Join(c.card.cardDir, "device/tile0/gt0/freq0/act_freq"),
	)
	maxFreq := readFirstIntFile(
		filepath.Join(c.card.cardDir, "gt_max_freq_mhz"),
		filepath.Join(c.card.cardDir, "gt/gt0/rps_max_freq_mhz"),
		filepath.Join(c.card.cardDir, "gt_RP0_freq_mhz"),
		filepath.Join(c.card.cardDir, "device/tile0/gt0/freq0/max_freq"),
	)

	metrics := GPUMetrics{
		Available:  true,
		Name:       intelGPUName(c.card.device),
		Driver:     c.card.driver,
		FreqMHz:    actFreq,
		MaxFreqMHz: maxFreq,
	}

	currRC6, hasCurrRC6 := readIntelRC6ResidencyMs(c.card.cardDir)
	currFD := scanIntelFDInfo(c.procRoot, c.card.driver)

	var deltaWall time.Duration
	if c.hasPrevGPU {
		deltaWall = now.Sub(c.prevGPUTime)
	}

	var rc6BusyPct float64
	if deltaWall > 0 && hasCurrRC6 && c.hasPrevRC6 && currRC6 >= c.prevRC6Ms {
		deltaWallMs := deltaWall.Seconds() * 1000.0
		deltaRC6Ms := float64(currRC6 - c.prevRC6Ms)
		rc6BusyPct = clampPercent(100.0 - (deltaRC6Ms/deltaWallMs)*100.0)
	}

	var engineSumPct float64
	if deltaWall > 0 && c.hasPrevFDSet && (currFD.found || c.prevFDInfo.found) {
		renderPct, videoPct := computeFDInfoUsage(c.prevFDInfo.clients, currFD.clients, deltaWall)
		metrics.RenderPercent = float64Ptr(renderPct)
		metrics.VideoPercent = float64Ptr(videoPct)
		engineSumPct = clampPercent(min(100.0, renderPct+videoPct))
	}

	metrics.UsagePercent = clampPercent(max(rc6BusyPct, engineSumPct))

	c.prevGPUTime = now
	c.hasPrevGPU = true
	if hasCurrRC6 {
		c.prevRC6Ms = currRC6
		c.hasPrevRC6 = true
	}
	c.prevFDInfo = currFD
	c.hasPrevFDSet = true
	return metrics
}

func (c *linuxCollector) sampleNvidiaGPU(ctx context.Context) GPUMetrics {
	if c.runNVSMI == nil {
		return GPUMetrics{Available: false}
	}
	out, err := c.runNVSMI(ctx)
	if err != nil {
		return GPUMetrics{Available: false}
	}
	return parseNvidiaSMIOutput(out)
}

func discoverLinuxGPU(sysRoot string) *drmCardInfo {
	drmDir := filepath.Join(sysRoot, "class", "drm")
	entries, err := os.ReadDir(drmDir)
	if err != nil {
		return nil
	}

	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if isDRMCardName(name) {
			names = append(names, name)
		}
	}
	slices.Sort(names)

	for _, name := range names {
		cardDir := filepath.Join(drmDir, name)
		vendor := strings.ToLower(readTrimmedFile(filepath.Join(cardDir, "device", "vendor")))
		device := strings.ToLower(readTrimmedFile(filepath.Join(cardDir, "device", "device")))
		driver := strings.ToLower(parseUeventDriver(readTrimmedFile(filepath.Join(cardDir, "device", "uevent"))))
		if driver == "" {
			if target, linkErr := os.Readlink(filepath.Join(cardDir, "device", "driver")); linkErr == nil {
				driver = strings.ToLower(filepath.Base(target))
			}
		}

		if isVirtualOrIgnoredGPU(vendor, driver) {
			continue
		}
		if isSupportedGPUDriver(driver) {
			return &drmCardInfo{
				cardDir: cardDir,
				device:  device,
				driver:  driver,
			}
		}
	}
	return nil
}

func isDRMCardName(name string) bool {
	if !strings.HasPrefix(name, "card") || len(name) <= 4 {
		return false
	}
	for _, ch := range name[4:] {
		if ch < '0' || ch > '9' {
			return false
		}
	}
	return true
}

func parseUeventDriver(content string) string {
	for line := range strings.Lines(content) {
		key, val, ok := strings.Cut(strings.TrimSpace(line), "=")
		if ok && key == "DRIVER" {
			return strings.TrimSpace(val)
		}
	}
	return ""
}

func isVirtualOrIgnoredGPU(vendor, driver string) bool {
	switch vendor {
	case "0x1234", "0x1af4", "0x15ad", "0x1b36", "0x1a03", "0x102b":
		return true
	}
	switch driver {
	case "bochs-drm", "bochs", "virtio_gpu", "virtio-gpu", "virtio-pci",
		"qxl", "cirrus", "vmwgfx", "ast", "mgag200", "simpledrm",
		"efifb", "vesafb", "vkms", "vgem", "hyperv_drm":
		return true
	}
	return false
}

func isSupportedGPUDriver(driver string) bool {
	switch driver {
	case "i915", "xe", "amdgpu", "nvidia":
		return true
	default:
		return false
	}
}

func isIntelDriver(driver string) bool {
	return driver == "i915" || driver == "xe"
}

var intelDeviceNames = map[string]string{
	// Skylake (Gen9)
	"0x1912": "Intel HD Graphics 530",
	"0x1916": "Intel HD Graphics 520",
	"0x191b": "Intel HD Graphics 530",
	"0x191d": "Intel HD Graphics P530",
	"0x1926": "Intel Iris Graphics 540",
	// Kaby Lake / Amber Lake / Whiskey Lake (Gen9.5)
	"0x5912": "Intel HD Graphics 630",
	"0x591b": "Intel HD Graphics 630",
	"0x591d": "Intel HD Graphics P630",
	"0x5916": "Intel HD/UHD Graphics 620",
	"0x5917": "Intel HD/UHD Graphics 620",
	"0x5926": "Intel Iris Plus Graphics 640",
	"0x5927": "Intel Iris Plus Graphics 650",
	// Coffee Lake / Comet Lake (Gen9.5)
	"0x3e91": "Intel UHD Graphics 630",
	"0x3e92": "Intel UHD Graphics 630",
	"0x3e98": "Intel UHD Graphics 630",
	"0x3e9b": "Intel UHD Graphics 630",
	"0x3ea0": "Intel UHD Graphics 620",
	"0x9bc5": "Intel UHD Graphics 630",
	"0x9bc8": "Intel UHD Graphics 630",
	"0x9b41": "Intel UHD Graphics",
	// Gemini Lake / Jasper Lake
	"0x3184": "Intel UHD Graphics 605",
	"0x3185": "Intel UHD Graphics 600",
	"0x4e55": "Intel UHD Graphics",
	"0x4e61": "Intel UHD Graphics",
	"0x4e71": "Intel UHD Graphics",
	// Ice Lake (Gen11)
	"0x8a52": "Intel Iris Plus Graphics",
	"0x8a56": "Intel UHD Graphics",
	"0x8a5a": "Intel Iris Plus Graphics",
	"0x8a5c": "Intel Iris Plus Graphics",
	// Tiger Lake / Rocket Lake (Gen12)
	"0x9a40": "Intel Iris Xe Graphics",
	"0x9a49": "Intel Iris Xe Graphics",
	"0x9a60": "Intel UHD Graphics",
	"0x9a68": "Intel UHD Graphics",
	"0x9a78": "Intel UHD Graphics",
	"0x4c8a": "Intel UHD Graphics 750",
	"0x4c8b": "Intel UHD Graphics 730",
	// Alder Lake / Raptor Lake / Alder Lake-N (Gen12.2)
	"0x4680": "Intel UHD Graphics 770",
	"0x4682": "Intel UHD Graphics 770",
	"0x4690": "Intel UHD Graphics 770",
	"0x4692": "Intel UHD Graphics 770",
	"0x4693": "Intel UHD Graphics 770",
	"0x46a6": "Intel Iris Xe Graphics",
	"0x46a8": "Intel Iris Xe Graphics",
	"0x46aa": "Intel Iris Xe Graphics",
	"0x46d0": "Intel UHD Graphics",
	"0x46d1": "Intel UHD Graphics",
	"0x46d2": "Intel UHD Graphics",
	"0xa780": "Intel UHD Graphics 770",
	"0xa782": "Intel UHD Graphics 770",
	"0xa7a0": "Intel Iris Xe Graphics",
	"0xa7a1": "Intel Iris Xe Graphics",
	// Meteor Lake / Arc (Xe)
	"0x7d45": "Intel Arc Graphics",
	"0x7d55": "Intel Arc Graphics",
	"0x56a0": "Intel Arc Graphics",
	"0x56a1": "Intel Arc Graphics",
	"0x56a5": "Intel Arc Graphics",
	"0x56a6": "Intel Arc Graphics",
}

func intelGPUName(deviceID string) string {
	id := strings.ToLower(strings.TrimSpace(deviceID))
	if name, ok := intelDeviceNames[id]; ok {
		return name
	}
	if id != "" {
		return fmt.Sprintf("Intel Integrated Graphics [%s]", id)
	}
	return "Intel Integrated Graphics"
}

func readIntelRC6ResidencyMs(cardDir string) (uint64, bool) {
	paths := []string{
		filepath.Join(cardDir, "power", "rc6_residency_ms"),
		filepath.Join(cardDir, "gt", "gt0", "rc6_residency_ms"),
		filepath.Join(cardDir, "device", "tile0", "gt0", "gtidle", "idle_residency_ms"),
	}
	for _, p := range paths {
		raw := readTrimmedFile(p)
		if raw == "" {
			continue
		}
		v, err := strconv.ParseUint(raw, 10, 64)
		if err == nil {
			return v, true
		}
	}
	return 0, false
}

func scanIntelFDInfo(procRoot, wantDriver string) fdinfoSnapshot {
	snap := fdinfoSnapshot{
		clients: make(map[string]fdinfoCounters),
	}
	procEntries, err := os.ReadDir(procRoot)
	if err != nil {
		return snap
	}

	marker := []byte("drm-driver:")
	for _, procEntry := range procEntries {
		if !procEntry.IsDir() || !isAllDigits(procEntry.Name()) {
			continue
		}
		fdinfoDir := filepath.Join(procRoot, procEntry.Name(), "fdinfo")
		fdEntries, err := os.ReadDir(fdinfoDir)
		if err != nil {
			continue
		}
		for _, fdEntry := range fdEntries {
			data, err := os.ReadFile(filepath.Join(fdinfoDir, fdEntry.Name()))
			if err != nil || !bytes.Contains(data, marker) {
				continue
			}
			clientKey, counters, ok := parseIntelFDInfoFile(string(data), wantDriver, procEntry.Name(), fdEntry.Name())
			if !ok {
				continue
			}
			snap.found = true
			if _, exists := snap.clients[clientKey]; !exists {
				snap.clients[clientKey] = counters
			}
		}
	}
	return snap
}

func parseIntelFDInfoFile(content, wantDriver, pid, fd string) (string, fdinfoCounters, bool) {
	var driver, clientID string
	var counters fdinfoCounters

	for line := range strings.Lines(content) {
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)

		switch key {
		case "drm-driver":
			driver = strings.ToLower(val)
		case "drm-client-id":
			clientID = val
		case "drm-engine-render":
			counters.renderNs += parseDurationCounterNs(val)
		case "drm-engine-video", "drm-engine-video-enhance":
			counters.videoNs += parseDurationCounterNs(val)
		}
	}

	if !isIntelDriver(driver) {
		return "", fdinfoCounters{}, false
	}
	if wantDriver != "" && driver != wantDriver {
		return "", fdinfoCounters{}, false
	}

	clientKey := driver + ":" + clientID
	if clientID == "" {
		clientKey = driver + ":" + pid + ":" + fd
	}
	return clientKey, counters, true
}

func parseDurationCounterNs(raw string) uint64 {
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return 0
	}
	v, err := strconv.ParseUint(fields[0], 10, 64)
	if err != nil {
		return 0
	}
	if len(fields) == 1 {
		return v
	}
	switch strings.ToLower(fields[1]) {
	case "ns":
		return v
	case "us":
		return v * 1_000
	case "ms":
		return v * 1_000_000
	case "s":
		return v * 1_000_000_000
	default:
		return v
	}
}

func computeFDInfoUsage(prev, curr map[string]fdinfoCounters, deltaWall time.Duration) (renderPct, videoPct float64) {
	deltaWallNs := float64(deltaWall.Nanoseconds())
	if deltaWallNs <= 0 {
		return 0, 0
	}
	wallCap := uint64(deltaWall.Nanoseconds())

	var deltaRenderNs, deltaVideoNs uint64
	for clientID, c := range curr {
		if p, ok := prev[clientID]; ok {
			if c.renderNs >= p.renderNs {
				deltaRenderNs += c.renderNs - p.renderNs
			}
			if c.videoNs >= p.videoNs {
				deltaVideoNs += c.videoNs - p.videoNs
			}
		} else {
			if c.renderNs <= wallCap {
				deltaRenderNs += c.renderNs
			}
			if c.videoNs <= wallCap {
				deltaVideoNs += c.videoNs
			}
		}
	}

	renderPct = clampPercent(float64(deltaRenderNs) / deltaWallNs * 100.0)
	videoPct = clampPercent(float64(deltaVideoNs) / deltaWallNs * 100.0)
	return renderPct, videoPct
}

func sampleAMDGPU(card *drmCardInfo) GPUMetrics {
	busyRaw := readTrimmedFile(filepath.Join(card.cardDir, "device", "gpu_busy_percent"))
	usage, err := strconv.ParseFloat(busyRaw, 64)
	if err != nil {
		usage = 0
	}
	name := readTrimmedFile(filepath.Join(card.cardDir, "device", "product_name"))
	if name == "" {
		if card.device != "" {
			name = fmt.Sprintf("AMD Radeon Graphics [%s]", card.device)
		} else {
			name = "AMD Radeon Graphics"
		}
	}
	return GPUMetrics{
		Available:    true,
		UsagePercent: clampPercent(usage),
		Name:         name,
		Driver:       "amdgpu",
	}
}

func defaultRunNvidiaSMI(ctx context.Context) (string, error) {
	bin, err := exec.LookPath("nvidia-smi")
	if err != nil {
		return "", err
	}
	cmdCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	out, err := exec.CommandContext(
		cmdCtx,
		bin,
		"--query-gpu=utilization.gpu,name",
		"--format=csv,noheader,nounits",
	).Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func parseNvidiaSMIOutput(out string) GPUMetrics {
	for line := range strings.Lines(out) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		utilStr, nameStr, ok := strings.Cut(line, ",")
		if !ok {
			continue
		}
		usage, err := strconv.ParseFloat(strings.TrimSpace(utilStr), 64)
		if err != nil {
			continue
		}
		name := strings.TrimSpace(nameStr)
		if name == "" {
			name = "NVIDIA GPU"
		}
		return GPUMetrics{
			Available:    true,
			UsagePercent: clampPercent(usage),
			Name:         name,
			Driver:       "nvidia",
		}
	}
	return GPUMetrics{Available: false}
}

func readTrimmedFile(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func readFirstIntFile(paths ...string) int {
	for _, p := range paths {
		raw := readTrimmedFile(p)
		if raw == "" {
			continue
		}
		v, err := strconv.Atoi(raw)
		if err == nil && v >= 0 {
			return v
		}
	}
	return 0
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, ch := range s {
		if ch < '0' || ch > '9' {
			return false
		}
	}
	return true
}
