//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"github.com/facebookincubator/go-belt/tool/logger"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

const (
	// logcatMaxEntries bounds both MCP snapshots and device-side native reads.
	//
	// Example: reject 10001 before opening the Android log reader.
	logcatMaxEntries = 10000
	// getLogcatTool names the native finite log snapshot tool.
	//
	// Example: validate a tools/call for get_logcat before dispatch.
	getLogcatTool = "get_logcat"
	// clearLogcatTool names the explicitly admitted native clear tool.
	//
	// Example: its call accepts no argument fields.
	clearLogcatTool = "clear_logcat"
)

// newNativeMCPServer installs pre-decode validation on the local and remote MCP servers.
//
// Example: both servers reject explicit null arguments before tool dispatch.
func newNativeMCPServer() *server.MCPServer {
	hooks := &server.Hooks{}
	hooks.AddOnRequestInitialization(validateNativeMCPArguments)
	return server.NewMCPServer("binder-mcp", "1.0.0",
		server.WithToolCapabilities(false), server.WithRecovery(), server.WithHooks(hooks))
}

// serveNativeMCPStdio preserves the command context while retaining signal cancellation.
//
// Example: local and remote MCP logcat requests use the configured request logger.
func serveNativeMCPStdio(
	ctx context.Context,
	mcpServer *server.MCPServer,
) error {
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	stdio := server.NewStdioServer(mcpServer)
	sink := stdioErrorSink(logger.FromCtx(ctx).Errorf)
	server.WithErrorLogger(log.New(sink, "", 0))(stdio)
	return stdio.Listen(ctx, os.Stdin, os.Stdout)
}

// stdioErrorSink adapts the contextual error method to the SDK's stdlib logger.
//
// Example: a failed JSON-RPC write goes to the configured diagnostics, never the reply stream.
type stdioErrorSink func(format string, args ...any)

// Write forwards one stdlib log record without adding a separate prefix or timestamp.
//
// Example: the context logger supplies the usual level and record metadata.
func (sink stdioErrorSink) Write(record []byte) (int, error) {
	sink("%s", bytes.TrimSuffix(record, []byte{'\n'}))
	return len(record), nil
}

// validateNativeMCPArguments checks native log tool requests before SDK normalization.
//
// Example: an omitted argument object is not the same request as JSON null.
func validateNativeMCPArguments(
	_ context.Context,
	_ any,
	message any,
) error {
	raw, ok := message.(json.RawMessage)
	if !ok {
		return fmt.Errorf("expected raw MCP request")
	}
	var envelope struct {
		Method mcp.MCPMethod `json:"method"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return err
	}
	if envelope.Method != mcp.MethodToolsCall {
		return nil
	}
	var request struct {
		Params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		} `json:"params"`
	}
	if err := json.Unmarshal(raw, &request); err != nil {
		return err
	}
	call := request.Params
	switch call.Name {
	case clearLogcatTool, getLogcatTool:
	default:
		return nil
	}

	if len(call.Arguments) == 0 {
		return nil
	}
	var args map[string]json.RawMessage
	if err := json.Unmarshal(call.Arguments, &args); err != nil || args == nil {
		return fmt.Errorf("%s arguments must be an object when provided", call.Name)
	}
	if call.Name == clearLogcatTool {
		if len(args) != 0 {
			return fmt.Errorf("%s does not accept arguments", clearLogcatTool)
		}
		return nil
	}
	if lines := args["lines"]; len(lines) != 0 {
		if bytes.Equal(lines, []byte("null")) {
			return fmt.Errorf("lines cannot be null")
		}
		if (lines[0] == '-' || lines[0] >= '0' && lines[0] <= '9') && !isIntegralJSONNumber(json.Number(lines)) {
			return fmt.Errorf("lines must be an exact integer")
		}
	}
	if bytes.Equal(args["tag"], []byte("null")) {
		return fmt.Errorf("tag cannot be null")
	}
	return nil
}

// parseLogcatArguments interprets a finite native log snapshot with omission-only defaults.
//
// Example: an explicitly empty tag retains the ordinary target-local filter.
func parseLogcatArguments(raw any) (nativeLogcatRequest, error) {
	request := nativeLogcatRequest{Lines: defaultLogcatLines}
	if raw == nil {
		return request, nil
	}
	args, ok := raw.(map[string]any)
	if !ok {
		return nativeLogcatRequest{}, fmt.Errorf("%s arguments must be an object when provided", getLogcatTool)
	}
	if value, present := args["lines"]; present {
		lines, err := parseLogcatLines(value)
		if err != nil {
			return nativeLogcatRequest{}, err
		}
		request.Lines = lines
	}
	if value, present := args["tag"]; present {
		tag, ok := value.(string)
		if !ok {
			return nativeLogcatRequest{}, fmt.Errorf("tag must be a string")
		}
		request.Tag = tag
	}
	return request, nil
}

// parseLogcatLines validates a numeric entry bound before converting it to int.
//
// Example: decimal and exponent spellings of the same integral count are accepted.
func parseLogcatLines(value any) (int, error) {
	lines, ok := value.(float64)
	if !ok || !(lines >= 1 && lines <= logcatMaxEntries && lines == math.Trunc(lines)) {
		return 0, fmt.Errorf("lines must be an integer between 1 and %d", logcatMaxEntries)
	}
	return int(lines), nil
}

// isIntegralJSONNumber checks the decimal token before float64 can round it.
//
// Example: 1.000e2 is integral, while 1.00000000000000001 is not.
func isIntegralJSONNumber(number json.Number) bool {
	digits := string(number)
	exponent := 0
	if index := strings.IndexAny(digits, "eE"); index >= 0 {
		value, err := strconv.Atoi(digits[index+1:])
		if err != nil {
			return false
		}
		exponent, digits = value, digits[:index]
	}
	trailingZeros := len(digits) - len(strings.TrimRight(digits, "0"))
	fractionDigits := 0
	if point := strings.IndexByte(digits, '.'); point >= 0 {
		fractionDigits = len(digits) - point - 1
		if fractionDigits == trailingZeros {
			// The decimal point is not a digit; count integer trailing zeros as well.
			whole := digits[:point]
			trailingZeros += len(whole) - len(strings.TrimRight(whole, "0"))
		}
	}
	return exponent >= fractionDigits-trailingZeros
}
