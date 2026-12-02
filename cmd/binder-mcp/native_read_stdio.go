//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"github.com/spf13/pflag"

	"github.com/AndroidGoLab/binder/interop/gadb/runner"
)

const (
	// modeNativeReadStdio selects the one-shot internal device protocol.
	//
	// Example: a selected ADB shell runs this mode without opening Binder.
	modeNativeReadStdio = "native-read-stdio"
	// nativeReadSerialFlag names the optional independent attached read target.
	//
	// Example: opt in without implying serial identity with the Binder peer.
	nativeReadSerialFlag = "native-read-serial"
	// nativeReadProtocol is checked by both ends of a one-shot exchange.
	//
	// Example: an old device binary cannot be mistaken for an empty result.
	nativeReadProtocol = 1
	// deviceNativeReadPath is the installed device MCP executable.
	//
	// Example: use the same path as the ordinary device installation.
	deviceNativeReadPath = "/data/local/tmp/binder-mcp"
	// nativeReadRequestLimit bounds the entire typed request.
	//
	// Example: reject input exceeding 16 KiB before dispatch.
	nativeReadRequestLimit = 16 << 10
	// nativeReadResponseLimit bounds buffered stdout from the selected peer.
	//
	// Example: a huge listing is an error, not truncated successful output.
	nativeReadResponseLimit = 16 << 20
	// nativeReadTimeout bounds one selected-device operation and its ADB child.
	//
	// Example: an absent peer does not leave a streaming handler open indefinitely.
	nativeReadTimeout = 8 * time.Second
)

// attachedNativeReadSerial validates the independent binding before either transport is opened.
//
// Example: managed mode rejects an independent serial instead of overriding its device.
func attachedNativeReadSerial(flags *pflag.FlagSet) (string, error) {
	if !flags.Changed(nativeReadSerialFlag) {
		return "", nil
	}
	if !flags.Changed("proxy") {
		return "", fmt.Errorf("--%s requires --proxy", nativeReadSerialFlag)
	}
	serial, err := flags.GetString(nativeReadSerialFlag)
	if err != nil {
		return "", err
	}
	if !validADBSerial(serial) {
		return "", fmt.Errorf("--%s requires a nonempty ADB serial without whitespace", nativeReadSerialFlag)
	}
	return serial, nil
}

// validADBSerial accepts a nonempty literal selector without whitespace or NUL.
//
// Example: a network device's host:port is passed through unchanged.
func validADBSerial(value string) bool {
	return value != "" && !strings.ContainsAny(value, " \t\r\n\x00")
}

// nativeADBTarget holds one admitted serial and its ADB server authority.
//
// Example: attached tools leave the independently configured ADB endpoint intact.
type nativeADBTarget struct {
	attachedSerial string
	managed        *runner.NativeADBBinding
}

// serial names the admitted target without re-resolving it.
//
// Example: managed error messages name the literal device already selected for the session.
func (t nativeADBTarget) serial() string {
	if t.managed != nil {
		return t.managed.Serial()
	}
	return t.attachedSerial
}

// run executes the fixed native operation through its independently admitted or managed route.
//
// Example: missing managed authority never falls through to the independently configured adb client.
func (t nativeADBTarget) run(
	ctx context.Context,
	op runner.NativeADBOperation,
	data []byte,
	out io.Writer,
) (bool, error) {
	input := bytes.NewReader(data)
	if t.managed != nil {
		return t.managed.Run(ctx, op, input, out, os.Stderr)
	}
	if t.attachedSerial == "" {
		return false, fmt.Errorf("no selected ADB device")
	}
	var mode string
	switch op {
	case runner.NativeADBRead:
		mode = modeNativeReadStdio
	case runner.NativeADBClear:
		mode = modeNativeClearStdio
	default:
		return false, fmt.Errorf("invalid native operation %d", op)
	}
	cmd := exec.CommandContext(ctx, "adb", "-s", t.attachedSerial, "shell", "-T", "-e", "none", "exec", deviceNativeReadPath, "--mode", mode)
	cmd.WaitDelay = time.Second
	cmd.Stdin = input
	cmd.Stdout = out
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return false, err
	}
	return true, errors.Join(cmd.Wait(), ctx.Err())
}

