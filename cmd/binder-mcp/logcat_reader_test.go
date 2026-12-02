//go:build linux

package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type logcatTestPacket struct {
	data  []byte
	flags int
	err   error
}
type logcatTestReader []logcatTestPacket

func (r *logcatTestReader) ReadMsgUnix(b, _ []byte) (int, int, int, *net.UnixAddr, error) {
	if len(*r) == 0 {
		return 0, 0, 0, nil, io.EOF
	}
	p := (*r)[0]
	*r = (*r)[1:]
	return copy(b, p.data), 0, p.flags, nil, p.err
}

func logcatFixture(lid, second uint32, priority byte, tag, message string) logcatTestPacket {
	payload := append([]byte{priority}, []byte(tag+"\x00"+message+"\x00")...)
	data := make([]byte, 28, len(payload)+28)
	binary.LittleEndian.PutUint16(data, uint16(len(payload)))
	binary.LittleEndian.PutUint16(data[2:], 28)
	for i, v := range []uint32{12, 34, second, 123456000, lid} {
		binary.LittleEndian.PutUint32(data[4+4*i:], v)
	}
	return logcatTestPacket{data: append(data, payload...)}
}

func TestLogcatFiniteSnapshotRendering(t *testing.T) {
	frames := logcatTestReader{logcatFixture(3, 2, 4, "A", "one\ntwo\n"), logcatFixture(0, 1, 5, "B", "other"), logcatFixture(3, 0, 6, "A", "three")}
	filter, err := newLogcatFilter("", " ")
	require.NoError(t, err)
	out, err := renderLogcatSnapshot(&frames, 3, filter, "", time.UTC, logcatRenderLimit)
	require.NoError(t, err)
	require.Equal(t, "--------- beginning of system\n01-01 00:00:02.123    12    34 I A       : one\n01-01 00:00:02.123    12    34 I A       : two\n--------- beginning of main\n01-01 00:00:01.123    12    34 W B       : other\n01-01 00:00:00.123    12    34 E A       : three", out)
	frames = logcatTestReader{logcatFixture(3, 2, 4, "A", "one"), logcatFixture(0, 1, 5, "B", "other")}
	filter, err = newLogcatFilter("A", "*:x")
	require.NoError(t, err)
	out, err = renderLogcatSnapshot(&frames, 2, filter, "invalid,raw", time.UTC, logcatRenderLimit)
	require.NoError(t, err)
	require.Equal(t, "unrecognized or unsupported ANDROID_PRINTF_LOG option \"invalid\"\n--------- beginning of system\none", out)
	frames = logcatTestReader{logcatFixture(3, 2, 4, "A", "one")}
	filter, err = newLogcatFilter("B", "")
	require.NoError(t, err)
	out, err = renderLogcatSnapshot(&frames, 1, filter, "", time.UTC, logcatRenderLimit)
	require.NoError(t, err)
	require.Empty(t, out)
	_, err = newLogcatFilter("", "*:x")
	require.Error(t, err)
}

func TestLogcatFiniteSnapshotFailures(t *testing.T) {
	fatal := errors.New("read failed")
	good := logcatFixture(0, 1, 4, "tag", "visible")
	for _, trial := range []struct {
		name    string
		frames  logcatTestReader
		want    string
		partial bool
	}{
		{"fatal", logcatTestReader{good, {err: fatal}}, "read failed", true},
		{"timeout", logcatTestReader{good, {err: os.ErrDeadlineExceeded}}, "i/o timeout", true},
		{"truncated", logcatTestReader{{flags: syscall.MSG_TRUNC, err: io.EOF}}, "truncated logdr packet", false},
		{"bad header", logcatTestReader{{data: []byte{1}}}, "short logdr frame", false},
		{"over tail", logcatTestReader{good, good}, "exceeded requested tail", true},
	} {
		t.Run(trial.name, func(t *testing.T) {
			out, err := renderLogcatSnapshot(&trial.frames, 1, logcatFilter{global: 2}, "", time.UTC, logcatRenderLimit)
			require.ErrorContains(t, err, trial.want)
			if trial.partial {
				require.Contains(t, out, "visible")
			} else {
				require.Empty(t, out)
			}
		})
	}
}

