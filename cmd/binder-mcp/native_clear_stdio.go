//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"github.com/spf13/pflag"
)

const (
	// modeNativeClearStdio is a distinct, one-shot destructive device entrypoint.
	//
	// Example: the read-only stdio mode never handles this request.
	modeNativeClearStdio = "native-clear-stdio"
	// enableNativeClearFlag opts in to clear on an explicitly selected managed device.
	//
	// Example: auto-discovery is insufficient for a destructive action.
	enableNativeClearFlag = "enable-native-clear"
	// nativeClearSerialFlag names the independent attached destructive target.
	//
	// Example: an attached read serial alone cannot enable clearing.
	nativeClearSerialFlag = "native-clear-serial"
	// nativeClearProtocol guards compatibility before the device executes clear.
	//
	// Example: an old peer must not interpret an unsupported version as a clear.
	nativeClearProtocol = 1
	// nativeClearTimeout includes all default-buffer exchanges plus transport time.
	//
	// Example: allow four 2-second buffer deadlines without replay.
	nativeClearTimeout = 12 * time.Second
)

// remoteClearSerial validates explicit destructive target binding before either transport opens.
//
// Example: attached read and clear serials may both be specified only when equal.
func remoteClearSerial(
	flags *pflag.FlagSet,
	readSerial string,
) (string, error) {
	enabled, err := flags.GetBool(enableNativeClearFlag)
	if err != nil {
		return "", err
	}
	if flags.Changed("proxy") {
		if enabled {
			return "", fmt.Errorf("--%s is only for managed remote mode", enableNativeClearFlag)
		}
		if !flags.Changed(nativeClearSerialFlag) {
			return "", nil
		}
		serial, err := flags.GetString(nativeClearSerialFlag)
		if err != nil {
			return "", err
		}
		if !validClearSerial(serial) {
			return "", fmt.Errorf("--%s requires a nonempty ADB serial without whitespace", nativeClearSerialFlag)
		}
		if readSerial != "" && readSerial != serial {
			return "", fmt.Errorf("--%s and --%s must name the same ADB device", nativeReadSerialFlag, nativeClearSerialFlag)
		}
		return serial, nil
	}
	if flags.Changed(nativeClearSerialFlag) {
		return "", fmt.Errorf("--%s requires --proxy", nativeClearSerialFlag)
	}
	if !enabled {
		return "", nil
	}
	serial, err := flags.GetString("serial")
	if err != nil {
		return "", err
	}
	if !flags.Changed("serial") || !validClearSerial(serial) {
		return "", fmt.Errorf("--%s requires an explicit nonempty --serial", enableNativeClearFlag)
	}
	return serial, nil
}

// validClearSerial accepts a literal nonempty ADB selector without whitespace.
//
// Example: an IP:port serial is legal without reparsing it as a Binder address.
func validClearSerial(value string) bool {
	return value != "" && !strings.ContainsAny(value, " \t\r\n\x00")
}

// nativeClearRequest identifies a compatible no-argument clear exchange.
//
// Example: buffer IDs or path keys are invalid protocol input.
type nativeClearRequest struct {
	Version int `json:"version"`
}

// nativeClearResponse contains one ordered outcome for every Android default buffer.
//
// Example: unknown and skipped are kept distinct in the transport.
type nativeClearResponse struct {
	Version  int                  `json:"version"`
	Outcomes []nativeClearOutcome `json:"outcomes"`
}

// nativeClearOutcome carries a daemon result without collapsing a partial operation.
//
// Example: an acknowledgement has no error detail.
type nativeClearOutcome struct {
	Buffer string            `json:"buffer"`
	Status logcatClearStatus `json:"status"`
	Detail string            `json:"detail,omitempty"`
}

// serveNativeClearStdio allows one strictly versioned clear operation on this device.
//
// Example: malformed or incompatible requests return before opening logd.
func serveNativeClearStdio(
	ctx context.Context,
	in io.Reader,
	out io.Writer,
	dialer logcatControlDialer,
) error {
	req, err := decodeNativeReadJSON[nativeClearRequest](in, nativeReadRequestLimit)
	if err != nil {
		return fmt.Errorf("decode native clear: %w", err)
	}
	if req.Version != nativeClearProtocol {
		return fmt.Errorf("unsupported native clear protocol version %d", req.Version)
	}
	response := nativeClearResponse{Version: nativeClearProtocol}
	for _, outcome := range clearLocalLogcat(ctx, dialer) {
		result := nativeClearOutcome{Buffer: outcome.buffer, Status: outcome.status}
		if outcome.err != nil {
			result.Detail = outcome.err.Error()
		}
		response.Outcomes = append(response.Outcomes, result)
	}
	return json.NewEncoder(out).Encode(response)
}

