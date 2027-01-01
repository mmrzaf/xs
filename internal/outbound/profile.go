package outbound

import (
	"errors"
	"fmt"
	"slices"

	"xs/internal/jsonx"
)

// ErrNoProxy marks a JSON document that holds no outbound to a proxy server.
var ErrNoProxy = errors.New("no proxy outbound found")

// Profile is one stored connection. The first outbound is the one traffic
// uses; later outbounds are support for it, such as a WARP first hop named by
// sockopt.dialerProxy. A single outbound is a one-element profile.
type Profile struct {
	Outbounds []map[string]any
}

// Single returns the profile of an outbound that needs no support.
func Single(ob map[string]any) Profile {
	return Profile{Outbounds: []map[string]any{ob}}
}

// Primary returns the outbound that carries traffic, or nil for an empty
// profile.
func (p Profile) Primary() map[string]any {
	if len(p.Outbounds) == 0 {
		return nil
	}
	return p.Outbounds[0]
}

// Tagged returns the outbounds as they appear in a generated config: the first
// one tagged Tag, the support outbounds unchanged.
func (p Profile) Tagged() []any {
	list := make([]any, 0, len(p.Outbounds))
	for i, ob := range p.Outbounds {
		if i == 0 {
			ob = withTag(ob)
		}
		list = append(list, ob)
	}
	return list
}

// Doc returns the stored form of the profile: the bare outbound object, or
// {"chain": [...]} when there are support outbounds.
func (p Profile) Doc() any {
	list := p.Tagged()
	if len(list) == 1 {
		return list[0]
	}
	return map[string]any{"chain": list}
}

// Key identifies the profile's content. Profiles that would generate the same
// config have the same key.
func (p Profile) Key() string { return jsonx.Canonical(p.Doc()) }

// Validate checks the shape every command relies on: a non-empty list, a
// protocol on each outbound, and unique, non-empty support tags. The first
// outbound is retagged when merged, so its tag is unrestricted.
func (p Profile) Validate() error {
	if len(p.Outbounds) == 0 {
		return errors.New("the profile has no outbounds")
	}
	seen := map[string]bool{Tag: true}
	for i, ob := range p.Outbounds {
		if jsonx.Str(ob["protocol"]) == "" {
			return fmt.Errorf("outbound %d has no protocol", i+1)
		}
		if i == 0 {
			continue
		}
		tag := jsonx.Str(ob["tag"])
		if tag == "" {
			return fmt.Errorf("support outbound %d has no tag", i+1)
		}
		if seen[tag] {
			return fmt.Errorf("the outbound tag %q is used twice", tag)
		}
		seen[tag] = true
	}
	return nil
}

// ReadProfile returns the profile held by a JSON document: a chain, a bare
// outbound object, or a complete Xray config. From a complete config it takes
// the proxy outbound together with the outbounds that one dials through. The
// outbounds are returned in the form of Flat.
func ReadProfile(doc map[string]any) (Profile, error) {
	var p Profile
	switch {
	case doc["chain"] != nil:
		list, ok := doc["chain"].([]any)
		if !ok {
			return Profile{}, errors.New(`"chain" must be an array of outbounds`)
		}
		for i, item := range list {
			ob, ok := item.(map[string]any)
			if !ok {
				return Profile{}, fmt.Errorf("outbound %d of the chain is not an object", i+1)
			}
			p.Outbounds = append(p.Outbounds, ob)
		}
	case IsConfig(doc):
		pool, _ := doc["outbounds"].([]any)
		i := findProxy(pool)
		if i < 0 {
			return Profile{}, ErrNoProxy
		}
		var missing []string
		p, missing = Single(pool[i].(map[string]any)).WithDialers(pool)
		if len(missing) > 0 {
			return Profile{}, fmt.Errorf("the proxy outbound dials through %q, which the config does not define", missing[0])
		}
	case doc["protocol"] != nil:
		p = Single(doc)
	default:
		return Profile{}, ErrNoProxy
	}
	for i, ob := range p.Outbounds {
		p.Outbounds[i] = Flat(ob)
	}
	return p, p.Validate()
}

// WithDialers completes the profile with the outbounds of pool that it dials
// through, directly or through another one. It also returns the tags that
// neither the profile nor pool defines: an outbound that dials through one of
// those cannot connect, and xray does not report it when it checks a config.
func (p Profile) WithDialers(pool []any) (Profile, []string) {
	found, missing := p.dialers(pool)
	full := Profile{Outbounds: slices.Clone(p.Outbounds)}
	for _, i := range found {
		full.Outbounds = append(full.Outbounds, pool[i].(map[string]any))
	}
	return full, missing
}

// dialers returns the indexes in pool of the outbounds the profile dials
// through and does not hold itself, and the tags that are defined nowhere.
func (p Profile) dialers(pool []any) (found []int, missing []string) {
	known := map[string]bool{Tag: true}
	for _, ob := range p.Outbounds {
		known[jsonx.Str(ob["tag"])] = true
	}
	var refs []string
	for _, ob := range p.Outbounds {
		refs = append(refs, dialerTags(ob)...)
	}
	for len(refs) > 0 {
		tag := refs[0]
		refs = refs[1:]
		if known[tag] {
			continue
		}
		known[tag] = true
		i := slices.IndexFunc(pool, func(o any) bool { return jsonx.Str(jsonx.At(o, "tag")) == tag })
		if i < 0 {
			missing = append(missing, tag)
			continue
		}
		found = append(found, i)
		refs = append(refs, dialerTags(pool[i])...)
	}
	return found, missing
}

// dialerTags returns the tags of the outbounds that an outbound dials through:
// every dialerProxy (the XHTTP download settings have their own) and the
// older proxySettings.tag.
func dialerTags(ob any) []string {
	var tags []string
	if tag := jsonx.Str(jsonx.At(ob, "proxySettings", "tag")); tag != "" {
		tags = append(tags, tag)
	}
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			for key, value := range x {
				if tag, ok := value.(string); ok && key == "dialerProxy" && tag != "" {
					tags = append(tags, tag)
					continue
				}
				walk(value)
			}
		case []any:
			for _, value := range x {
				walk(value)
			}
		}
	}
	walk(ob)
	slices.Sort(tags)
	return slices.Compact(tags)
}
