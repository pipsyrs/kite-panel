package agent

import (
	"bufio"
	"io"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/kitepanel/kitepanel/internal/protocol"
)

// Collector computes rates (CPU, network, disk I/O) from consecutive /proc samples.
type Collector struct {
	prevCPU  [2]uint64 // idle, total
	prevNet  map[string]netCount
	prevDisk diskCount
	prevAt   time.Time
}

type netCount struct{ rx, tx uint64 }

// diskCount sums whole disks since boot: bytes, finished operations and ms spent on them.
type diskCount struct{ read, write, ops, ms uint64 }

func (c *Collector) Collect() protocol.Metrics {
	now := time.Now()
	m := protocol.Metrics{TS: now.Unix()}

	idle, total := readCPU()
	if c.prevCPU[1] > 0 && total > c.prevCPU[1] {
		dt := float64(total - c.prevCPU[1])
		m.CPU = round1(100 * (1 - float64(idle-c.prevCPU[0])/dt))
	}
	c.prevCPU = [2]uint64{idle, total}

	mem := readMeminfo()
	m.MemTotal = mem["MemTotal"]
	m.MemUsed = mem["MemTotal"] - mem["MemAvailable"]
	m.SwapTotal = mem["SwapTotal"]
	m.SwapUsed = mem["SwapTotal"] - mem["SwapFree"]

	var st syscall.Statfs_t
	if syscall.Statfs("/", &st) == nil {
		m.DiskTotal = int64(st.Blocks) * st.Bsize
		m.DiskUsed = int64(st.Blocks-st.Bfree) * st.Bsize
	}

	m.Load, m.Procs = readLoad()
	m.Uptime = readUptime()

	nets, disk := readNet(), readDiskIO()
	sec := now.Sub(c.prevAt).Seconds()
	timed := !c.prevAt.IsZero() && sec > 0
	m.Nets = []protocol.NetRate{}
	for _, name := range slices.Sorted(maps.Keys(nets)) {
		n := nets[name]
		m.NetRxSum += n.rx
		m.NetTxSum += n.tx
		r := protocol.NetRate{Name: name}
		// An interface that just appeared has no rate yet: its total is not traffic of this moment.
		if p, ok := c.prevNet[name]; ok && timed {
			r.Rx, r.Tx = rate(n.rx, p.rx, sec), rate(n.tx, p.tx, sec)
		}
		m.NetRx += r.Rx
		m.NetTx += r.Tx
		if len(m.Nets) < maxNets {
			m.Nets = append(m.Nets, r)
		}
	}
	if timed {
		p := c.prevDisk
		m.DiskRead = rate(disk.read, p.read, sec)
		m.DiskWrite = rate(disk.write, p.write, sec)
		m.DiskOps = rate(disk.ops, p.ops, sec)
		if disk.ops > p.ops && disk.ms >= p.ms {
			m.DiskWait = float64(disk.ms-p.ms) / float64(disk.ops-p.ops)
		}
	}
	c.prevNet, c.prevDisk, c.prevAt = nets, disk, now
	return m
}

// maxNets bounds the interfaces reported one by one (totals count all of them).
const maxNets = 16

func rate(cur, prev uint64, sec float64) float64 {
	if cur < prev {
		return 0 // counter reset
	}
	return float64(cur-prev) / sec
}

func round1(f float64) float64 {
	if f < 0 {
		return 0
	}
	return float64(int(f*10+0.5)) / 10
}

func readCPU() (idle, total uint64) {
	f, err := os.Open("/proc/stat")
	if err != nil {
		return 0, 0
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	if !sc.Scan() {
		return 0, 0
	}
	fields := strings.Fields(sc.Text())
	for i, v := range fields[1:] {
		n, _ := strconv.ParseUint(v, 10, 64)
		if i >= 8 { // guest time is already counted in user/nice
			break
		}
		total += n
		if i == 3 || i == 4 { // idle + iowait
			idle += n
		}
	}
	return idle, total
}

func readMeminfo() map[string]int64 {
	out := map[string]int64{}
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		fs := strings.Fields(v)
		if len(fs) == 0 {
			continue
		}
		n, _ := strconv.ParseInt(fs[0], 10, 64)
		out[k] = n * 1024
	}
	return out
}

func readLoad() ([3]float64, int) {
	var l [3]float64
	b, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return l, 0
	}
	fs := strings.Fields(string(b))
	for i := 0; i < 3 && i < len(fs); i++ {
		l[i], _ = strconv.ParseFloat(fs[i], 64)
	}
	procs := 0
	if len(fs) > 3 {
		if _, tot, ok := strings.Cut(fs[3], "/"); ok {
			procs, _ = strconv.Atoi(tot)
		}
	}
	return l, procs
}

func readUptime() int64 {
	b, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0
	}
	f, _ := strconv.ParseFloat(strings.Fields(string(b))[0], 64)
	return int64(f)
}

func readNet() map[string]netCount {
	f, err := os.Open("/proc/net/dev")
	if err != nil {
		return nil
	}
	defer f.Close()
	return parseNet(f)
}

// parseNet reads /proc/net/dev, without loopback and container interfaces.
func parseNet(r io.Reader) map[string]netCount {
	out := map[string]netCount{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		name, rest, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		name = strings.TrimSpace(name)
		if name == "lo" || strings.HasPrefix(name, "veth") || strings.HasPrefix(name, "docker") || strings.HasPrefix(name, "br-") {
			continue
		}
		fs := strings.Fields(rest)
		if len(fs) < 9 {
			continue
		}
		rx, _ := strconv.ParseUint(fs[0], 10, 64)
		tx, _ := strconv.ParseUint(fs[8], 10, 64)
		out[name] = netCount{rx, tx}
	}
	return out
}

func readDiskIO() diskCount {
	f, err := os.Open("/proc/diskstats")
	if err != nil {
		return diskCount{}
	}
	defer f.Close()
	return parseDiskstats(f)
}

// parseDiskstats sums whole disks (sd*, vd*, xvd*, nvme*n*), skipping partitions.
func parseDiskstats(r io.Reader) (d diskCount) {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		fs := strings.Fields(sc.Text())
		if len(fs) < 11 || !wholeDisk(fs[2]) {
			continue
		}
		n := func(i int) uint64 { v, _ := strconv.ParseUint(fs[i], 10, 64); return v }
		d.read += n(5) * 512
		d.write += n(9) * 512
		d.ops += n(3) + n(7)
		d.ms += n(6) + n(10)
	}
	return d
}

func wholeDisk(name string) bool {
	if strings.HasPrefix(name, "nvme") {
		return !strings.Contains(name, "p")
	}
	for _, p := range []string{"sd", "vd", "xvd"} {
		if strings.HasPrefix(name, p) {
			last := name[len(name)-1]
			return last < '0' || last > '9'
		}
	}
	return false
}