// decodeNativeClearResponse validates every per-buffer outcome before reporting any as known.
//
// Example: a reply with only main cannot conceal an unknown result for other defaults.
func decodeNativeClearResponse(in io.Reader) ([]logcatClearOutcome, error) {
	reply, err := decodeNativeReadJSON[nativeClearResponse](in, nativeReadRequestLimit)
	if err != nil {
		return nil, err
	}
	if reply.Version != nativeClearProtocol {
		return nil, fmt.Errorf("incompatible native clear protocol %d, want %d", reply.Version, nativeClearProtocol)
	}
	var outcomes []logcatClearOutcome
	for _, buffer := range logcatBufferNames {
		if buffer == "" {
			continue
		}
		i := len(outcomes)
		if i >= len(reply.Outcomes) || reply.Outcomes[i].Buffer != buffer {
			return nil, fmt.Errorf("missing or out-of-order outcome for %s", buffer)
		}
		item := reply.Outcomes[i]
		result := logcatClearOutcome{buffer: item.Buffer, status: item.Status}
		switch item.Status {
		case logcatClearAcknowledged:
			if item.Detail != "" {
				return nil, fmt.Errorf("acknowledged buffer %s has error detail", buffer)
			}
		case logcatClearRejected, logcatClearUnknown, logcatClearSkipped:
			if item.Detail == "" {
				return nil, fmt.Errorf("buffer %s has no failure detail", buffer)
			}
			result.err = errors.New(item.Detail)
		default:
			return nil, fmt.Errorf("buffer %s has unknown status %q", buffer, item.Status)
		}
		outcomes = append(outcomes, result)
	}
	if len(outcomes) != len(reply.Outcomes) {
		return nil, fmt.Errorf("unexpected additional native clear outcomes")
	}
	return outcomes, nil
}

// runRemoteLogcatClear owns the exact fixed ADB exchange and never replays after start.
//
// Example: if a child starts but returns no complete reply, the result is unknown.
func runRemoteLogcatClear(
	ctx context.Context,
	serial string,
) ([]logcatClearOutcome, error) {
	if serial == "" {
		return nil, fmt.Errorf("no selected ADB device for native clear")
	}
	data, err := json.Marshal(nativeClearRequest{Version: nativeClearProtocol})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, nativeClearTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "adb", "-s", serial, "shell", "-T", "-e", "none", "exec", deviceNativeReadPath, "--mode", modeNativeClearStdio)
	cmd.WaitDelay = time.Second
	cmd.Stdin = bytes.NewReader(data)
	cmd.Stderr = os.Stderr
	stdout := nativeReadOutput{limit: nativeReadRequestLimit}
	cmd.Stdout = &stdout
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("native clear not started on ADB device %q: %w", serial, err)
	}
	if err := cmd.Wait(); err != nil {
		return nil, fmt.Errorf("native clear outcome unknown on ADB device %q; do not retry automatically (matching binder-mcp required at %s): %w", serial, deviceNativeReadPath, errors.Join(err, ctx.Err()))
	}
	outcomes, err := decodeNativeClearResponse(&stdout.buffer)
	if err != nil {
		return nil, fmt.Errorf("native clear outcome unknown on ADB device %q; do not retry automatically (ensure matching binder-mcp at %s): %w", serial, deviceNativeReadPath, err)
	}
	return outcomes, nil
}

// registerRemoteNativeClear adds only an explicitly admitted destructive tool.
//
// Example: attached read-only binding never enables this tool.
func registerRemoteNativeClear(
	s *server.MCPServer,
	serial string,
	independent bool,
) {
	if serial == "" {
		return
	}
	target := fmt.Sprintf(" Clears default buffers on the managed ADB device %q.", serial)
	if independent {
		target = fmt.Sprintf(" Clears default buffers on independently configured ADB device %q, not verified against the Binder peer.", serial)
	}
	selected := selectedNativeClear{serial: serial}
	registerClearLogcat(s, target, selected.clearLogcat)
}

// selectedNativeClear binds the destructive handler separately from read authority.
//
// Example: an independently selected read serial cannot enable this handler.
type selectedNativeClear struct {
	serial string
}

// clearLogcat dispatches once only after the client requests a valid clear.
//
// Example: a lost outcome produces a tool error, never a replay.
func (s selectedNativeClear) clearLogcat(
	ctx context.Context,
	request mcp.CallToolRequest,
) (*mcp.CallToolResult, error) {
	if len(request.GetArguments()) != 0 {
		return mcp.NewToolResultError("clear_logcat does not accept arguments"), nil
	}
	outcomes, err := runRemoteLogcatClear(ctx, s.serial)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return logcatClearToolResult(outcomes), nil
}

// serveSelectedLogcatClear serves the ordinary local Android control action.
//
// Example: the fixed child uses its deployed ordinary credentials.
func serveSelectedLogcatClear(ctx context.Context) error {
	return serveNativeClearStdio(ctx, os.Stdin, os.Stdout, &net.Dialer{})
}
