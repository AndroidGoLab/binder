//go:build linux

package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"github.com/facebookincubator/go-belt/tool/logger"
)

// logcatClearTimeout bounds one fixed control exchange.
//
// Example: a missing acknowledgement becomes unknown instead of a retry.
const logcatClearTimeout = 2 * time.Second

// logcatClearOutcome records what is known about one requested buffer.
//
// Example: loss of a complete reply after send is distinct from a failed dial.
type logcatClearOutcome struct {
	buffer string
	status logcatClearStatus
	err    error
}

// logcatClearStatus describes whether the daemon acknowledged the operation.
//
// Example: an explicit busy response is not an unknown submission.
type logcatClearStatus string

const (
	// logcatClearAcknowledged means the daemon sent the complete success reply.
	//
	// Example: acknowledgement does not disclose affected UIDs.
	logcatClearAcknowledged logcatClearStatus = "acknowledged"
	// logcatClearRejected means a known failure occurred or the daemon rejected the request.
	//
	// Example: failure to open the control socket did not submit a command.
	logcatClearRejected logcatClearStatus = "failed"
	// logcatClearUnknown means submission may have succeeded but its outcome was lost.
	//
	// Example: EOF before a NUL delimiter leaves an unknown result.
	logcatClearUnknown logcatClearStatus = "unknown"
	// logcatClearSkipped means cancellation prevented starting this buffer.
	//
	// Example: no further sockets are opened once the request is cancelled.
	logcatClearSkipped logcatClearStatus = "skipped"
)

// logcatControlDialer opens only a logd control connection for the production caller.
//
// Example: host fixtures exercise framing using a connected in-memory pair.
type logcatControlDialer interface {
	// DialContext opens a control socket bound to the current request lifetime.
	//
	// Example: callers dial Android's logd endpoint, not the logdr read socket.
	DialContext(
		ctx context.Context,
		network string,
		address string,
	) (net.Conn, error)
}

// clearLocalLogcat attempts each selected default Android buffer once.
//
// Example: successful replies acknowledge requests using the current credentials.
func clearLocalLogcat(
	ctx context.Context,
	dialer logcatControlDialer,
) []logcatClearOutcome {
	var outcomes []logcatClearOutcome
	for id, name := range logcatBufferNames {
		if name == "" {
			continue
		}
		result := logcatClearOutcome{buffer: name}
		if err := ctx.Err(); err != nil {
			result.status, result.err = logcatClearSkipped, err
		} else {
			result.status, result.err = clearOneLogcatBuffer(ctx, dialer, logcatBuffer(id))
		}
		outcomes = append(outcomes, result)
	}
	return outcomes
}

// clearOneLogcatBuffer submits a single fixed logd command, then waits for a bounded full reply.
//
// Example: receiving a fragment of success without NUL never acknowledges the operation.
func clearOneLogcatBuffer(
	ctx context.Context,
	dialer logcatControlDialer,
	buffer logcatBuffer,
) (logcatClearStatus, error) {
	ctx, cancel := context.WithTimeout(ctx, logcatClearTimeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	conn, err := dialer.DialContext(ctx, "unix", "/dev/socket/logd")
	if err != nil {
		return logcatClearRejected, fmt.Errorf("connect: %w", err)
	}
	// Close the exchange without changing any acknowledged daemon result.
	//
	// Example: a cleanup failure does not authorize replay after an ACK.
	defer func() {
		if err := conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			logger.Warnf(ctx, "close logd control: %v", err)
		}
	}()
	stop := context.AfterFunc(ctx,
		// Interrupt a pending exchange when the owner cancels this request.
		//
		// Example: no later buffer is opened after cancellation.
		func() {
			if err := conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
				logger.Warnf(ctx, "interrupt logd control: %v", err)
			}
		})
	defer stop()
	if err := conn.SetDeadline(deadline); err != nil {
		return logcatClearRejected, fmt.Errorf("set control deadline: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return logcatClearSkipped, err
	}
	request := fmt.Sprintf("clear %d\x00", buffer)
	n, err := io.WriteString(conn, request)
	if err != nil || n != len(request) {
		if err == nil {
			err = io.ErrShortWrite
		}
		if n == 0 {
			return logcatClearRejected, fmt.Errorf("send request: %w", err)
		}
		return logcatClearUnknown, fmt.Errorf("incomplete send: %w", err)
	}
	reply, err := bufio.NewReaderSize(io.LimitReader(conn, 128), 128).ReadString(0)
	if err != nil {
		return logcatClearUnknown, fmt.Errorf("read complete acknowledgement: %w", err)
	}
	switch reply {
	case "success\x00":
		return logcatClearAcknowledged, nil
	case "busy\x00":
		return logcatClearRejected, fmt.Errorf("logd is busy")
	case "Permission Denied\x00", "permission denied\x00":
		return logcatClearRejected, fmt.Errorf("logd denied the request")
	default:
		return logcatClearUnknown, fmt.Errorf("unexpected logd acknowledgement %q", strings.TrimSuffix(reply, "\x00"))
	}
}
