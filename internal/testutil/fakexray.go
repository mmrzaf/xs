package testutil

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"time"

	"xs/internal/jsonx"
)

// FakeXrayEnv makes a test binary behave like `xray run -c stdin:` instead of
// running tests. The fake is an HTTP CONNECT proxy on the unix socket of the
// config's first inbound. The first outbound's address selects the behavior:
// "broken" exits with an error, "blackhole" accepts every tunnel, logs a dial
// error and closes it, "silent" accepts and never answers, anything else
// relays traffic.
const FakeXrayEnv = "XS_FAKE_XRAY"

// RunFakeXray runs the fake xray when FakeXrayEnv is set. The second return
// value is false when the process should run tests normally.
func RunFakeXray() (int, bool) {
	if os.Getenv(FakeXrayEnv) != "1" {
		return 0, false
	}
	fmt.Fprintf(os.Stderr, "Failed to start: main: %v\n", fakeXray(os.Args[1:]))
	return 1, true
}

// fakeXray serves until the process is killed. It only returns on a failure.
func fakeXray(args []string) error {
	if len(args) != 3 || args[0] != "run" || args[1] != "-c" || args[2] != "stdin:" {
		return fmt.Errorf("unexpected arguments %q", args)
	}
	data, err := io.ReadAll(os.Stdin)
	if err != nil {
		return err
	}
	var cfg map[string]any
	if err := jsonx.Decode(data, &cfg); err != nil {
		return err
	}
	mode := jsonx.Str(jsonx.At(cfg, "outbounds", 0, "settings", "vnext", 0, "address"))
	if mode == "broken" {
		return fmt.Errorf("failed to create server > app/proxyman/outbound: bad outbound")
	}
	listener, err := net.Listen("unix", jsonx.Str(jsonx.At(cfg, "inbounds", 0, "listen")))
	if err != nil {
		return err
	}
	for {
		conn, err := listener.Accept()
		if err != nil {
			return err
		}
		go fakeTunnel(conn, mode)
	}
}

func fakeTunnel(conn net.Conn, mode string) {
	defer conn.Close()
	reader := bufio.NewReader(conn)
	req, err := http.ReadRequest(reader)
	if err != nil || req.Method != http.MethodConnect {
		return
	}
	// Xray confirms the tunnel before it has reached the server.
	io.WriteString(conn, "HTTP/1.1 200 Connection established\r\n\r\n")
	switch mode {
	case "blackhole":
		fmt.Fprintln(os.Stderr, "2026/01/01 00:00:00.000000 [Info] [1] app/proxyman/outbound: failed to process outbound traffic"+
			" > proxy/vless/outbound: failed to find an available destination"+
			" > common/retry: [transport/internet/tcp: failed to dial to dest > dial tcp 192.0.2.1:443: connect: connection refused]"+
			" > common/retry: all retry attempts failed")
		return
	case "silent":
		time.Sleep(time.Minute)
		return
	}
	upstream, err := net.Dial("tcp", req.Host)
	if err != nil {
		return
	}
	defer upstream.Close()
	go io.Copy(upstream, reader)
	io.Copy(conn, upstream)
}
