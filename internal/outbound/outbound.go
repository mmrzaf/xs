// Package outbound models Xray outbound definitions and the configuration
// assembled from them.
package outbound

import "maps"

// Tag is the tag of the outbound that carries traffic in the generated config.
// Routing rules in base.json send proxied traffic to this tag.
const Tag = "proxy"

// localProtocols are outbound protocols that never carry traffic to a remote
// proxy server.
var localProtocols = map[string]bool{
	"freedom":   true,
	"blackhole": true,
	"dns":       true,
	"loopback":  true,
}

// serverLists names the setting in which a proxy protocol used to keep its
// servers.
var serverLists = map[string]string{
	"vless":       "vnext",
	"vmess":       "vnext",
	"trojan":      "servers",
	"shadowsocks": "servers",
	"socks":       "servers",
	"http":        "servers",
}

// Flat returns an outbound with its server directly in the settings instead of
// in a list of one. The two forms mean the same, but xray 26.12 refuses the
// list. An outbound that the flat form cannot express, because it has several
// servers or users, is returned as it is.
func Flat(ob map[string]any) map[string]any {
	protocol, _ := ob["protocol"].(string)
	list := serverLists[protocol]
	settings, _ := ob["settings"].(map[string]any)
	servers, _ := settings[list].([]any)
	if len(servers) != 1 {
		return ob
	}
	server, _ := servers[0].(map[string]any)
	users, _ := server["users"].([]any)
	if len(users) > 1 {
		return ob
	}
	flat := maps.Clone(settings)
	delete(flat, list)
	maps.Copy(flat, server)
	delete(flat, "users")
	if len(users) == 1 {
		user, _ := users[0].(map[string]any)
		maps.Copy(flat, user)
	}
	c := maps.Clone(ob)
	c["settings"] = flat
	return c
}

// withTag returns a shallow copy of an outbound with its tag set to Tag.
func withTag(ob map[string]any) map[string]any {
	c := maps.Clone(ob)
	c["tag"] = Tag
	return c
}
