package probe

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"xs/internal/jsonx"
	"xs/internal/outbound"
	"xs/internal/xray"
)

// startupTimeout is how long a probe waits for its xray instance to listen.
const startupTimeout = 5 * time.Second

// maxSocketPath is the longest unix socket path Linux accepts.
const maxSocketPath = 107

// instance is a temporary xray process with one profile behind an HTTP proxy
// on a unix socket. The socket sits in a private directory: unlike a loopback
// port it cannot be taken by another process between choosing and using it,
// and no other user can send traffic through it.
type instance struct {
	dir    string
	socket string
	cmd    *exec.Cmd
	output bytes.Buffer // complete once exited is closed
	exited chan struct{}
}

// startInstance runs xray with the profile and waits until it listens. The
// config goes through stdin, so the credentials in it never reach the disk.
func startInstance(ctx context.Context, bin string, profile outbound.Profile) (*instance, error) {
	dir, err := os.MkdirTemp("", "xs-probe-*")
	if err != nil {
		return nil, err
	}
	in := &instance{dir: dir, socket: filepath.Join(dir, "proxy.sock"), exited: make(chan struct{})}
	if len(in.socket) > maxSocketPath {
		os.RemoveAll(dir)
		return nil, fmt.Errorf("the temporary directory path is too long for a socket; set TMPDIR to a shorter one")
	}
	config, err := jsonx.Encode(instanceConfig(in.socket, profile))
	if err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	in.cmd = exec.Command(bin, "run", "-c", "stdin:")
	in.cmd.Stdin = bytes.NewReader(config)
	in.cmd.Stdout, in.cmd.Stderr = &in.output, &in.output
	in.cmd.WaitDelay = time.Second
	if err := in.cmd.Start(); err != nil {
		os.RemoveAll(dir)
		return nil, fmt.Errorf("cannot start xray: %w", err)
	}
	go func() {
		_ = in.cmd.Wait()
		close(in.exited)
	}()
	if err := in.waitListening(ctx); err != nil {
		in.stop()
		return nil, err
	}
	return in, nil
}

// stop ends the process, waits for it and removes its directory.
func (in *instance) stop() {
	_ = in.cmd.Process.Kill()
	<-in.exited
	os.RemoveAll(in.dir)
}

// waitListening blocks until the socket accepts connections, the process
// exits, or the startup timeout passes.
func (in *instance) waitListening(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, startupTimeout)
	defer cancel()
	for {
		if conn, err := net.Dial("unix", in.socket); err == nil {
			conn.Close()
			return nil
		}
		select {
		case <-in.exited:
			if reason := xray.StartError(in.output.String()); reason != "" {
				return fmt.Errorf("xray exited: %s", reason)
			}
			return errors.New("xray exited before it was listening")
		case <-ctx.Done():
			return errors.New("xray did not start listening in time")
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// transport returns an HTTP transport whose connections all go through the
// instance.
func (in *instance) transport() *http.Transport {
	return &http.Transport{DialContext: in.dial}
}

// dial opens a tunnel to addr. Using CONNECT for every target, plain HTTP
// included, keeps xray from answering a request itself: an outbound that fails
// always shows as a closed connection and never as an HTTP status that looks
// like the target's.
func (in *instance) dial(ctx context.Context, _, addr string) (net.Conn, error) {
	conn, err := new(net.Dialer).DialContext(ctx, "unix", in.socket)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	if _, err := fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", addr, addr); err != nil {
		conn.Close()
		return nil, err
	}
	// The target speaks only after the client does, so nothing beyond the
	// response head can be lost in this reader.
	resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodConnect})
	if err != nil {
		conn.Close()
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		conn.Close()
		return nil, fmt.Errorf("the probe instance refused the tunnel: HTTP %d", resp.StatusCode)
	}
	return conn, nil
}

// instanceConfig is the config of a probe instance: an HTTP proxy on a unix
// socket and the profile under test. The first outbound is the default; the
// support outbounds are used by tag. The log level is the lowest at which xray
// says why an outbound failed.
func instanceConfig(socket string, profile outbound.Profile) map[string]any {
	cfg := outbound.Merge(nil, profile)
	cfg["log"] = map[string]any{"loglevel": "info", "access": "none"}
	cfg["inbounds"] = []any{map[string]any{"listen": socket, "protocol": "http"}}
	return cfg
}
