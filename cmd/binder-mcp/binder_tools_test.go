//go:build linux

package main

import (
	"context"
	"os"
	"syscall"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/AndroidGoLab/binder/servicemanager"
	"github.com/AndroidGoLab/binder/settings"
)

// dumpingBinder answers DUMP_TRANSACTION by writing its text to the
// received descriptor, as BBinder::onTransact does.
type dumpingBinder struct {
	binder.IBinder
	text string
}

func (b *dumpingBinder) Transact(
	_ context.Context,
	code binder.TransactionCode,
	_ binder.TransactionFlags,
	data *parcel.Parcel,
) (*parcel.Parcel, error) {
	if code != binder.DumpTransaction {
		return nil, syscall.ENOSYS
	}
	fd, err := data.ReadFileDescriptor()
	if err != nil {
		return nil, err
	}
	dup, err := syscall.Dup(int(fd))
	if err != nil {
		return nil, err
	}
	w := os.NewFile(uintptr(dup), "dump")
	defer w.Close()
	if _, err := w.WriteString(b.text); err != nil {
		return nil, err
	}
	return parcel.New(), nil
}

// fakeLookup serves fixed binders by name.
type fakeLookup map[servicemanager.ServiceName]binder.IBinder

func (l fakeLookup) ListServices(context.Context) ([]servicemanager.ServiceName, error) {
	return nil, nil
}

func (l fakeLookup) CheckService(_ context.Context, name servicemanager.ServiceName) (binder.IBinder, error) {
	return l[name], nil
}

func callTool(args map[string]any) mcp.CallToolRequest {
	var request mcp.CallToolRequest
	request.Params.Arguments = args
	return request
}

func resultText(t *testing.T, result *mcp.CallToolResult) string {
	t.Helper()
	require.Len(t, result.Content, 1)
	text, ok := result.Content[0].(mcp.TextContent)
	require.True(t, ok, "content %T", result.Content[0])
	return text.Text
}

// The dump comes from the service binder, not from a dumpsys process.
func TestDumpServiceUsesBinderDump(t *testing.T) {
	ts := &ToolSet{sm: fakeLookup{"fake.service": &dumpingBinder{text: "fake dump\n"}}}

	result, err := ts.handleDumpService(context.Background(), callTool(map[string]any{"service": "fake.service"}))
	require.NoError(t, err)
	require.False(t, result.IsError, resultText(t, result))
	require.Equal(t, "fake dump\n", resultText(t, result))

	result, err = ts.handleDumpService(context.Background(), callTool(map[string]any{"service": "absent"}))
	require.NoError(t, err)
	require.True(t, result.IsError)
	require.Contains(t, resultText(t, result), `service "absent" not found`)
}

func TestFormatSettingsList(t *testing.T) {
	require.Equal(t, "a=1\nb=\nc=null\n", formatSettingsList([]settings.Setting{
		{Name: "c", Value: "null"},
		{Name: "a", Value: "1"},
		{Name: "b"},
	}))
	require.Empty(t, formatSettingsList(nil))
}

func TestRequireSettingsTable(t *testing.T) {
	table, err := requireSettingsTable(callTool(map[string]any{"namespace": "secure"}))
	require.NoError(t, err)
	require.Equal(t, settings.TableSecure, table)

	_, err = requireSettingsTable(callTool(map[string]any{"namespace": "system; reboot"}))
	require.ErrorContains(t, err, "unknown settings namespace")
}

// Without an activity service the settings tools fail over binder instead
// of running a settings process.
func TestSettingsToolsNeedActivityService(t *testing.T) {
	ts := &ToolSet{sm: fakeLookup{}}
	result, err := ts.handleListSettings(context.Background(), callTool(map[string]any{"namespace": "global"}))
	require.NoError(t, err)
	require.True(t, result.IsError)
	require.Contains(t, resultText(t, result), "activity service unavailable")
}
