//go:build windows

package main

// The PC tab's system numbers on Windows, with plain Windows calls (no PowerShell, no WMI):
//   CPU        GetSystemTimes, between two samples
//   memory     GlobalMemoryStatusEx
//   disks      GetDiskFreeSpaceEx for each fixed drive
//   battery    GetSystemPowerStatus
//   GPU, VRAM  the "GPU Engine" and "GPU Adapter Memory" performance counters (PDH, English
//              names so they work on a Portuguese Windows too)
//   network    the "Network Interface" counters
//   processes  a Toolhelp snapshot, then each one's CPU time and memory, grouped by name

import (
	"math"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	pdhDLL                          = windows.NewLazySystemDLL("pdh.dll")
	procPdhOpenQueryW               = pdhDLL.NewProc("PdhOpenQueryW")
	procPdhAddEnglishCounterW       = pdhDLL.NewProc("PdhAddEnglishCounterW")
	procPdhCollectQueryData         = pdhDLL.NewProc("PdhCollectQueryData")
	procPdhGetFormattedCounterArray = pdhDLL.NewProc("PdhGetFormattedCounterArrayW")
	procGetSystemTimes              = kernel32.NewProc("GetSystemTimes")
	procGlobalMemoryStatusEx        = kernel32.NewProc("GlobalMemoryStatusEx")
	procGetSystemPowerStatus        = kernel32.NewProc("GetSystemPowerStatus")
	procGetLogicalDrives            = kernel32.NewProc("GetLogicalDrives")
	procGetDriveTypeW               = kernel32.NewProc("GetDriveTypeW")
)

const (
	pdhFmtDouble  = 0x200
	pdhFmtNoCap   = 0x8000
	pdhMoreData   = 0x800007D2
	driveFixed    = 3
	gib           = 1 << 30
	pdhItemStride = 24 // PDH_FMT_COUNTERVALUE_ITEM_W on 64-bit: name pointer, status, padding, double
)

type pdhState struct {
	query                         uintptr
	gpu, vram, netIn, netOut      uintptr
	primed                        bool
}

var (
	pdhS          *pdhState
	lastIdle      uint64
	lastTotal     uint64
	procPrev      = map[uint32]procTimes{}
	procPrevAt    time.Time
)

type procTimes struct {
	name string
	cpu  uint64 // 100 ns units, kernel + user
}

func ftU64(f windows.Filetime) uint64 { return uint64(f.HighDateTime)<<32 | uint64(f.LowDateTime) }

