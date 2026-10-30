package testutil

import (
	"io"
	"net"
	"os"
	"strconv"

	"xs/internal/jsonx"
)

// FakeXrayEnv makes a test binary behave like `xray run -c <config>` instead
// of running tests. The fake serves SOCKS5 on the config's inbound port. The
// first outbound's address selects the behavior: "broken" exits with an
// error, "blackhole" refuses every connection, anything else relays traffic.
const FakeXrayEnv = "XS_FAKE_XRAY"

// RunFakeXray runs the fake xray when FakeXrayEnv is set. The second return
// value is false when the process should run tests normally.
func RunFakeXray() (int, bool) {
	if os.Getenv(FakeXrayEnv) != "1" {
		return 0, false
	}
	return fakeXray(os.Args[1:]), true
}

func fakeXray(args []string) int {
	if len(args) < 3 || args[0] != "run" || args[1] != "-c" {
		return 2
	}
	cfg, err := jsonx.ReadObject(args[2])
	if err != nil {
		os.Stderr.WriteString("fake xray: " + err.Error() + "\n")
		return 1
	}
	mode := jsonx.Str(jsonx.At(cfg, "outbounds", 0, "settings", "vnext", 0, "address"))
	if mode == "broken" {
		os.Stderr.WriteString("Failed to start: bad outbound\n")
		return 1
	}
	listener, err := net.Listen("tcp", "127.0.0.1:"+jsonx.Str(jsonx.At(cfg, "inbounds", 0, "port")))
	if err != nil {
		os.Stderr.WriteString("fake xray: " + err.Error() + "\n")
		return 1
	}
	for {
		conn, err := listener.Accept()
		if err != nil {
			return 1
		}
		go fakeSocks(conn, mode == "blackhole")
	}
}

func fakeSocks(conn net.Conn, refuse bool) {
	defer conn.Close()
	buf := make([]byte, 300)
	if _, err := io.ReadFull(conn, buf[:2]); err != nil {
		return
	}
	if _, err := io.ReadFull(conn, buf[:int(buf[1])]); err != nil {
		return
	}
	conn.Write([]byte{5, 0})
	if _, err := io.ReadFull(conn, buf[:4]); err != nil {
		return
	}
	var host string
	switch buf[3] {
	case 1:
		if _, err := io.ReadFull(conn, buf[:4]); err != nil {
			return
		}
		host = net.IP(append([]byte(nil), buf[:4]...)).String()
	case 3:
		if _, err := io.ReadFull(conn, buf[:1]); err != nil {
			return
		}
		n := int(buf[0])
		if _, err := io.ReadFull(conn, buf[:n]); err != nil {
			return
		}
		host = string(buf[:n])
	case 4:
		if _, err := io.ReadFull(conn, buf[:16]); err != nil {
			return
		}
		host = net.IP(append([]byte(nil), buf[:16]...)).String()
	default:
		return
	}
	if _, err := io.ReadFull(conn, buf[:2]); err != nil {
		return
	}
	port := int(buf[0])<<8 | int(buf[1])

	failure := []byte{5, 1, 0, 1, 0, 0, 0, 0, 0, 0}
	if refuse {
		conn.Write(failure)
		return
	}
	upstream, err := net.Dial("tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		conn.Write(failure)
		return
	}
	defer upstream.Close()
	conn.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
	go io.Copy(upstream, conn)
	io.Copy(conn, upstream)
}
