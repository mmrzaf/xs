package outbound

import (
	"errors"
	"fmt"

	"xs/internal/jsonx"
)

// Profile is one stored connection. The first outbound is the one traffic
// uses; later outbounds are support for it, such as a WARP first hop named by
// sockopt.dialerProxy. A single outbound is a one-element profile.
type Profile struct {
	Outbounds []map[string]any
}

// Primary returns the outbound that carries traffic.
func (p Profile) Primary() map[string]any {
	if len(p.Outbounds) == 0 {
		return nil
	}
	return p.Outbounds[0]
}

// ChainLen returns how many outbounds the profile contains.
func (p Profile) ChainLen() int { return len(p.Outbounds) }

// Validate checks the shape every command relies on: a non-empty list, a
// protocol on each outbound, and unique, non-empty support tags. The first
// outbound is retagged proxy when merged, so its tag is unrestricted.
func (p Profile) Validate() error {
	if len(p.Outbounds) == 0 {
		return errors.New("profile has no outbounds")
	}
	seen := map[string]bool{Tag: true}
	for i, ob := range p.Outbounds {
		if ob == nil || jsonx.Str(ob["protocol"]) == "" {
			return fmt.Errorf("outbound %d has no protocol", i)
		}
		if i == 0 {
			continue
		}
		tag := jsonx.Str(ob["tag"])
		if tag == "" {
			return fmt.Errorf("support outbound %d has no tag", i)
		}
		if seen[tag] {
			return fmt.Errorf("duplicate outbound tag %q", tag)
		}
		seen[tag] = true
	}
	return nil
}

// ProfileFromDoc reads a stored profile: either the legacy bare outbound
// object, or {"chain": [outbound, ...]}.
func ProfileFromDoc(doc map[string]any) (Profile, bool) {
	raw, ok := doc["chain"].([]any)
	if !ok {
		if doc["protocol"] == nil {
			return Profile{}, false
		}
		p := Profile{Outbounds: []map[string]any{doc}}
		return p, p.Validate() == nil
	}
	out := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		ob, ok := item.(map[string]any)
		if !ok {
			return Profile{}, false
		}
		out = append(out, ob)
	}
	p := Profile{Outbounds: out}
	return p, p.Validate() == nil
}

// ProfileKey is a stable identity for duplicate detection. A one-outbound
// profile uses the legacy outbound key; a chain uses its full ordered chain.
func ProfileKey(p Profile) string {
	if len(p.Outbounds) == 0 {
		return ""
	}
	if len(p.Outbounds) == 1 {
		return jsonx.Canonical(WithTag(p.Outbounds[0]))
	}
	chain := make([]any, 0, len(p.Outbounds))
	chain = append(chain, WithTag(p.Outbounds[0]))
	for _, ob := range p.Outbounds[1:] {
		chain = append(chain, ob)
	}
	return jsonx.Canonical(map[string]any{"chain": chain})
}

// MergeProfile combines base with a profile. The first profile outbound is
// tagged proxy and placed first (Xray's default route); the remaining profile
// outbounds follow it, then the base outbounds.
func MergeProfile(base map[string]any, p Profile) map[string]any {
	cfg := make(map[string]any, len(base)+1)
	for k, v := range base {
		cfg[k] = v
	}
	var outbounds []any
	if len(p.Outbounds) > 0 {
		outbounds = append(outbounds, WithTag(p.Outbounds[0]))
		for _, ob := range p.Outbounds[1:] {
			outbounds = append(outbounds, ob)
		}
	}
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
