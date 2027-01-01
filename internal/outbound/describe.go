package outbound

import (
	"cmp"
	"net"

	"xs/internal/jsonx"
)

// Info is a one-line summary of an outbound for listings.
type Info struct {
	Protocol  string
	Server    string
	Transport string
}

// Describe summarizes an outbound: protocol, server address and transport.
func Describe(ob map[string]any) Info {
	info := Info{Protocol: jsonx.Str(ob["protocol"])}

	// The address of a WireGuard outbound is its own, inside the tunnel.
	if endpoint := jsonx.Str(jsonx.At(ob, "settings", "peers", 0, "endpoint")); endpoint != "" {
		info.Server, info.Transport = endpoint, transport(ob)
		return info
	}

	var server any
	for _, key := range []string{"vnext", "servers"} {
		if v := jsonx.At(ob, "settings", key, 0); v != nil {
			server = v
			break
		}
	}
	if server == nil {
		server = jsonx.At(ob, "settings")
	}
	addr, port := jsonx.Str(jsonx.At(server, "address")), jsonx.Str(jsonx.At(server, "port"))
	switch {
	case addr != "" && port != "":
		info.Server = net.JoinHostPort(addr, port)
	case addr != "":
		info.Server = addr
	}

	info.Transport = transport(ob)
	if sec := jsonx.Str(jsonx.At(ob, "streamSettings", "security")); sec != "" && sec != "none" {
		info.Transport += "+" + sec
	}
	return info
}

// transport names the outbound's transport. Xray calls plain TCP both "tcp" and
// "raw", and reads "method" as another name of "network".
func transport(ob map[string]any) string {
	name := cmp.Or(
		jsonx.Str(jsonx.At(ob, "streamSettings", "network")),
		jsonx.Str(jsonx.At(ob, "streamSettings", "method")),
	)
	switch {
	case name == "raw":
		return "tcp"
	case name == "" && ob["protocol"] == "wireguard":
		return "udp"
	default:
		return cmp.Or(name, "tcp")
	}
}
