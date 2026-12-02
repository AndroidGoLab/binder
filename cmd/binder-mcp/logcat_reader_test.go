//go:build linux

package main

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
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
	out, err := renderLogcatSnapshot(&frames, 3, filter, "", time.UTC)
	require.NoError(t, err)
	require.Equal(t, "--------- beginning of system\n01-01 00:00:02.123    12    34 I A       : one\n01-01 00:00:02.123    12    34 I A       : two\n--------- beginning of main\n01-01 00:00:01.123    12    34 W B       : other\n01-01 00:00:00.123    12    34 E A       : three", out)
	frames = logcatTestReader{logcatFixture(3, 2, 4, "A", "one"), logcatFixture(0, 1, 5, "B", "other")}
	filter, err = newLogcatFilter("A", "*:x")
	require.NoError(t, err)
	out, err = renderLogcatSnapshot(&frames, 2, filter, "invalid,raw", time.UTC)
	require.NoError(t, err)
	require.Equal(t, "invalid format in ANDROID_PRINTF_LOG 'invalid'\n--------- beginning of system\none", out)
	frames = logcatTestReader{logcatFixture(3, 2, 4, "A", "one")}
	filter, err = newLogcatFilter("B", "")
	require.NoError(t, err)
	out, err = renderLogcatSnapshot(&frames, 1, filter, "", time.UTC)
	require.NoError(t, err)
	require.Empty(t, out)
	_, err = newLogcatFilter("", "*:x")
	require.Error(t, err)
}

func TestLogcatFiniteSnapshotFailures(t *testing.T) {
	fatal := errors.New("read failed")
	good := logcatFixture(0, 1, 4, "tag", "visible")
	for _, trial := range []struct {
		name   string
		frames logcatTestReader
		want   string
	}{
		{"fatal", logcatTestReader{good, {err: fatal}}, "read failed"},
		{"truncated", logcatTestReader{{flags: syscall.MSG_TRUNC, err: io.EOF}}, "truncated logdr packet"},
		{"bad header", logcatTestReader{{data: []byte{1}}}, "short logdr frame"},
		{"over tail", logcatTestReader{good, good}, "exceeded requested tail"},
	} {
		t.Run(trial.name, func(t *testing.T) {
			out, err := renderLogcatSnapshot(&trial.frames, 1, logcatFilter{global: 2}, "", time.UTC)
			require.ErrorContains(t, err, trial.want)
			require.Empty(t, out)
		})
	}
}
