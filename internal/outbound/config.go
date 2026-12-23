package outbound

import (
	"maps"
	"slices"

	"xs/internal/jsonx"
)

// IsConfig reports whether a JSON document is a complete Xray config rather
// than a profile.
func IsConfig(doc map[string]any) bool {
	_, ok := doc["outbounds"]
	return ok
}

// Merge combines the base config with a profile. The profile's outbounds come
// first (Xray uses the first outbound as the default route) and replace any
// outbound of the base that has the same tag. The inputs are not modified.
func Merge(base map[string]any, p Profile) map[string]any {
	merged := p.Tagged()
	taken := map[string]bool{}
	for _, ob := range merged {
		taken[jsonx.Str(jsonx.At(ob, "tag"))] = true
	}
	for _, ob := range Outbounds(base) {
		if tag := jsonx.Str(jsonx.At(ob, "tag")); tag == "" || !taken[tag] {
			merged = append(merged, ob)
		}
	}
	cfg := maps.Clone(base)
	if cfg == nil {
		cfg = map[string]any{}
	}
	cfg["outbounds"] = merged
	return cfg
}

// Outbounds returns the outbounds of a config.
func Outbounds(cfg map[string]any) []any {
	list, _ := cfg["outbounds"].([]any)
	return list
}

// UndefinedRoutes returns the outbound tags that routing rules of base send
// traffic to although neither base nor the generated config defines them.
func UndefinedRoutes(base map[string]any) []string {
	defined := map[string]bool{Tag: true}
	for _, ob := range Outbounds(base) {
		defined[jsonx.Str(jsonx.At(ob, "tag"))] = true
	}
	var undefined []string
	for tag := range routedTags(base) {
		if !defined[tag] {
			undefined = append(undefined, tag)
		}
	}
	slices.Sort(undefined)
	return undefined
}

func routedTags(cfg map[string]any) map[string]bool {
	tags := map[string]bool{}
	rules, _ := jsonx.At(cfg, "routing", "rules").([]any)
	for _, rule := range rules {
		if tag := jsonx.Str(jsonx.At(rule, "outboundTag")); tag != "" {
			tags[tag] = true
		}
	}
	return tags
}

// findProxy returns the index of the proxy outbound among the outbounds of a
// complete config: the one tagged Tag, otherwise the first outbound that is
// not a local protocol such as freedom or blackhole. It is -1 when there is
// none.
func findProxy(outbounds []any) int {
	first := -1
	for i, o := range outbounds {
		ob, ok := o.(map[string]any)
		if !ok {
			continue
		}
		if ob["tag"] == Tag {
			return i
		}
		if first < 0 && !localProtocols[jsonx.Str(ob["protocol"])] {
			first = i
		}
	}
	return first
}

// DeriveBase turns a complete config into the shared base config. It removes
// the proxy outbound, and the outbounds that one dials through unless a routing
// rule uses them too, because ReadProfile stores those with the profile.
// Routing rules that pointed at the proxy outbound's tag are retargeted to
// Tag; their number is returned. The input is not modified.
func DeriveBase(cfg map[string]any) (base map[string]any, retargeted int) {
	base = maps.Clone(cfg)
	pool := Outbounds(cfg)
	proxy := findProxy(pool)
	if proxy < 0 {
		return base, 0
	}
	ob := pool[proxy].(map[string]any)

	drop := map[int]bool{proxy: true}
	routed := routedTags(cfg)
	support, _ := Single(ob).dialers(pool)
	for _, i := range support {
		drop[i] = !routed[jsonx.Str(jsonx.At(pool[i], "tag"))]
	}
	var rest []any
	for i, o := range pool {
		if !drop[i] {
			rest = append(rest, o)
		}
	}
	if len(rest) > 0 {
		base["outbounds"] = rest
	} else {
		delete(base, "outbounds")
	}

	oldTag := jsonx.Str(ob["tag"])
	if oldTag == "" || oldTag == Tag || !routed[oldTag] {
		return base, 0
	}
	routing := maps.Clone(cfg["routing"].(map[string]any))
	rules := slices.Clone(routing["rules"].([]any))
	for i, r := range rules {
		if jsonx.Str(jsonx.At(r, "outboundTag")) != oldTag {
			continue
		}
		rule := maps.Clone(r.(map[string]any))
		rule["outboundTag"] = Tag
		rules[i] = rule
		retargeted++
	}
	routing["rules"] = rules
	base["routing"] = routing
	return base, retargeted
}
