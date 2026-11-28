//go:build linux

package proxy

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// startCommandDaemon serves command sessions on a loopback listener the way
// Daemon.serveConnection hands them over.
func startCommandDaemon(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { ln.Close() })
	d := &Daemon{}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				var marker uint32
				if binary.Read(conn, binary.BigEndian, &marker) != nil || marker != commandRequestMarker {
					return
				}
				d.serveCommand(context.Background(), conn)
			}()
		}
	}()
	return ln.Addr().String()
}

func TestRunCommandStreamsStdioAndExitCode(t *testing.T) {
	t.Parallel()
	addr := startCommandDaemon(t)

	var out, errOut bytes.Buffer
	code, err := RunCommand(context.Background(), addr, CommandRequest{
		Kind: CommandKindExec,
		Args: []string{"sh", "-c", `read x; echo "out:$x"; echo err >&2; exit 3`},
	}, CommandStdio{Stdin: strings.NewReader("hi\n"), Stdout: &out, Stderr: &errOut})
	require.NoError(t, err)
	require.Equal(t, ExitCode(3), code)
	require.Equal(t, "out:hi\n", out.String())
	require.Equal(t, "err\n", errOut.String())
}

func TestRunCommandStdinBeyondWindowIsAcknowledged(t *testing.T) {
	t.Parallel()
	addr := startCommandDaemon(t)

	// Far more frames than stdinWindowFrames: delivery stalls without acks.
	input := strings.Repeat("0123456789abcdef", 64*1024)
	var out bytes.Buffer
	code, err := RunCommand(context.Background(), addr, CommandRequest{
		Kind: CommandKindExec,
		Args: []string{"cat"},
	}, CommandStdio{Stdin: strings.NewReader(input), Stdout: &out, Stderr: io.Discard})
	require.NoError(t, err)
	require.Equal(t, ExitCode(0), code)
	require.Equal(t, len(input), out.Len())
	require.True(t, out.String() == input, "cat must echo the input unchanged")
}

func TestReadCommandOutputRejectsUnsolicitedAck(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	require.NoError(t, (&commandFrameWriter{w: &buf}).writeFrame(commandStreamStdinAck, nil))
	_, err := readCommandOutput(&buf, CommandStdio{}, make(chan struct{}, stdinWindowFrames))
	require.ErrorContains(t, err, "without an outstanding stdin frame")
}

func TestRunCommandTerminal(t *testing.T) {
	t.Parallel()
	addr := startCommandDaemon(t)

	var out bytes.Buffer
	code, err := RunCommand(context.Background(), addr, CommandRequest{
		Kind: CommandKindExec,
		Args: []string{"sh", "-c", "tty; stty size"},
		TTY:  &WindowSize{Rows: 33, Cols: 101},
	}, CommandStdio{Stdout: &out, Stderr: io.Discard})
	require.NoError(t, err)
	require.Equal(t, ExitCode(0), code)
	require.Contains(t, out.String(), "/dev/pts/")
	require.Contains(t, out.String(), "33 101")
}

func TestRunCommandReportsDaemonError(t *testing.T) {
	t.Parallel()
	addr := startCommandDaemon(t)

	_, err := RunCommand(context.Background(), addr, CommandRequest{
		Kind: CommandKindExec,
		Args: []string{"/nonexistent/program"},
	}, CommandStdio{Stdout: io.Discard, Stderr: io.Discard})
	require.ErrorContains(t, err, "daemon:")
}

func TestRunCommandRequiresOutputWriters(t *testing.T) {
	t.Parallel()
	for name, stdio := range map[string]CommandStdio{
		"nil stderr": {Stdout: io.Discard},
		"nil stdout": {Stderr: io.Discard},
	} {
		_, err := RunCommand(context.Background(), "127.0.0.1:1", CommandRequest{Kind: CommandKindExec, Args: []string{"true"}}, stdio)
		require.ErrorContains(t, err, "writers are required", name)
	}
}

// closeCountingConn counts Close calls on a connection.
type closeCountingConn struct {
	net.Conn
	closes atomic.Int32
}

func (c *closeCountingConn) Close() error {
	c.closes.Add(1)
	return c.Conn.Close()
}

