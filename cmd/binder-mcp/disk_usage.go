//go:build linux

package main

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// The storage report reproduces toybox `df -h` (toys/posix/df.c), which
// get_storage_info used to run through the shell: same mount filtering,
// column layout and human-readable rounding, computed with statfs(2).

const (
	mountsFile = "/proc/mounts"
	// dfMinDeviceWidth is toybox's minimum Filesystem column width with -h.
	dfMinDeviceWidth = 15
)

// mountUsage is one /proc/mounts entry with its statfs(2) results;
// Dev is 0 when the mount is skipped (failed stat or overmounted).
type mountUsage struct {
	Device string
	Dir    string
	Dev    uint64
	Statfs unix.Statfs_t
}

// diskUsageReport returns the `df -h` table for all mounted filesystems.
//
// Example: report, err := diskUsageReport().
func diskUsageReport() (string, error) {
	mounts, err := readMounts(mountsFile)
	if err != nil {
		return "", err
	}
	dropOvermounts(mounts)
	return formatDiskUsage(mounts, os.Geteuid() != 0), nil
}

// readMounts parses a mounts file and stats each mount point; as in
// toybox, a mount point that cannot be stat'ed keeps zero results.
func readMounts(path string) ([]mountUsage, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var mounts []mountUsage
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 {
			continue
		}
		m := mountUsage{Device: octalUnescape(fields[0]), Dir: octalUnescape(fields[1])}
		var st unix.Stat_t
		if unix.Stat(m.Dir, &st) == nil {
			m.Dev = st.Dev
		}
		if unix.Statfs(m.Dir, &m.Statfs) != nil {
			m.Statfs = unix.Statfs_t{}
		}
		mounts = append(mounts, m)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	return mounts, nil
}

// octalUnescape decodes the \ooo escapes /proc/mounts uses for spaces,
// tabs, newlines and backslashes.
func octalUnescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+4 <= len(s) {
			if v, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(v))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// dropOvermounts marks mounts hidden by a later mount of the same
// filesystem (Dev = 0); for bind mounts of one device the earliest stays,
// as in toybox df_main.
func dropOvermounts(mounts []mountUsage) {
	for i := len(mounts) - 1; i >= 0; i-- {
		keep := i
		for j := i - 1; j >= 0; j-- {
			if mounts[i].Dev != mounts[j].Dev {
				continue
			}
			switch {
			case mounts[i].Device == mounts[j].Device:
				mounts[keep].Dev = 0
				keep = j
			default:
				mounts[j].Dev = 0
			}
		}
	}
}

// formatDiskUsage renders the table; nonRoot selects f_bavail (space
// available to unprivileged users) over f_bfree, as toybox does by euid.
func formatDiskUsage(
	mounts []mountUsage,
	nonRoot bool,
) string {
	rows := [][6]string{{"Filesystem", "Size", "Used", "Avail", "Use%", "Mounted on"}}
	for _, m := range mounts {
		if m.Dev == 0 || m.Statfs.Blocks == 0 {
			continue
		}
		rows = append(rows, diskUsageRow(m, nonRoot))
	}

	var width [5]int
	width[0] = dfMinDeviceWidth
	for _, r := range rows {
		for i := range width {
			width[i] = max(width[i], len(r[i]))
		}
	}

	var b strings.Builder
	for _, r := range rows {
		fmt.Fprintf(&b, "%-*s", width[0], r[0])
		for i := 1; i < 5; i++ {
			fmt.Fprintf(&b, " %*s", width[i], r[i])
		}
		fmt.Fprintf(&b, " %s\n", r[5])
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// diskUsageRow returns one table row for a mount.
func diskUsageRow(
	m mountUsage,
	nonRoot bool,
) [6]string {
	device := m.Device
	if strings.HasPrefix(device, "/") {
		if resolved, err := filepath.EvalSymlinks(device); err == nil {
			device = resolved
		}
	}

	block := uint64(max(m.Statfs.Frsize, 1))
	size := block * m.Statfs.Blocks
	used := block * (m.Statfs.Blocks - m.Statfs.Bfree)
	avail := block * m.Statfs.Bfree
	if nonRoot {
		avail = block * m.Statfs.Bavail
	}

	var percent uint64
	if total := used + avail; total != 0 {
		percent = (used*100 + total - 1) / total
	}

	return [6]string{
		device,
		humanReadable(size),
		humanReadable(used),
		humanReadable(avail),
		strconv.FormatUint(percent, 10) + "%",
		m.Dir,
	}
}

// humanReadable formats a byte count as toybox human_readable(): at most
// three digits, a 1024-based unit letter, and one decimal for one digit.
func humanReadable(num uint64) string {
	const divisor = 1024
	var snap uint64
	unit := 0
	for len(strconv.FormatUint(num, 10)) > 3 {
		snap = num
		num = (num + divisor/2) / divisor
		unit++
	}
	s := strconv.FormatUint(num, 10)
	if unit != 0 && len(s) == 1 {
		whole := snap / divisor
		frac := ((snap-whole*divisor)*100 + 50) / divisor / 10
		s = fmt.Sprintf("%d.%d", whole, frac)
	}
	if unit != 0 {
		s += string(" KMGTPEZY"[unit])
	}
	return s
}
