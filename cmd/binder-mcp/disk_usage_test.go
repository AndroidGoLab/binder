//go:build linux

package main

import (
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestHumanReadableMatchesToybox(t *testing.T) {
	for in, want := range map[uint64]string{
		0:                       "0",
		999:                     "999",
		1000:                    "0.9K",
		140 * 1024:              "140K",
		1258291:                 "1.2M",
		10 * 1024 * 1024:        "10M",
		110 << 30:               "110G",
		uint64(2.7 * (1 << 30)): "2.7G",
	} {
		require.Equal(t, want, humanReadable(in), "%d", in)
	}
}

func TestFormatDiskUsageLayoutAndFiltering(t *testing.T) {
	gib := uint64(1 << 30)
	mounts := []mountUsage{
		{Device: "tmpfs", Dir: "/dev", Dev: 1, Statfs: unix.Statfs_t{Frsize: 4096, Blocks: 2 * gib / 4096, Bfree: gib / 4096, Bavail: gib / 8192}},
		{Device: "proc", Dir: "/proc", Dev: 2},                                                      // synthetic: zero blocks
		{Device: "overlay", Dir: "/hidden", Dev: 0, Statfs: unix.Statfs_t{Frsize: 4096, Blocks: 9}}, // overmounted
	}
	require.Equal(t,
		"Filesystem      Size Used Avail Use% Mounted on\n"+
			"tmpfs           2.0G 1.0G  512M  67% /dev",
		formatDiskUsage(mounts, true))
}

func TestDropOvermountsKeepsEarliestBindMount(t *testing.T) {
	mounts := []mountUsage{
		{Device: "/dev/block/loop19", Dir: "/apex/x@1", Dev: 7},
		{Device: "/dev/block/loop19", Dir: "/apex/x", Dev: 7},
		{Device: "tmpfs", Dir: "/mnt", Dev: 8},
		{Device: "other", Dir: "/mnt", Dev: 8},
	}
	dropOvermounts(mounts)
	require.Equal(t, []uint64{7, 0, 0, 8}, []uint64{mounts[0].Dev, mounts[1].Dev, mounts[2].Dev, mounts[3].Dev})
}

func TestOctalUnescape(t *testing.T) {
	require.Equal(t, "/mnt/a b\\c", octalUnescape(`/mnt/a\040b\134c`))
	require.Equal(t, `/x\9`, octalUnescape(`/x\9`))
}