func TestServeConnectionClosesCommandConnectionOnce(t *testing.T) {
	t.Parallel()
	server, client := net.Pipe()
	defer client.Close()
	conn := &closeCountingConn{Conn: server}
	done := make(chan struct{})
	go func() {
		defer close(done)
		(&Daemon{}).serveConnection(context.Background(), conn)
	}()

	require.NoError(t, writeCommandRequest(client, CommandRequest{Kind: CommandKindExec, Args: []string{"true"}}))
	for {
		stream, _, err := readCommandFrame(client)
		require.NoError(t, err)
		if stream == commandStreamExit {
			break
		}
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("serveConnection did not return after the command session")
	}
	require.Equal(t, int32(1), conn.closes.Load(), "the connection must have exactly one closer")
}

func TestCommandRequestRoundTrip(t *testing.T) {
	t.Parallel()
	for _, req := range []CommandRequest{
		{Kind: CommandKindShellCommand, Args: []string{"thermalservice", "override-status", "ü"}},
		{Kind: CommandKindExec, TTY: &WindowSize{Rows: 1, Cols: 2}},
	} {
		var buf bytes.Buffer
		require.NoError(t, writeCommandRequest(&buf, req))
		var marker uint32
		require.NoError(t, binary.Read(&buf, binary.BigEndian, &marker))
		require.Equal(t, commandRequestMarker, marker)
		got, err := readCommandRequest(&buf)
		require.NoError(t, err)
		require.Equal(t, req, got)
	}
}

func TestCommandRequestRejectsInvalid(t *testing.T) {
	t.Parallel()
	for _, req := range []CommandRequest{
		{Kind: CommandKindShellCommand},
		{Kind: CommandKindShellCommand, Args: []string{"svc"}, TTY: &WindowSize{}},
		{Kind: 99},
	} {
		_, err := RunCommand(context.Background(), "127.0.0.1:1", req, CommandStdio{})
		require.Error(t, err)
		require.NotContains(t, err.Error(), "connecting", "rejected before dialing")

		// The daemon rejects it too.
		var buf bytes.Buffer
		require.NoError(t, writeCommandRequest(&buf, req))
		buf.Next(4)
		_, err = readCommandRequest(&buf)
		require.Error(t, err)
	}
}

// pidWriter reports the first line written to it: a process's pid.
type pidWriter struct{ lines chan string }

func (w pidWriter) Write(p []byte) (int, error) {
	select {
	case w.lines <- strings.TrimSpace(string(p)):
	default:
	}
	return len(p), nil
}

// ownGroupSleeper is the shell word running TestHelperOwnGroupSleeper.
var ownGroupSleeper = ownGroupSleeperEnv + "=1 " + os.Args[0] + " -test.run=^TestHelperOwnGroupSleeper$"

func TestRunCommandDisconnectKillsSession(t *testing.T) {
	t.Parallel()
	for name, req := range map[string]CommandRequest{
		// The leader is alive at the disconnect.
		"piped leader waiting": {Kind: CommandKindExec, Args: []string{"sh", "-c", ownGroupSleeper + " & wait"}},
		// The leader is reaped before the disconnect; the job keeps stdout.
		"piped leader exited": {Kind: CommandKindExec, Args: []string{"sh", "-c", ownGroupSleeper + " &"}},
		// A job-control shell exits while its job keeps the terminal.
		"terminal shell exited": {
			Kind: CommandKindExec,
			Args: []string{"sh", "-c", "set -m; " + ownGroupSleeper + " &"},
			TTY:  &WindowSize{Rows: 24, Cols: 80},
		},
		// The command never reads stdin while the host floods it.
		"stdin flooded": {Kind: CommandKindExec, Args: []string{"sh", "-c", "echo $$; exec sleep 100"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			addr := startCommandDaemon(t)

			ctx, cancel := context.WithCancel(context.Background())
			out := pidWriter{lines: make(chan string, 1)}
			var stdin io.Reader = blockingReader{ctx}
			if name == "stdin flooded" {
				stdin = endlessReader{}
			}
			done := make(chan error, 1)
			go func() {
				_, err := RunCommand(ctx, addr, req, CommandStdio{Stdin: stdin, Stdout: out, Stderr: io.Discard})
				done <- err
			}()
			var pid int
			_, err := fmt.Sscan(<-out.lines, &pid)
			require.NoError(t, err)
			require.NoError(t, syscall.Kill(pid, 0), "the process runs before the disconnect")
			killOnCleanup(t, fmt.Sprint(pid))
			if name != "piped leader waiting" {
				// Let the leader exit, or stdin back up.
				// TODO: wait for the precondition itself (leader reaped, or
				// stdin blocked on window credit) instead of sleeping.
				time.Sleep(200 * time.Millisecond)
			}

			cancel()
			require.ErrorIs(t, <-done, context.Canceled)
			require.Eventually(t, func() bool {
				return syscall.Kill(pid, 0) == syscall.ESRCH
			}, 10*time.Second, 20*time.Millisecond, "the process must die with the session")
		})
	}
}

