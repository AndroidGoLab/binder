//go:build linux

package main

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestManagedNativeStreamRequiresCompleteTerminalStatus(t *testing.T) {
	t.Parallel()
	const reply = `{"version":1,"text":"literal directory result"}`
	for _, tc := range []struct {
		name string
		tail []byte
		want string
	}{
		{name: "complete", tail: inertNativePacket(3, []byte{0})},
		{name: "missing", want: "exit status"},
		{name: "short", tail: []byte{3, 1, 0, 0, 0}, want: "exit status"},
		{name: "remote failure", tail: inertNativePacket(3, []byte{42}), want: "exit status 42"},
		{name: "trailing", tail: append(inertNativePacket(3, []byte{0}), inertNativePacket(1, []byte("surplus"))...), want: "after exit"},
		{name: "oversize diagnostic", tail: inertNativePacket(2, bytes.Repeat([]byte{'x'}, (16<<10)+1)), want: "stderr"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			packets := append(inertNativePacket(1, []byte(reply)), inertNativePacket(2, []byte("separate diagnostic"))...)
			var out, diag bytes.Buffer
			err := readManagedNativeOutput(bytes.NewReader(append(packets, tc.tail...)), &out, &diag, nativeReadResponseLimit)
			require.Equal(t, reply, out.String())
			require.Equal(t, "separate diagnostic", diag.String())
			if tc.want != "" {
				require.ErrorContains(t, err, tc.want)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestManagedNativeRequestUsesTypedStdinAndEOF(t *testing.T) {
	t.Parallel()
	req := []byte(`{"version":1,"list_directory":{"path":"a literal;$(false)"}}`)
	var sent bytes.Buffer
	require.NoError(t, writeManagedNativeInput(&sent, req))
	want := append(inertNativePacket(0, req), inertNativePacket(4, nil)...)
	require.Equal(t, want, sent.Bytes())
}

func inertNativePacket(channel byte, data []byte) []byte {
	out := []byte{channel, 0, 0, 0, 0}
	binary.LittleEndian.PutUint32(out[1:], uint32(len(data)))
	return append(out, data...)
}