// nativeReadRequest is a closed union: exactly one typed payload is present.
//
// Example: list_directory cannot supply a command or logcat arguments.
type nativeReadRequest struct {
	Version   int                     `json:"version"`
	Logcat    *nativeLogcatRequest    `json:"get_logcat,omitempty"`
	Directory *nativeDirectoryRequest `json:"list_directory,omitempty"`
}

// nativeLogcatRequest selects the finite tail and exact optional tag.
//
// Example: a 100-entry window filtered by ActivityManager.
type nativeLogcatRequest struct {
	Lines int    `json:"lines"`
	Tag   string `json:"tag"`
}

// nativeDirectoryRequest carries a literal path, never a shell argument.
//
// Example: whitespace and metacharacters remain part of the path.
type nativeDirectoryRequest struct {
	Path string `json:"path"`
}

// nativeReadResponse preserves empty successful output separately from tool errors.
//
// Example: a log tag miss returns an empty text string without Error.
type nativeReadResponse struct {
	Version int     `json:"version"`
	Text    *string `json:"text"`
	Error   string  `json:"error,omitempty"`
}

// decodeNativeReadJSON checks a bounded, single strict JSON message.
//
// Example: a second message, unknown field or oversized object is a protocol failure.
func decodeNativeReadJSON[T any](
	reader io.Reader,
	limit int,
) (T, error) {
	var value T
	data, err := io.ReadAll(io.LimitReader(reader, int64(limit)+1))
	if err != nil {
		return value, err
	}
	if len(data) > limit {
		return value, fmt.Errorf("native read message exceeds %d bytes", limit)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return value, err
	}
	if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return value, fmt.Errorf("expected precisely one native read message")
	}
	return value, nil
}

// serveNativeReadStdio dispatches a single device read and writes only the reply on stdout.
//
// Example: input EOF ends the request rather than exposing another operation.
func serveNativeReadStdio(
	ctx context.Context,
	in io.Reader,
	out io.Writer,
) error {
	req, err := decodeNativeReadJSON[nativeReadRequest](in, nativeReadRequestLimit)
	if err != nil {
		return fmt.Errorf("decode native read: %w", err)
	}
	if req.Version != nativeReadProtocol {
		return fmt.Errorf("unsupported native read protocol version %d", req.Version)
	}
	var text string
	switch {
	case req.Logcat != nil && req.Directory == nil:
		text, err = readLocalLogcat(ctx, req.Logcat.Lines, req.Logcat.Tag)
	case req.Directory != nil && req.Logcat == nil:
		text, err = listDirectory(req.Directory.Path)
	default:
		return fmt.Errorf("expected one native read operation")
	}
	return writeNativeReadResponse(out, text, err)
}

// writeNativeReadResponse preserves bounded partial text alongside a typed terminal error.
//
// Example: a peer may return completed records and an output limit error.
func writeNativeReadResponse(
	out io.Writer,
	text string,
	err error,
) error {
	response := nativeReadResponse{Version: nativeReadProtocol, Text: &text}
	if err != nil {
		response.Error = err.Error()
	}
	data, err := json.Marshal(response)
	if err != nil {
		return err
	}
	if len(data) > nativeReadResponseLimit {
		return fmt.Errorf("native read response exceeds %d bytes", nativeReadResponseLimit)
	}
	_, err = out.Write(data)
	return err
}

// nativeReadOutput buffers a reply up to the protocol response limit.
//
// Example: a faulty peer cannot stream unbounded stdout into the host.
type nativeReadOutput struct {
	buffer bytes.Buffer
	limit  int
}

// Write rejects overflow without producing a partial successful reply.
//
// Example: malformed output larger than the response limit fails the ADB exchange.
func (b *nativeReadOutput) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.buffer.Len() {
		return 0, fmt.Errorf("native stdio response exceeds %d bytes", b.limit)
	}
	return b.buffer.Write(p)
}