func TestDaemonRejectsHostProtocolViolations(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		frames  func(w *commandFrameWriter) error
		wantErr string
	}{
		"unknown stream": {
			frames:  func(w *commandFrameWriter) error { return w.writeFrame(99, nil) },
			wantErr: "protocol violation: host sent stream 99",
		},
		"oversized frame": {
			frames: func(w *commandFrameWriter) error {
				header := []byte{byte(commandStreamStdin), 0, 0, 0, 0}
				binary.BigEndian.PutUint32(header[frameLenOffset:], maxCommandFrameLen+1)
				_, err := w.w.Write(header)
				return err
			},
			wantErr: "protocol violation: command frame too large",
		},
		"window overrun": {
			// sleep never reads: the first frame fills the pipe and the
			// rest must fit the window, which one more frame overruns.
			frames: func(w *commandFrameWriter) error {
				chunk := make([]byte, maxCommandFrameLen)
				for range stdinWindowFrames + 2 {
					if err := w.writeFrame(commandStreamStdin, chunk); err != nil {
						return err
					}
				}
				return nil
			},
			wantErr: "overran its stdin window",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			conn, err := net.Dial("tcp", startCommandDaemon(t))
			require.NoError(t, err)
			defer conn.Close()
			// The command reports its pid so the test can always reap it.
			require.NoError(t, writeCommandRequest(conn, CommandRequest{Kind: CommandKindExec, Args: []string{"sh", "-c", "echo $$; exec sleep 100"}}))
			// The daemon may close the connection mid-send once it
			// rejected the stream, so a send error is expected here.
			sendErr := make(chan error, 1)
			go func() { sendErr <- tc.frames(&commandFrameWriter{w: conn}) }()

			for {
				stream, data, err := readCommandFrame(conn)
				require.NoError(t, err)
				switch stream {
				case commandStreamStdout:
					killOnCleanup(t, string(data))
					continue
				case commandStreamStdinAck, commandStreamStderr:
					continue
				case commandStreamError:
					require.Contains(t, string(data), tc.wantErr)
					return
				default:
					t.Fatalf("got stream %d (%q), want an error frame", stream, data)
				}
			}
		})
	}
}

func TestPipeStdinDeliveryClosesAtSessionEnd(t *testing.T) {
	t.Parallel()
	ctx, endSession := context.WithCancelCause(context.Background())
	session := commandSession{
		frames:     &commandFrameWriter{w: io.Discard},
		stdin:      make(chan []byte),
		endSession: endSession,
	}
	pipe, err := session.startStdinPipe(ctx)
	require.NoError(t, err)

	// The host leaves without an EOF frame: a reader blocked on stdin
	// must still see EOF.
	endSession(errHostGone)
	read := make(chan error, 1)
	go func() {
		_, err := pipe.R.Read(make([]byte, 1))
		read <- err
	}()
	select {
	case err := <-read:
		require.ErrorIs(t, err, io.EOF)
	case <-time.After(10 * time.Second):
		t.Fatal("stdin reader never saw EOF after the session ended")
	}
	require.NoError(t, pipe.Close())
}

// failingReader yields some data, then fails like a broken terminal.
type failingReader struct {
	err  error
	sent bool
}

func (r *failingReader) Read(p []byte) (int, error) {
	if r.sent {
		return 0, r.err
	}
	r.sent = true
	return copy(p, "partial\n"), nil
}

