// Package link parses proxy share links into Xray outbounds.
package link

import (
	"cmp"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"xs/internal/jsonx"
	"xs/internal/outbound"
)

// Parse converts a share link into an Xray outbound. The second return value
// is a file-name-safe label taken from the link's fragment (or from the server
// address when the link has no fragment).
func Parse(raw string) (map[string]any, string, error) {
	raw = strings.TrimSpace(raw)
	scheme, _, ok := strings.Cut(raw, "://")
	if !ok {
		return nil, "", errors.New("not a share link (expected scheme://...)")
	}
	switch strings.ToLower(scheme) {
	case "vless":
		return parseVLESS(raw)
	default:
		return nil, "", fmt.Errorf("unsupported link scheme %q (supported: vless)", scheme)
	}
}

// parseVLESS handles vless://<id>@<host>:<port>?<params>#<name>.
//
// The link is split by hand instead of with url.Parse: share links in the wild
// carry unescaped characters in the fragment and query that url.Parse rejects.
func parseVLESS(raw string) (map[string]any, string, error) {
	body := raw[len("vless://"):]
	body, fragment, _ := strings.Cut(body, "#")
	authority, query, _ := strings.Cut(body, "?")
	authority, _, _ = strings.Cut(authority, "/")

	sep := strings.LastIndex(authority, "@")
	if sep < 0 {
		return nil, "", errors.New("vless link: missing user id")
	}
	id := unescapePath(authority[:sep])
	if id == "" {
		return nil, "", errors.New("vless link: empty user id")
	}
	hostPort := authority[sep+1:]
	host, portText, err := net.SplitHostPort(hostPort)
	if err != nil {
		return nil, "", fmt.Errorf("vless link: invalid server address %q: %v", hostPort, err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return nil, "", fmt.Errorf("vless link: invalid port %q", portText)
	}
	if host == "" {
		return nil, "", errors.New("vless link: empty server host")
	}

	params := parseQuery(query)
	user := map[string]any{
		"id":         id,
		"encryption": cmp.Or(params["encryption"], "none"),
	}
	if flow := params["flow"]; flow != "" {
		user["flow"] = flow
	}
	stream, err := streamFromParams(params, host)
	if err != nil {
		return nil, "", err
	}

	ob := map[string]any{
		"tag":      outbound.Tag,
		"protocol": "vless",
		"settings": map[string]any{
			"vnext": []any{map[string]any{
				"address": host,
				"port":    port,
				"users":   []any{user},
			}},
		},
		"streamSettings": stream,
	}

	name := outbound.SanitizeName(unescapePath(fragment))
	if name == "" {
		name = outbound.SanitizeName(fmt.Sprintf("%s-%d", host, port))
	}
	return ob, name, nil
}

// streamFromParams builds the streamSettings object from link parameters.
// Keys in params are lower-cased.
func streamFromParams(p map[string]string, address string) (map[string]any, error) {
	stream := map[string]any{}

	network := strings.ToLower(p["type"])
	if network == "" {
		network = "tcp"
	}
	switch network {
	case "tcp", "raw":
		stream["network"] = "tcp"
		if strings.EqualFold(p["headertype"], "http") {
			request := map[string]any{"path": splitList(p["path"], "/")}
			if hosts := splitList(p["host"]); len(hosts) > 0 {
				request["headers"] = map[string]any{"Host": hosts}
			}
			stream["tcpSettings"] = map[string]any{
				"header": map[string]any{"type": "http", "request": request},
			}
		}
	case "ws":
		stream["network"] = "ws"
		ws := map[string]any{"path": cmp.Or(p["path"], "/")}
		if host := p["host"]; host != "" {
			ws["headers"] = map[string]any{"Host": host}
		}
		stream["wsSettings"] = ws
	case "grpc":
		stream["network"] = "grpc"
		grpc := map[string]any{
			"serviceName": p["servicename"],
			"multiMode":   strings.EqualFold(p["mode"], "multi"),
		}
		if authority := p["authority"]; authority != "" {
			grpc["authority"] = authority
		}
		stream["grpcSettings"] = grpc
	case "httpupgrade":
		stream["network"] = "httpupgrade"
		hu := map[string]any{"path": cmp.Or(p["path"], "/")}
		if host := p["host"]; host != "" {
			hu["host"] = host
		}
		stream["httpupgradeSettings"] = hu
	case "xhttp", "splithttp":
		stream["network"] = "xhttp"
		xh := map[string]any{
			"path": cmp.Or(p["path"], "/"),
			"mode": cmp.Or(p["mode"], "auto"),
		}
		if host := p["host"]; host != "" {
			xh["host"] = host
		}
		if extra := p["extra"]; extra != "" {
			var obj map[string]any
			if err := jsonx.Decode([]byte(extra), &obj); err != nil || obj == nil {
				return nil, errors.New("vless link: the extra parameter is not a valid JSON object")
			}
			xh["extra"] = obj
		}
		stream["xhttpSettings"] = xh
	default:
		return nil, fmt.Errorf("vless link: unsupported transport %q (supported: tcp, ws, grpc, httpupgrade, xhttp)", network)
	}

	security := strings.ToLower(p["security"])
	switch security {
	case "", "none":
	case "tls":
		stream["security"] = "tls"
		tls := map[string]any{}
		if sni := serverName(p, address); sni != "" {
			tls["serverName"] = sni
		}
		if fp := p["fp"]; fp != "" {
			tls["fingerprint"] = fp
		}
		if alpn := splitList(p["alpn"]); len(alpn) > 0 {
			tls["alpn"] = alpn
		}
		if truthy(p["allowinsecure"]) || truthy(p["insecure"]) {
			tls["allowInsecure"] = true
		}
		stream["tlsSettings"] = tls
	case "reality":
		publicKey := p["pbk"]
		if publicKey == "" {
			return nil, errors.New("vless link: reality requires the pbk (public key) parameter")
		}
		stream["security"] = "reality"
		reality := map[string]any{
			"fingerprint": cmp.Or(p["fp"], "chrome"),
			"publicKey":   publicKey,
			"shortId":     p["sid"],
		}
		if sni := serverName(p, address); sni != "" {
			reality["serverName"] = sni
		}
		if spx := p["spx"]; spx != "" {
			reality["spiderX"] = spx
		}
		if pqv := p["pqv"]; pqv != "" {
			reality["mldsa65Verify"] = pqv
		}
		stream["realitySettings"] = reality
	default:
		return nil, fmt.Errorf("vless link: unsupported security %q (supported: none, tls, reality)", security)
	}
	return stream, nil
}

// serverName picks the TLS/REALITY server name: an explicit sni (or peer), then
// the host header, then the server address when it is a domain name.
func serverName(p map[string]string, address string) string {
	if sni := cmp.Or(p["sni"], p["peer"], p["host"]); sni != "" {
		return sni
	}
	if net.ParseIP(address) == nil {
		return address
	}
	return ""
}

// parseQuery splits a query string into a map with lower-cased keys. Unlike
// url.ParseQuery it tolerates unescaped characters and keeps going on errors.
func parseQuery(q string) map[string]string {
	out := map[string]string{}
	for _, pair := range strings.Split(q, "&") {
		if pair == "" {
			continue
		}
		key, value, _ := strings.Cut(pair, "=")
		out[strings.ToLower(unescapeQuery(key))] = unescapeQuery(value)
	}
	return out
}

func unescapeQuery(s string) string {
	if u, err := url.QueryUnescape(s); err == nil {
		return u
	}
	return s
}

func unescapePath(s string) string {
	if u, err := url.PathUnescape(s); err == nil {
		return u
	}
	return s
}

// splitList splits a comma-separated value into a JSON array of strings. When
// the value is empty the defaults are returned.
func splitList(s string, defaults ...string) []any {
	var out []any
	for _, part := range strings.Split(s, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	if len(out) == 0 {
		for _, d := range defaults {
			out = append(out, d)
		}
	}
	return out
}

func truthy(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true", "yes":
		return true
	}
	return false
}
