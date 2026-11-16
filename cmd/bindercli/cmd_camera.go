//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/AndroidGoLab/binder/camera"
	"github.com/spf13/cobra"
)

func newCameraCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "camera",
		Short: "Camera capture commands",
	}

	cmd.AddCommand(newCameraRecordCmd())

	return cmd
}

func newCameraRecordCmd() *cobra.Command {
	var (
		width    int
		height   int
		cameraID string
		duration time.Duration
	)

	cmd := &cobra.Command{
		Use:   "record",
		Short: "Record raw YUV frames from a camera to stdout",
		Long: `Record captures camera frames and writes raw YUV (NV12/YCbCr_420_888)
data to stdout. Status messages go to stderr.

Example:
  bindercli camera record --width 1920 --height 1920 --duration 5s > output.yuv
  bindercli camera record | ffmpeg -f rawvideo -pix_fmt nv12 -s 1920x1920 -i - output.mp4`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runCameraRecord(
				cmd,
				int32(width),
				int32(height),
				cameraID,
				duration,
				os.Stdout,
			)
		},
	}

	cmd.Flags().IntVar(&width, "width", 1920, "capture width in pixels")
	cmd.Flags().IntVar(&height, "height", 1920, "capture height in pixels")
	cmd.Flags().StringVar(&cameraID, "camera", "0", "camera device ID")
	cmd.Flags().DurationVar(&duration, "duration", 10*time.Second, "recording duration")

	return cmd
}

// recordingDevice supplies the camera operations used by a recording.
//
// Example: a camera.Device captures frames and supports ordered shutdown.
type recordingDevice interface {
	camera.DeviceCleanup
	// ConfigureStream prepares the capture buffers.
	//
	// Example: configure a YCbCr stream before writing frames.
	ConfigureStream(context.Context, int32, int32, camera.Format) error
	// WriteFrame writes one captured frame.
	//
	// Example: write raw pixels directly to the output.
	WriteFrame(context.Context, io.Writer) error
}

// recordingConnection owns the transport used by a recording.
//
// Example: connect a camera while retaining its binder driver.
type recordingConnection interface {
	camera.Connection
	// Connect opens the camera and returns any pending device on failure.
	//
	// Example: retain a partially opened camera for cleanup.
	Connect(context.Context, string) (recordingDevice, error)
}

// binderRecordingConnection connects cameras over a binder connection.
//
// Example: wrap the connection opened by the command.
type binderRecordingConnection struct {
	*Conn
}

// Connect opens a camera using the borrowed binder transport.
//
// Example: connect camera zero for a recording.
func (c *binderRecordingConnection) Connect(ctx context.Context, id string) (recordingDevice, error) {
	device, err := camera.Connect(ctx, c.SM, c.Transport, id)
	if device == nil {
		return nil, err
	}
	return device, err
}

// runCameraRecord captures raw YUV frames until the recording duration expires.
//
// Example: stream a camera recording to an output writer.
func runCameraRecord(
	cmd *cobra.Command,
	width int32,
	height int32,
	cameraID string,
	duration time.Duration,
	output io.Writer,
) error {
	conn, err := OpenConn(cmd.Context(), cmd)
	if err != nil {
		return fmt.Errorf("opening binder connection: %w", err)
	}
	return runCameraRecordWithConnection(cmd.Context(), &binderRecordingConnection{Conn: conn}, width, height, cameraID, duration, output)
}

// runCameraRecordWithConnection owns the recording connection and cleanup.
//
// Example: propagate a pending session when camera shutdown is interrupted.
func runCameraRecordWithConnection(
	ctx context.Context,
	conn recordingConnection,
	width int32,
	height int32,
	cameraID string,
	duration time.Duration,
	output io.Writer,
) (_err error) {
	session := &camera.Session{Connection: conn}
	defer
		// Close with a fresh context and retain any pending cleanup error.
		//
		// Example: preserve the connection if camera disconnect fails.
		func() {
			_err = errors.Join(_err, session.Close(context.Background()))
		}()

	device, err := conn.Connect(ctx, cameraID)
	session.Device = device
	if err != nil {
		return fmt.Errorf("connect camera: %w", err)
	}
	if err := device.ConfigureStream(ctx, width, height, camera.FormatYCbCr420); err != nil {
		return fmt.Errorf("configure camera: %w", err)
	}

	captureCtx, cancel := context.WithTimeout(ctx, duration)
	defer cancel()
	frameCount := 0
	for {
		err := device.WriteFrame(captureCtx, output)
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
			fmt.Fprintf(os.Stderr, "Duration reached. Total frames written: %d\n", frameCount)
			return nil
		}
		if err != nil {
			return fmt.Errorf("capture frame: %w", err)
		}
		frameCount++
	}
}
