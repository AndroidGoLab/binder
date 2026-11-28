//go:build linux

package proxy

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// startProcessDaemon serves process sessions on a loopback listener the way
// Daemon.handleConnection hands them over.
func startProcessDaemon(t *testing.T) string {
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
				if binary.Read(conn, binary.BigEndian, &marker) != nil || marker != processRequestMarker {
					return
				}
				d.serveProcess(context.Background(), conn)
			}()
		}
	}()
	return ln.Addr().String()
}

func TestRunProcessStreamsStdioAndExitCode(t *testing.T) {
	t.Parallel()
	addr := startProcessDaemon(t)

	var out, errOut bytes.Buffer
	code, err := RunProcess(context.Background(), addr, ProcessRequest{
		Kind: ProcessKindExec,
		Args: []string{"sh", "-c", `read x; echo "out:$x"; echo err >&2; exit 3`},
	}, ProcessStdio{Stdin: strings.NewReader("hi\n"), Stdout: &out, Stderr: &errOut})
	require.NoError(t, err)
	require.Equal(t, ExitCode(3), code)
	require.Equal(t, "out:hi\n", out.String())
	require.Equal(t, "err\n", errOut.String())
}

func TestRunProcessTerminal(t *testing.T) {
	t.Parallel()
	addr := startProcessDaemon(t)

	var out bytes.Buffer
	code, err := RunProcess(context.Background(), addr, ProcessRequest{
		Kind: ProcessKindExec,
		Args: []string{"sh", "-c", "tty; stty size"},
		TTY:  &WindowSize{Rows: 33, Cols: 101},
	}, ProcessStdio{Stdout: &out})
	require.NoError(t, err)
	require.Equal(t, ExitCode(0), code)
	require.Contains(t, out.String(), "/dev/pts/")
	require.Contains(t, out.String(), "33 101")
}

func TestRunProcessReportsDaemonError(t *testing.T) {
	t.Parallel()
	addr := startProcessDaemon(t)

	_, err := RunProcess(context.Background(), addr, ProcessRequest{
		Kind: ProcessKindExec,
		Args: []string{"/nonexistent/program"},
	}, ProcessStdio{})
	require.ErrorContains(t, err, "daemon:")
}

func TestProcessRequestRoundTrip(t *testing.T) {
	t.Parallel()
	for _, req := range []ProcessRequest{
		{Kind: ProcessKindShellCommand, Args: []string{"thermalservice", "override-status", "ü"}},
		{Kind: ProcessKindExec, TTY: &WindowSize{Rows: 1, Cols: 2}},
	} {
		var buf bytes.Buffer
		require.NoError(t, writeProcessRequest(&buf, req))
		var marker uint32
		require.NoError(t, binary.Read(&buf, binary.BigEndian, &marker))
		require.Equal(t, processRequestMarker, marker)
		got, err := readProcessRequest(&buf)
		require.NoError(t, err)
		require.Equal(t, req, got)
	}
}

func TestProcessRequestRejectsInvalid(t *testing.T) {
	t.Parallel()
	for _, req := range []ProcessRequest{
		{Kind: ProcessKindShellCommand},
		{Kind: ProcessKindShellCommand, Args: []string{"svc"}, TTY: &WindowSize{}},
		{Kind: 99},
	} {
		_, err := RunProcess(context.Background(), "127.0.0.1:1", req, ProcessStdio{})
		require.Error(t, err)
		require.NotContains(t, err.Error(), "connecting", "rejected before dialing")

		// The daemon rejects it too.
		var buf bytes.Buffer
		require.NoError(t, writeProcessRequest(&buf, req))
		buf.Next(4)
		_, err = readProcessRequest(&buf)
		require.Error(t, err)
	}
}

// pidWriter reports the first line written to it: the background pid.
type pidWriter struct{ lines chan string }

func (w pidWriter) Write(p []byte) (int, error) {
	select {
	case w.lines <- strings.TrimSpace(string(p)):
	default:
	}
	return len(p), nil
}

func TestRunProcessDisconnectKillsSession(t *testing.T) {
	t.Parallel()
	addr := startProcessDaemon(t)

	ctx, cancel := context.WithCancel(context.Background())
	out := pidWriter{lines: make(chan string, 1)}
	done := make(chan error, 1)
	go func() {
		_, err := RunProcess(ctx, addr, ProcessRequest{
			Kind: ProcessKindExec,
			// The helper moves into its own process group, as an
			// interactive shell does with each job, then reports its pid;
			// it must still die with the session.
			Args: []string{"sh", "-c", ownGroupSleeperEnv + "=1 " + os.Args[0] + " -test.run=^TestHelperOwnGroupSleeper$ & wait"},
		}, ProcessStdio{Stdin: blockingReader{ctx}, Stdout: out})
		done <- err
	}()
	var pid int
	_, err := fmt.Sscan(<-out.lines, &pid)
	require.NoError(t, err)
	require.NoError(t, syscall.Kill(pid, 0), "the grandchild runs before the disconnect")

	cancel()
	require.ErrorIs(t, <-done, context.Canceled)
	require.Eventually(t, func() bool {
		return syscall.Kill(pid, 0) == syscall.ESRCH
	}, 10*time.Second, 20*time.Millisecond, "the grandchild must die with the session")
}

// TestHelperOwnGroupSleeper is not a test: run by
// TestRunProcessDisconnectKillsSession with ownGroupSleeperEnv set, it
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