func TestLogcatAndroidFormatSelection(t *testing.T) {
	const heading = "--------- beginning of main\n"
	for _, trial := range []struct{ format, want string }{
		{"raw;usec", heading + "x\ny"},
		{"threadtime:usec;UTC", heading + "01-01 00:00:02.123456 +0000    12    34 I é      : x\n01-01 00:00:02.123456 +0000    12    34 I é      : y"},
		{"time;epoch;zone;UTC", heading + "                  2.123 I/é      (   12): x\n                  2.123 I/é      (   12): y"},
		{"colour;uid;raw", "unsupported Android logcat format option \"colour\"\nunsupported Android logcat format option \"uid\"\n" + heading + "x\ny"},
		{"America/New_York;tag", "unrecognized or unsupported ANDROID_PRINTF_LOG option \"America/New_York\"\n" + heading + "I/é      : x\nI/é      : y"},
	} {
		t.Run(trial.format, func(t *testing.T) {
			frames := logcatTestReader{logcatFixture(0, 2, 4, "é", "x\ny")}
			out, err := renderLogcatSnapshot(&frames, 1, logcatFilter{global: 2}, trial.format, time.FixedZone("local", 3600), logcatRenderLimit)
			require.NoError(t, err)
			require.Equal(t, trial.want, out)
		})
	}
	longTag := strings.Repeat("x", 180)
	frames := logcatTestReader{logcatFixture(0, 2, 4, longTag, "ok")}
	exactTag, err := newLogcatFilter(longTag, "")
	require.NoError(t, err)
	out, err := renderLogcatSnapshot(&frames, 1, exactTag, "tag", time.UTC, logcatRenderLimit)
	require.NoError(t, err)
	require.Equal(t, heading+"I/"+strings.Repeat("x", 125)+"ok", out)
}

func TestLogcatEmptyMessageIsOneBudgetedLine(t *testing.T) {
	t.Parallel()
	const main = "--------- beginning of main\n"
	const system = "--------- beginning of system\n"
	const prefix = "01-01 00:00:02.123    12    34 I A       : "
	empty := logcatFixture(3, 2, 4, "A", "")
	for _, trial := range []struct {
		name, format, tag, want string
		packets                 logcatTestReader
		limit                   int
		err                     error
	}{
		{"threadtime exact budget", "", "A", system + strings.TrimRight(prefix, " "), logcatTestReader{empty}, len(system + prefix + "\n"), nil},
		{"atomic divider", "", "A", "", logcatTestReader{empty}, len(system+prefix+"\n") - 1, errLogcatOutputLimit},
		{"raw and terminated neighbor", "raw", "", main + "left\n\nright", logcatTestReader{
			logcatFixture(0, 1, 4, "A", "left\n"),
			logcatFixture(0, 2, 4, "A", ""),
			logcatFixture(0, 3, 4, "A", "right"),
		}, len(main + "left\n\nright\n"), nil},
		{"exact tag miss", "", "a", "", logcatTestReader{empty}, logcatRenderLimit, nil},
	} {
		t.Run(trial.name, func(t *testing.T) {
			filter, err := newLogcatFilter(trial.tag, "")
			require.NoError(t, err)
			out, err := renderLogcatSnapshot(&trial.packets, len(trial.packets), filter, trial.format, time.UTC, trial.limit)
			require.ErrorIs(t, err, trial.err)
			require.Equal(t, trial.want, out)
		})
	}
}

func TestLogcatBudgetRejectsWholeExpandedRecord(t *testing.T) {
	frames := logcatTestReader{logcatFixture(0, 2, 4, "A", "keep"), logcatFixture(3, 3, 4, "A", strings.Repeat("\x01\n", 7))}
	out, err := renderLogcatSnapshot(&frames, 2, logcatFilter{global: 2}, "", time.UTC, 100)
	require.ErrorIs(t, err, errLogcatOutputLimit)
	require.Equal(t, "--------- beginning of main\n01-01 00:00:02.123    12    34 I A       : keep", out)
}

func TestLogcatRecoversTextWithoutRelaxingFrameValidation(t *testing.T) {
	frame := logcatFixture(0, 1, 4, "A", "safe!")
	frame.data = frame.data[:len(frame.data)-1]
	binary.LittleEndian.PutUint16(frame.data, uint16(len(frame.data)-28))
	short := logcatFixture(0, 1, 4, "", "")
	short.data = short.data[:29]
	binary.LittleEndian.PutUint16(short.data, 1)
	noTag := logcatFixture(0, 1, 4, "AB", "")
	noTag.data = noTag.data[:31]
	binary.LittleEndian.PutUint16(noTag.data, 3)
	frames := logcatTestReader{short, noTag, frame, logcatFixture(3, 2, 4, "A", "following"), {err: fmt.Errorf("wrapped: %w", io.EOF)}}
	out, err := renderLogcatSnapshot(&frames, 4, logcatFilter{global: 2}, "raw", time.UTC, logcatRenderLimit)
	require.NoError(t, err)
	require.Equal(t, "logcat: skipped text entry too small\nlogcat: skipped text entry has no tag delimiter\n--------- beginning of main\nsafe\n--------- beginning of system\nfollowing", out)
}

func TestLogcatDiagnosticSharesOutputBudget(t *testing.T) {
	frames := logcatTestReader{logcatFixture(0, 2, 4, "A", "unread")}
	out, err := renderLogcatSnapshot(&frames, 1, logcatFilter{global: 2}, "colour;uid", time.UTC, 55)
	require.ErrorIs(t, err, errLogcatOutputLimit)
	require.Equal(t, "unsupported Android logcat format option \"colour\"", out)
	require.Len(t, frames, 1)
}