func TestRunCommandReportsStdinFailure(t *testing.T) {
	t.Parallel()
	for name, stdinErr := range map[string]error{
		"plain error": errors.New("terminal went away"),
		// A read error that wraps context.Canceled is still a stdin
		// failure, not the session ending.
		"wraps context.Canceled": fmt.Errorf("tty closed: %w", context.Canceled),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			addr := startCommandDaemon(t)
			done := make(chan error, 1)
			go func() {
				// cat would wait for stdin forever if the failure were dropped.
				_, err := RunCommand(context.Background(), addr, CommandRequest{
					Kind: CommandKindExec,
					Args: []string{"cat"},
				}, CommandStdio{Stdin: &failingReader{err: stdinErr}, Stdout: io.Discard, Stderr: io.Discard})
				done <- err
			}()
			select {
			case err := <-done:
				require.ErrorIs(t, err, stdinErr)
			case <-time.After(10 * time.Second):
				t.Fatal("RunCommand did not return after its stdin failed")
			}
		})
	}
}

// opErrorWriter fails every write the way a reset connection does.
type opErrorWriter struct{}

func (opErrorWriter) Write([]byte) (int, error) {
	return 0, &net.OpError{Op: "write", Net: "tcp", Err: syscall.EPIPE}
}

func TestStdinForwarderFailureClassification(t *testing.T) {
	t.Parallel()

	// The daemon may already have sent the exit frame and closed: a
	// failed stdin write must not end the session, or the exit code read
	// by readCommandOutput would be lost.
	session, endSession := context.WithCancelCause(context.Background())
	defer endSession(nil)
	endOnStdinFailure(session, endSession, forwardStdin(session,
		&commandFrameWriter{w: opErrorWriter{}}, newStdinWindow(), strings.NewReader("data")))
	require.NoError(t, session.Err(), "a connection write failure ended the session")

	// A failure to read the host's stdin ends the session with that cause.
	readErr := errors.New("terminal went away")
	session, endSession = context.WithCancelCause(context.Background())
	defer endSession(nil)
	endOnStdinFailure(session, endSession, forwardStdin(session,
		&commandFrameWriter{w: io.Discard}, newStdinWindow(), &failingReader{err: readErr}))
	require.ErrorIs(t, context.Cause(session), readErr)
}

func TestParseProcStat(t *testing.T) {
	t.Parallel()
	got, err := parseProcStat([]byte("42 (a) b)) S 1 40 41 0 -1\n"))
	require.NoError(t, err)
	require.Equal(t, procStat{State: 'S', Session: 41}, got)

	for _, bad := range []string{"42 sh S 1 2 3", "42 (sh) S 1 2", "42 (sh) S 1 2 x", "42 (sh) SS 1 2 3"} {
		_, err := parseProcStat([]byte(bad))
		require.Error(t, err, bad)
	}
}

// TestHelperOwnGroupSleeper is not a test: run by
// TestRunCommandDisconnectKillsSession with ownGroupSleeperEnv set, it
// leaves its process group, prints its pid and sleeps.
func TestHelperOwnGroupSleeper(t *testing.T) {
	if os.Getenv(ownGroupSleeperEnv) != "1" {
		t.Skip("helper process only")
	}
	if err := syscall.Setpgid(0, 0); err != nil {
		t.Fatal(err)
	}
	fmt.Println(os.Getpid())
	time.Sleep(100 * time.Second)
}

// ownGroupSleeperEnv enables TestHelperOwnGroupSleeper.
const ownGroupSleeperEnv = "PROXY_TEST_OWN_GROUP_SLEEPER"

// blockingReader is a stdin that never ends before ctx does.
type blockingReader struct{ ctx context.Context }

func (r blockingReader) Read([]byte) (int, error) {
	<-r.ctx.Done()
	return 0, r.ctx.Err()
}

// endlessReader is a stdin that never ends.
type endlessReader struct{}

func (endlessReader) Read(p []byte) (int, error) { return len(p), nil }

// killOnCleanup kills the process whose pid pidText holds when the test
// ends, so a failing run never leaves it behind.
//
// TODO: the pid may have been reused by an unrelated process by cleanup
// time; check that /proc/<pid>/stat's session (parseProcStat) still
// matches before killing.
func killOnCleanup(t *testing.T, pidText string) {
	t.Helper()
	pid, err := strconv.Atoi(strings.TrimSpace(pidText))
	require.NoError(t, err, "pid line %q", pidText)
	t.Cleanup(func() {
		if err := syscall.Kill(pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
			t.Errorf("killing %d: %v", pid, err)
		}
	})
}
