//go:build linux

package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNativeReadReplyRejectsRepeatedEffectiveFields(t *testing.T) {
	t.Parallel()
	for _, reply := range []string{
		`{"version":1,"version":1,"text":"record"}`,
		`{"version":1,"text":"partial","TEXT":"replacement"}`,
		`{"version":1,"text":null,"\u0074ext":"replacement"}`,
		`{"version":1,"text":"partial","error":"first","Error":"second"}`,
	} {
		_, err := decodeNativeStdioJSONFromReader[nativeReadResponse](strings.NewReader(reply), nativeReadResponseLimit)
		assert.Error(t, err, reply)
	}

	reply, err := decodeNativeStdioJSONFromReader[nativeReadResponse](strings.NewReader(`{"VERSION":1,"\u0074ext":"retained","error":"partial failure"}`), nativeReadResponseLimit)
	require.NoError(t, err)
	require.NotNil(t, reply.Text)
	require.Equal(t, "retained", *reply.Text)
	require.Equal(t, "partial failure", reply.Error)
}

func TestNativeClearReplyRejectsRepeatedEffectiveFields(t *testing.T) {
	t.Parallel()
	const remaining = `,{"buffer":"system","status":"failed","detail":"busy"},{"buffer":"crash","status":"unknown","detail":"lost"},{"buffer":"kernel","status":"skipped","detail":"cancelled"}]}`
	for _, reply := range []string{
		`{"version":1,"Outcomes":null,"outcomes":[{"buffer":"main","status":"acknowledged"}` + remaining,
		`{"version":1,"outcomes":[{"buffer":"main","status":"unknown","\u017ftatus":"acknowledged"}` + remaining,
		`{"version":1,"outcomes":[{"buffer":"main","status":"failed","detail":"busy","\u0044etail":"lost"}` + remaining,
	} {
		outcomes, err := decodeNativeClearResponse(strings.NewReader(reply))
		assert.Error(t, err, reply)
		assert.Empty(t, outcomes)
	}

	outcomes, err := decodeNativeClearResponse(strings.NewReader(`{"version":1,"OUTCOMES":[{"buffer":"main","\u017ftatus":"acknowledged"}` + remaining))
	require.NoError(t, err)
	require.Len(t, outcomes, 4)
	require.Equal(t, logcatClearAcknowledged, outcomes[0].status)
	require.Equal(t, logcatClearRejected, outcomes[1].status)
	require.Equal(t, logcatClearUnknown, outcomes[2].status)
	require.Equal(t, logcatClearSkipped, outcomes[3].status)
	require.ErrorContains(t, outcomes[1].err, "busy")
	require.ErrorContains(t, outcomes[2].err, "lost")
}
