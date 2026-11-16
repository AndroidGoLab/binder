//go:build linux

package main

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/AndroidGoLab/binder/camera"
)

// recordingTestDevice fails its first close and records retries.
//
// Example: emulate a camera service whose disconnect must be retried.
type recordingTestDevice struct {
	closeCalls int
	closeErr error
}

// ConfigureStream accepts the recording configuration.
//
// Example: advance the recording path to frame capture.
func (*recordingTestDevice) ConfigureStream(context.Context, int32, int32, camera.Format) error { return nil }

// WriteFrame returns the context deadline to end a recording.
//
// Example: emulate completion of the requested duration.
func (*recordingTestDevice) WriteFrame(context.Context, io.Writer) error { return context.DeadlineExceeded }

// Close records a shutdown attempt and returns the configured error once.
//
// Example: keep the connection open until a retry succeeds.
func (d *recordingTestDevice) Close(context.Context) error {
	d.closeCalls++
	err := d.closeErr
	d.closeErr = nil
	return err
}

// recordingTestConnection supplies a camera and counts connection closes.
//
// Example: inspect connection ownership across a failed recording cleanup.
type recordingTestConnection struct {
	device *recordingTestDevice
	closeCalls int
	connectErr error
}

// Connect returns the test camera.
//
// Example: begin the same session orchestration used by the CLI.
func (c *recordingTestConnection) Connect(context.Context, string) (recordingDevice, error) {
	return c.device, c.connectErr
}

// Close records connection shutdown.
//
// Example: verify it is not called before the device closes.
func (c *recordingTestConnection) Close(context.Context) error { c.closeCalls++; return nil }

// TestCameraRecordRetainsPendingConnection tests the CLI session boundary.
//
// Example: retry a failed disconnect through the returned error.
func TestCameraRecordRetainsPendingConnection(t *testing.T) {
	t.Parallel()
	failure := errors.New("disconnect failed")
	device := &recordingTestDevice{closeErr: failure}
	conn := &recordingTestConnection{device: device}
	err := runCameraRecordWithConnection(context.Background(), conn, 640, 480, "0", time.Second, io.Discard)
	var pending *camera.PendingCleanupError
	if !errors.As(err, &pending) || !errors.Is(err, failure) {
		t.Fatalf("record error = %v, want pending disconnect failure", err)
	}
	if conn.closeCalls != 0 {
		t.Fatalf("connection closed while cleanup pending: %d", conn.closeCalls)
	}
	if err := pending.Session.Close(context.Background()); err != nil {
		t.Fatalf("retry cleanup: %v", err)
	}
	if device.closeCalls != 2 || conn.closeCalls != 1 {
		t.Fatalf("device closes = %d, connection closes = %d; want 2 and 1", device.closeCalls, conn.closeCalls)
	}
}

// TestCameraRecordRetainsPartialConnect tests cleanup after connection failure.
//
// Example: preserve both the Connect error and the pending cleanup session.
func TestCameraRecordRetainsPartialConnect(t *testing.T) {
	t.Parallel()
	connectFailure := errors.New("connect failed")
	closeFailure := errors.New("cleanup failed")
	device := &recordingTestDevice{closeErr: closeFailure}
	conn := &recordingTestConnection{device: device, connectErr: connectFailure}
	err := runCameraRecordWithConnection(context.Background(), conn, 640, 480, "0", time.Second, io.Discard)
	var pending *camera.PendingCleanupError
	if !errors.As(err, &pending) || !errors.Is(err, connectFailure) || !errors.Is(err, closeFailure) {
		t.Fatalf("record error = %v, want connect and pending cleanup errors", err)
	}
	if conn.closeCalls != 0 {
		t.Fatalf("connection closed while cleanup pending: %d", conn.closeCalls)
	}
	if err := pending.Session.Close(context.Background()); err != nil {
		t.Fatalf("retry cleanup: %v", err)
	}
	if conn.closeCalls != 1 {
		t.Fatalf("connection closes = %d, want 1", conn.closeCalls)
	}
}
