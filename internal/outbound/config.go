package outbound

import (
	"maps"

	"xs/internal/jsonx"
)

// Merge combines the base config with one outbound. The outbound is placed
// first (Xray uses the first outbound as the default route) and any outbound
// in the base that already carries Tag is dropped. The inputs are not
// modified.
func Merge(base, ob map[string]any) map[string]any {
	cfg := make(map[string]any, len(base)+1)
	for k, v := range base {
		cfg[k] = v
	}
	outbounds := []any{WithTag(ob)}
	if existing, ok := base["outbounds"].([]any); ok {
		for _, o := range existing {
			if m, ok := o.(map[string]any); ok && m["tag"] == Tag {
				continue
			}
			outbounds = append(outbounds, o)
		}
	}
	cfg["outbounds"] = outbounds
	return cfg
}

// findProxyOutbound locates the proxy outbound of a complete Xray config: the
// one tagged Tag, otherwise the first outbound that is not a local protocol
// such as freedom or blackhole. It also returns the outbound's index in the
// "outbounds" array.
func findProxyOutbound(cfg map[string]any) (map[string]any, int, bool) {
	outbounds, _ := cfg["outbounds"].([]any)
	first := -1
	for i, o := range outbounds {
		m, ok := o.(map[string]any)
		if !ok {
			continue
		}
		if m["tag"] == Tag {
			return m, i, true
		}
		if first < 0 && !localProtocols[jsonx.Str(m["protocol"])] {
			first = i
		}
	}
	if first >= 0 {
		return outbounds[first].(map[string]any), first, true
	}
	return nil, -1, false
}

// Extract returns the proxy outbound contained in a JSON document that is
// either a complete Xray config or a bare outbound object. The index is -1
// for a bare outbound.
func Extract(doc map[string]any) (map[string]any, int, bool) {
	if _, hasOutbounds := doc["outbounds"]; !hasOutbounds {
		if _, ok := doc["protocol"]; ok {
			return doc, -1, true
		}
	}
	return findProxyOutbound(doc)
}

// DeriveBase turns a complete config into the shared base config: the proxy
// outbound at index idx is removed, and routing rules that pointed at its tag
// are retargeted to Tag. It returns the base and the number of rules that were
// retargeted. The input config is not modified.
func DeriveBase(cfg map[string]any, idx int) (map[string]any, int) {
	base := make(map[string]any, len(cfg))
	for k, v := range cfg {
		base[k] = v
	}

	oldTag := ""
	if outbounds, ok := cfg["outbounds"].([]any); ok && idx >= 0 && idx < len(outbounds) {
		oldTag = jsonx.Str(jsonx.At(outbounds, idx, "tag"))
		rest := make([]any, 0, len(outbounds)-1)
		for i, o := range outbounds {
			if i != idx {
				rest = append(rest, o)
			}
		}
		if len(rest) > 0 {
			base["outbounds"] = rest
		} else {
			delete(base, "outbounds")
		}
	}

	retargeted := 0
	if oldTag == "" || oldTag == Tag {
		return base, retargeted
	}
	rules, _ := jsonx.At(cfg, "routing", "rules").([]any)
	if len(rules) == 0 {
		return base, retargeted
	}
	newRules := make([]any, len(rules))
	for i, r := range rules {
		rule, ok := r.(map[string]any)
		if !ok || rule["outboundTag"] != oldTag {
			newRules[i] = r
			continue
		}
		clone := maps.Clone(rule)
		clone["outboundTag"] = Tag
		newRules[i] = clone
		retargeted++
	}
	if retargeted == 0 {
		return base, retargeted
	}

	routing, _ := cfg["routing"].(map[string]any)
	routing = maps.Clone(routing)
	if routing == nil {
		routing = map[string]any{}
	}
	routing["rules"] = newRules
	base["routing"] = routing
	return base, retargeted
}
