// Package outbound models Xray outbound definitions and the configuration
// assembled from one.
package outbound

// Tag is the tag every stored outbound is given in the generated config.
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

// WithTag returns a shallow copy of an outbound with its tag set to Tag.
func WithTag(ob map[string]any) map[string]any {
	c := make(map[string]any, len(ob)+1)
	for k, v := range ob {
		c[k] = v
	}
	c["tag"] = Tag
	return c
}