// runRemoteNativeRead owns only a single ADB child and waits for it on every started path.
//
// Example: cancellation closes this read's streams, not a managed Binder session.
func runRemoteNativeRead(
	ctx context.Context,
	target nativeADBTarget,
	req nativeReadRequest,
) (string, error) {
	if target.serial() == "" {
		return "", fmt.Errorf("no selected ADB device for native read")
	}
	req.Version = nativeReadProtocol
	data, err := json.Marshal(req)
	if err != nil {
		return "", err
	}
	if len(data) > nativeReadRequestLimit {
		return "", fmt.Errorf("native read request exceeds %d bytes", nativeReadRequestLimit)
	}
	ctx, cancel := context.WithTimeout(ctx, nativeReadTimeout)
	defer cancel()
	stdout := nativeReadOutput{limit: nativeReadResponseLimit}
	if _, err := target.run(ctx, runner.NativeADBRead, data, &stdout); err != nil {
		return "", fmt.Errorf("native read on ADB device %q failed (requires a matching binder-mcp at %s): %w", target.serial(), deviceNativeReadPath, err)
	}
	response, err := decodeNativeReadJSON[nativeReadResponse](&stdout.buffer, nativeReadResponseLimit)
	if err != nil {
		return "", fmt.Errorf("invalid native read reply from ADB device %q (install matching binder-mcp at %s): %w", target.serial(), deviceNativeReadPath, err)
	}
	if response.Version != nativeReadProtocol {
		return "", fmt.Errorf("incompatible native read peer on ADB device %q: protocol %d, want %d (install matching binder-mcp at %s)", target.serial(), response.Version, nativeReadProtocol, deviceNativeReadPath)
	}
	if response.Text == nil {
		return "", fmt.Errorf("invalid native read reply from ADB device %q: missing text", target.serial())
	}
	if response.Error != "" {
		return *response.Text, errors.New(response.Error)
	}
	return *response.Text, nil
}

// registerRemoteNativeReads binds both read-only tools to the already selected serial.
//
// Example: an attached TCP proxy is admitted only with an operator-bound read serial.
func registerRemoteNativeReads(
	s *server.MCPServer,
	target nativeADBTarget,
) {
	serial := target.serial()
	if serial == "" {
		return
	}
	description := fmt.Sprintf(" Reads the managed ADB device %q.", serial)
	if target.managed == nil {
		description = fmt.Sprintf(" Reads the independently configured ADB device %q; its identity is not verified against the Binder peer.", serial)
	}
	selected := selectedNativeReads{target: target}
	registerGetLogcat(s, description, selected)
	registerListDirectory(s, description, selected.listDirectory)
}

// selectedNativeReads binds read-only handlers to one already selected ADB serial.
//
// Example: the directory tool cannot fall back to the host filesystem.
type selectedNativeReads struct {
	target nativeADBTarget
}

// readLogcat reads a typed finite log snapshot from the selected device.
//
// Example: a tag miss is an empty success.
func (s selectedNativeReads) readLogcat(
	ctx context.Context,
	query nativeLogcatRequest,
) (string, error) {
	return runRemoteNativeRead(ctx, s.target, nativeReadRequest{Logcat: &query})
}

// listDirectory lists the supplied literal path on the selected device.
//
// Example: a missing path is a tool error with no host fallback.
func (s selectedNativeReads) listDirectory(
	ctx context.Context,
	request mcp.CallToolRequest,
) (*mcp.CallToolResult, error) {
	path, err := request.RequireString("path")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	text, err := runRemoteNativeRead(ctx, s.target, nativeReadRequest{Directory: &nativeDirectoryRequest{Path: path}})
	return nativeReadToolResult("list directory", text, err), nil
}

// nativeReadToolResult maps a typed reply into MCP text or tool error.
//
// Example: a successful empty string remains successful.
func nativeReadToolResult(
	operation string,
	text string,
	err error,
) *mcp.CallToolResult {
	if err != nil {
		message := operation + ": " + err.Error()
		if text != "" {
			message += "\nPartial output before failure:\n" + text
		}
		return mcp.NewToolResultError(message)
	}
	return mcp.NewToolResultText(text)
}
