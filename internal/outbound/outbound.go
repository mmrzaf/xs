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

// withTag returns a shallow copy of an outbound with its tag set to Tag.
func withTag(ob map[string]any) map[string]any {
	c := maps.Clone(ob)
	c["tag"] = Tag
	return c
}
