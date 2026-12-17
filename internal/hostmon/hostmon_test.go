package hostmon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	cpulib "github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"

	"go-mon/internal/domain"
)

// TestParseHostMounts：宿主挂载表解析 — <hostFS> 前缀过滤与剥前缀、
// 八进制转义还原、字段拆分、文件缺失按错误整组跳过（调用方语义）。
func TestParseHostMounts(t *testing.T) {
	dir := t.TempDir()
	mntDir := filepath.Join(dir, "proc")
	if err := os.Mkdir(mntDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// /proc/mounts 绑定视图实样：宿主自带前缀（降到容器的宿主根也带 /hostfs）、
	// 含空格转义（\040）、容器自身命名空间条目（overlay、/etc/hosts、容器卷）无前缀
	content := "overlay / overlay rw,relatime 0 0\n" +
		"/dev/sda1 /hostfs ext4 rw,relatime 0 0\n" +
		"/dev/nvme0n1p2 /hostfs/boot ext4 rw 0 0\n" +
		"/dev/nvme0n1p2 /hostfs/media/user/my\\040disk xfs rw 0 0\n" +
		"proc /hostfs/proc proc rw,nosuid 0 0\n" +
		"/dev/sda1 /data ext4 rw 0 0\n" +
		"tmpfs /etc/hosts tmpfs ro 0 0\n"
	if err := os.WriteFile(filepath.Join(mntDir, "mounts"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	parts, err := parseHostMounts(filepath.Join(mntDir, "mounts"), "/hostfs")
	if err != nil {
		t.Fatal(err)
	}
	// 仅保留前缀下条目：/、/boot、/media/…（/proc 由类型过滤不在本层职责，此处只验挂载点）
	if len(parts) != 4 {
		t.Fatalf("want 4 partitions, got %d: %+v", len(parts), parts)
	}
	if parts[0].Mountpoint != "/" {
		t.Errorf("host root should strip to /: %q", parts[0].Mountpoint)
	}
	if parts[1].Mountpoint != "/boot" {
		t.Errorf("prefix strip failed: %q", parts[1].Mountpoint)
	}
	if parts[2].Mountpoint != "/media/user/my disk" {
		t.Errorf("unescape failed: %q", parts[2].Mountpoint)
	}
	if parts[0].Device != "/dev/sda1" || parts[1].Device != "/dev/nvme0n1p2" {
		t.Errorf("unexpected: %+v", parts[:2])
	}
	if _, err := parseHostMounts(filepath.Join(dir, "nope"), "/hostfs"); err == nil {
		t.Error("missing file should error")
	}
	// fsUsagePath：容器视角原样 / 宿主视角前缀化
	if got := fsUsagePath("", "/home"); got != "/home" {
		t.Errorf("native path: %q", got)
	}
	if got := fsUsagePath("/hostfs", "/boot"); got != "/hostfs/boot" {
		t.Errorf("hostfs path: %q", got)
	}
}

func TestFSKeyUniquenessAndSanitization(t *testing.T) {
	used := map[string]bool{}
	root := fsKey("/", used)
	if root == "" || strings.ContainsAny(root, "/\\") {
		t.Fatalf("root key invalid: %q", root)
	}
	a := fsKey("/var/www", used)
	b := fsKey("/var/www", used)
	if a == b {
		t.Fatalf("duplicate mountpoints must get unique keys: %q", a)
	}
	win := fsKey("C:\\Users", used)
	if strings.ContainsAny(win, "/\\:") {
		t.Fatalf("windows drive key must be sanitized: %q", win)
	}
}

func TestUsableFS(t *testing.T) {
	cases := []struct {
		fstype     string
		mountpoint string
		device     string
		want       bool
	}{
		{"ext4", "/", "/dev/sda1", true},
		{"NTFS", "C:\\", "\\Device\\HarddiskVolume1", true},
		{"tmpfs", "/run", "tmpfs", false},
		{"overlay", "/var/lib/docker/overlay2/x/merged", "overlay", false},
		{"ext4", "/var/lib/docker", "/dev/sda2", false},
		{"iso9660", "/media/cdrom", "/dev/sr0", false},
		{"ext4", "/proc", "/dev/sda3", false},
	}
	seen := map[string]bool{}
	for _, c := range cases {
		p := disk.PartitionStat{Fstype: c.fstype, Mountpoint: c.mountpoint, Device: c.device}
		if got := usableFS(p, seen); got != c.want {
			t.Errorf("usableFS(%s@%s) = %v, want %v", c.fstype, c.mountpoint, got, c.want)
		}
	}
}

func TestCPUUtilPercent(t *testing.T) {
	prev := cpulib.TimesStat{User: 100, System: 50, Idle: 100} // Total 250, busy 150
	cur := cpulib.TimesStat{User: 110, System: 60, Idle: 140}  // Total 310, busy 170 → 20/60
	if util := cpuUtilPercent(prev, cur); util < 32 || util > 34 {
		t.Fatalf("cpuUtilPercent = %v, want ~33.3", util)
	}
	// 计数回退（重启/换核）：视为无效
	if got := cpuUtilPercent(cur, prev); got != -1 {
		t.Fatalf("cpuUtilPercent(rewind) = %v, want -1", got)
	}
}

func TestDenyNetIface(t *testing.T) {
	for _, name := range []string{
		"lo", "lo0", "docker0", "veth1a2b", "br-3f8d", "vEthernet (WSL)",
		"tailscale0", "Loopback Pseudo-Interface 1", "utun3",
	} {
		if got := denyNetIface(name); !got {
			t.Errorf("denyNetIface(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"eth0", "ens192", "bond0", "ens33.100", "Realtek 8188"} {
		if got := denyNetIface(name); got {
			t.Errorf("denyNetIface(%q) = true, want false", name)
		}
	}
}

func TestSampleKeys(t *testing.T) {
	oldNow := now
	defer func() { now = oldNow }()
	s := gaugeSample(7, GroupHost, "cpu_util", "", nil, 12.5)
	if want := domain.SeriesKey(7, GroupHost, "cpu_util", ""); s.SeriesKey != want {
		t.Fatalf("series key = %q, want %q", s.SeriesKey, want)
	}
	if s.Kind != domain.SampleNumeric {
		t.Fatalf("kind = %v, want numeric", s.Kind)
	}
	fs := gaugeSample(7, GroupFS, "disk_used_pct", "%var", map[string]string{"mountpoint": "/var"}, 66.6)
	if fs.SeriesKey != "d7/host_fs/disk_used_pct/%var" {
		t.Fatalf("fs key = %q", fs.SeriesKey)
	}
}
