package outbound

import (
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

	info.Transport = jsonx.Str(jsonx.At(ob, "streamSettings", "network"))
	if info.Transport == "" {
		info.Transport = "tcp"
	}
	if sec := jsonx.Str(jsonx.At(ob, "streamSettings", "security")); sec != "" && sec != "none" {
		info.Transport += "+" + sec
	}
	return info
}