func sampleSystem() *pcSys {
	s := &pcSys{GPU: -1, Battery: -1}

	// CPU, over the time since the last sample
	var idle, kern, user windows.Filetime
	if r, _, _ := procGetSystemTimes.Call(uintptr(unsafe.Pointer(&idle)), uintptr(unsafe.Pointer(&kern)), uintptr(unsafe.Pointer(&user))); r != 0 {
		i, t := ftU64(idle), ftU64(kern)+ftU64(user) // kernel time includes idle time
		if lastTotal > 0 && t > lastTotal {
			busy := float64((t-lastTotal)-(i-lastIdle)) / float64(t-lastTotal) * 100
			s.CPU = round1(math.Max(0, math.Min(100, busy)))
		}
		lastIdle, lastTotal = i, t
	}

	// memory
	var ms struct {
		Length, MemoryLoad                                      uint32
		TotalPhys, AvailPhys, TotalPageFile, AvailPageFile      uint64
		TotalVirtual, AvailVirtual, AvailExtendedVirtual        uint64
	}
	ms.Length = uint32(unsafe.Sizeof(ms))
	if r, _, _ := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&ms))); r != 0 {
		s.MemTotal = round1(float64(ms.TotalPhys) / gib)
		s.MemUsed = round1(float64(ms.TotalPhys-ms.AvailPhys) / gib)
	}

	// fixed drives, C: first
	mask, _, _ := procGetLogicalDrives.Call()
	for i := 0; i < 26; i++ {
		if mask&(1<<i) == 0 {
			continue
		}
		root := string(rune('A'+i)) + `:\`
		p, _ := windows.UTF16PtrFromString(root)
		if t, _, _ := procGetDriveTypeW.Call(uintptr(unsafe.Pointer(p))); t != driveFixed {
			continue
		}
		var free, total, totalFree uint64
		if windows.GetDiskFreeSpaceEx(p, &free, &total, &totalFree) == nil && total > 0 {
			d := pcDisk{Name: root[:2], Used: round1(float64(total-totalFree) / gib), Total: round1(float64(total) / gib)}
			if d.Name == "C:" {
				s.Disks = append([]pcDisk{d}, s.Disks...)
			} else {
				s.Disks = append(s.Disks, d)
			}
		}
	}

	// battery
	var ps struct {
		ACLineStatus, BatteryFlag, BatteryLifePercent, SystemStatusFlag uint8
		BatteryLifeTime, BatteryFullLifeTime                           uint32
	}
	if r, _, _ := procGetSystemPowerStatus.Call(uintptr(unsafe.Pointer(&ps))); r != 0 {
		if ps.BatteryFlag&128 == 0 && ps.BatteryLifePercent <= 100 { // 128: no battery; 255: unknown
			s.Battery = int(ps.BatteryLifePercent)
			s.Charging = ps.ACLineStatus == 1
		}
	}

	s.Uptime = int64(windows.DurationSinceBoot() / time.Second)

	// GPU and network, from the performance counters
	if pdhS == nil {
		pdhS = openPDH()
	}
	if q := pdhS; q != nil && q.query != 0 {
		if r, _, _ := procPdhCollectQueryData.Call(q.query); r == 0 {
			if q.primed {
				if q.gpu != 0 {
					s.GPU = round1(gpuBusy(pdhArray(q.gpu)))
				}
				if q.vram != 0 {
					var used float64
					for _, it := range pdhArray(q.vram) {
						used += it.value
					}
					s.VRAMUsed = round1(used / gib)
				}
				s.NetDown = math.Round(sumNet(pdhArray(q.netIn)))
				s.NetUp = math.Round(sumNet(pdhArray(q.netOut)))
			}
			q.primed = true // rates need two collections
		}
	}
	return s
}

func openPDH() *pdhState {
	if procPdhOpenQueryW.Find() != nil {
		return &pdhState{}
	}
	q := &pdhState{}
	if r, _, _ := procPdhOpenQueryW.Call(0, 0, uintptr(unsafe.Pointer(&q.query))); r != 0 {
		return &pdhState{}
	}
	add := func(path string) uintptr {
		p, _ := windows.UTF16PtrFromString(path)
		var h uintptr
		if r, _, _ := procPdhAddEnglishCounterW.Call(q.query, uintptr(unsafe.Pointer(p)), 0, uintptr(unsafe.Pointer(&h))); r != 0 {
			return 0
		}
		return h
	}
	q.gpu = add(`\GPU Engine(*)\Utilization Percentage`)
	q.vram = add(`\GPU Adapter Memory(*)\Dedicated Usage`)
	q.netIn = add(`\Network Interface(*)\Bytes Received/sec`)
	q.netOut = add(`\Network Interface(*)\Bytes Sent/sec`)
	return q
}

type pdhItem struct {
	name  string
	value float64
}

func pdhArray(counter uintptr) []pdhItem {
	if counter == 0 {
		return nil
	}
	var size, count uint32
	r, _, _ := procPdhGetFormattedCounterArray.Call(counter, pdhFmtDouble|pdhFmtNoCap, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&count)), 0)
	if uint32(r) != pdhMoreData || size == 0 {
		return nil
	}
	buf := make([]byte, size)
	r, _, _ = procPdhGetFormattedCounterArray.Call(counter, pdhFmtDouble|pdhFmtNoCap, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&count)), uintptr(unsafe.Pointer(&buf[0])))
	if r != 0 {
		return nil
	}
	out := make([]pdhItem, 0, count)
	for i := uint32(0); i < count; i++ {
		base := unsafe.Pointer(&buf[uintptr(i)*pdhItemStride])
		namePtr := *(**uint16)(base)
		status := *(*uint32)(unsafe.Add(base, 8))
		val := *(*float64)(unsafe.Add(base, 16))
		if status != 0 && status != 1 { // PDH_CSTATUS_VALID_DATA / NEW_DATA
			continue
		}
		out = append(out, pdhItem{windows.UTF16PtrToString(namePtr), val})
	}
	runtime.KeepAlive(buf)
	return out
}

// gpuBusy: Task Manager's GPU number: the busiest engine type (3D, Copy, VideoDecode…), each the
// sum over the processes using it.
func gpuBusy(items []pdhItem) float64 {
	byType := map[string]float64{}
	for _, it := range items {
		t := it.name
		if i := strings.Index(t, "engtype_"); i >= 0 {
			t = t[i+len("engtype_"):]
		}
		byType[t] += it.value
	}
	best := 0.0
	for _, v := range byType {
		best = math.Max(best, v)
	}
	return math.Min(100, best)
}

// sumNet: all real adapters (the loopback and Microsoft's virtual ones would count traffic twice).
func sumNet(items []pdhItem) float64 {
	var sum float64
	for _, it := range items {
		n := strings.ToLower(it.name)
		if strings.Contains(n, "loopback") || strings.Contains(n, "isatap") || strings.Contains(n, "teredo") ||
			strings.Contains(n, "hyper-v") || strings.Contains(n, "vethernet") || strings.Contains(n, "wsl") {
			continue
		}
		sum += it.value
	}
	return sum
}

// topProcesses: the n busiest programs since the last call, grouped by name (Chrome's two dozen
// processes are one line), with their memory (working set).
func topProcesses(n int) []pcProc {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)
	now := time.Now()
	wall := now.Sub(procPrevAt).Seconds()
	cores := float64(runtime.NumCPU())
	cur := map[uint32]procTimes{}
	type agg struct {
		cpu, mem float64
		count    int
	}
	byName := map[string]*agg{}
	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	for err = windows.Process32First(snap, &pe); err == nil; err = windows.Process32Next(snap, &pe) {
		pid := pe.ProcessID
		if pid == 0 || pid == 4 { // Idle, System
			continue
		}
		name := windows.UTF16ToString(pe.ExeFile[:])
		name = strings.TrimSuffix(name, filepath.Ext(name))
		h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_VM_READ, false, pid)
		if err != nil {
			h, err = windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
			if err != nil {
				continue // protected (antivirus, system services): skipped, like Task Manager's user view
			}
		}
		var c, e, k, u windows.Filetime
		cpu := uint64(0)
		if windows.GetProcessTimes(h, &c, &e, &k, &u) == nil {
			cpu = ftU64(k) + ftU64(u)
		}
		var pmc struct {
			cb                                                                uint32
			PageFaultCount                                                    uint32
			PeakWorkingSetSize, WorkingSetSize                                uintptr
			QuotaPeakPagedPoolUsage, QuotaPagedPoolUsage                      uintptr
			QuotaPeakNonPagedPoolUsage, QuotaNonPagedPoolUsage, PagefileUsage uintptr
			PeakPagefileUsage                                                 uintptr
		}
		pmc.cb = uint32(unsafe.Sizeof(pmc))
		mem := 0.0
		if r, _, _ := procGetProcessMemoryInfo.Call(uintptr(h), uintptr(unsafe.Pointer(&pmc)), uintptr(pmc.cb)); r != 0 {
			mem = float64(pmc.WorkingSetSize) / (1 << 20)
		}
		windows.CloseHandle(h)
		cur[pid] = procTimes{name, cpu}
		a := byName[name]
		if a == nil {
			a = &agg{}
			byName[name] = a
		}
		a.count++
		a.mem += mem
		if prev, ok := procPrev[pid]; ok && prev.name == name && cpu >= prev.cpu && wall > 0 {
			a.cpu += float64(cpu-prev.cpu) / 1e7 / wall / cores * 100
		}
	}
	first := procPrevAt.IsZero()
	procPrev, procPrevAt = cur, now
	out := make([]pcProc, 0, len(byName))
	for name, a := range byName {
		out = append(out, pcProc{Name: name, CPU: round1(a.cpu), Mem: math.Round(a.mem), Count: a.count})
	}
	sort.Slice(out, func(i, j int) bool {
		if first || out[i].CPU == out[j].CPU { // the first time there are no CPU numbers yet: by memory
			return out[i].Mem > out[j].Mem
		}
		return out[i].CPU > out[j].CPU
	})
	if len(out) > n {
		out = out[:n]
	}
	return out
}
