package link

import (
	"reflect"
	"strings"
	"testing"

	"xs/internal/jsonx"
	"xs/internal/testutil"
)

const testID = "11111111-2222-3333-4444-555555555555"

func mustParse(t *testing.T, link string) (map[string]any, string) {
	t.Helper()
	parsed, err := Parse(link)
	if err != nil {
		t.Fatalf("Parse(%q): %v", link, err)
	}
	if len(parsed.Unknown) > 0 {
		t.Errorf("Parse(%q) does not know %v", link, parsed.Unknown)
	}
	return parsed.Outbound, parsed.Name
}

func TestParseVLESSReality(t *testing.T) {
	link := "vless://" + testID + "@nl.example.com:443?type=tcp&security=reality&sni=www.microsoft.com" +
		"&fp=chrome&pbk=PUBKEY&sid=ab12&spx=%2F&flow=xtls-rprx-vision&encryption=none#NL%20Reality%201"
	ob, name := mustParse(t, link)

	if name != "NL-Reality-1" {
		t.Errorf("name = %q", name)
	}
	testutil.Expect(t, ob, "proxy", "tag")
	testutil.Expect(t, ob, "vless", "protocol")
	testutil.Expect(t, ob, "nl.example.com", "settings", "vnext", 0, "address")
	testutil.Expect(t, ob, 443, "settings", "vnext", 0, "port")
	testutil.Expect(t, ob, testID, "settings", "vnext", 0, "users", 0, "id")
	testutil.Expect(t, ob, "xtls-rprx-vision", "settings", "vnext", 0, "users", 0, "flow")
	testutil.Expect(t, ob, "none", "settings", "vnext", 0, "users", 0, "encryption")
	testutil.Expect(t, ob, "tcp", "streamSettings", "network")
	testutil.Expect(t, ob, "reality", "streamSettings", "security")
	testutil.Expect(t, ob, "www.microsoft.com", "streamSettings", "realitySettings", "serverName")
	testutil.Expect(t, ob, "chrome", "streamSettings", "realitySettings", "fingerprint")
	testutil.Expect(t, ob, "PUBKEY", "streamSettings", "realitySettings", "publicKey")
	testutil.Expect(t, ob, "ab12", "streamSettings", "realitySettings", "shortId")
	testutil.Expect(t, ob, "/", "streamSettings", "realitySettings", "spiderX")
}

func TestParseVLESSRealityDefaults(t *testing.T) {
	ob, _ := mustParse(t, "vless://"+testID+"@203.0.113.7:443?security=reality&pbk=K&sni=example.org")
	testutil.Expect(t, ob, "chrome", "streamSettings", "realitySettings", "fingerprint")
	testutil.Expect(t, ob, "", "streamSettings", "realitySettings", "shortId")
	if jsonx.At(ob, "settings", "vnext", 0, "users", 0, "flow") != nil {
		t.Error("flow must be absent when the link has none")
	}
}

func TestParseVLESSWebSocketTLS(t *testing.T) {
	link := "vless://" + testID + "@cdn.example.com:443?type=ws&security=tls&host=ws.example.com" +
		"&path=%2Fws%3Fed%3D2048&alpn=h2%2Chttp%2F1.1&fp=firefox&allowInsecure=1#DE"
	ob, name := mustParse(t, link)

	if name != "DE" {
		t.Errorf("name = %q", name)
	}
	testutil.Expect(t, ob, "ws", "streamSettings", "network")
	testutil.Expect(t, ob, "/ws?ed=2048", "streamSettings", "wsSettings", "path")
	testutil.Expect(t, ob, "ws.example.com", "streamSettings", "wsSettings", "host")
	testutil.Expect(t, ob, "tls", "streamSettings", "security")
	// No sni given: the host header is used.
	testutil.Expect(t, ob, "ws.example.com", "streamSettings", "tlsSettings", "serverName")
	testutil.Expect(t, ob, "firefox", "streamSettings", "tlsSettings", "fingerprint")
	testutil.Expect(t, ob, "[h2 http/1.1]", "streamSettings", "tlsSettings", "alpn")
	testutil.Expect(t, ob, true, "streamSettings", "tlsSettings", "allowInsecure")
}

func TestParseVLESSTLSServerNameFallback(t *testing.T) {
	ob, _ := mustParse(t, "vless://"+testID+"@example.com:443?security=tls")
	testutil.Expect(t, ob, "example.com", "streamSettings", "tlsSettings", "serverName")

	ob, _ = mustParse(t, "vless://"+testID+"@203.0.113.7:443?security=tls")
	if jsonx.At(ob, "streamSettings", "tlsSettings", "serverName") != nil {
		t.Error("an IP address must not become the server name")
	}
	if jsonx.At(ob, "streamSettings", "tlsSettings", "allowInsecure") != nil {
		t.Error("allowInsecure must be absent unless requested")
	}
}

func TestParseVLESSGRPC(t *testing.T) {
	ob, _ := mustParse(t, "vless://"+testID+"@g.example.com:443?type=grpc&serviceName=svc&mode=multi&security=tls&sni=g.example.com")
	testutil.Expect(t, ob, "grpc", "streamSettings", "network")
	testutil.Expect(t, ob, "svc", "streamSettings", "grpcSettings", "serviceName")
	testutil.Expect(t, ob, true, "streamSettings", "grpcSettings", "multiMode")
}

func TestParseVLESSXHTTP(t *testing.T) {
	extra := "%7B%22xPaddingBytes%22%3A%22100-1000%22%7D"
	ob, _ := mustParse(t, "vless://"+testID+"@x.example.com:443?type=xhttp&path=%2Fx&mode=packet-up&security=tls&extra="+extra)
	testutil.Expect(t, ob, "xhttp", "streamSettings", "network")
	testutil.Expect(t, ob, "/x", "streamSettings", "xhttpSettings", "path")
	testutil.Expect(t, ob, "packet-up", "streamSettings", "xhttpSettings", "mode")
	testutil.Expect(t, ob, "100-1000", "streamSettings", "xhttpSettings", "extra", "xPaddingBytes")

	ob, _ = mustParse(t, "vless://"+testID+"@x.example.com:443?type=splithttp")
	testutil.Expect(t, ob, "xhttp", "streamSettings", "network")
	testutil.Expect(t, ob, "auto", "streamSettings", "xhttpSettings", "mode")
}

func TestParseVLESSHTTPUpgrade(t *testing.T) {
	ob, _ := mustParse(t, "vless://"+testID+"@h.example.com:80?type=httpupgrade&path=%2Fup&host=h.example.com")
	testutil.Expect(t, ob, "httpupgrade", "streamSettings", "network")
	testutil.Expect(t, ob, "/up", "streamSettings", "httpupgradeSettings", "path")
	testutil.Expect(t, ob, "h.example.com", "streamSettings", "httpupgradeSettings", "host")
}

func TestParseVLESSTCPHTTPHeader(t *testing.T) {
	ob, _ := mustParse(t, "vless://"+testID+"@t.example.com:80?type=tcp&headerType=http&host=a.com%2Cb.com")
	testutil.Expect(t, ob, "http", "streamSettings", "tcpSettings", "header", "type")
	testutil.Expect(t, ob, "[/]", "streamSettings", "tcpSettings", "header", "request", "path")
	testutil.Expect(t, ob, "[a.com b.com]", "streamSettings", "tcpSettings", "header", "request", "headers", "Host")
}

func TestParseVLESSIPv6AndNames(t *testing.T) {
	ob, name := mustParse(t, "vless://"+testID+"@[2001:db8::1]:8443?security=none#v6")
	testutil.Expect(t, ob, "2001:db8::1", "settings", "vnext", 0, "address")
	testutil.Expect(t, ob, 8443, "settings", "vnext", 0, "port")
	if jsonx.At(ob, "streamSettings", "security") != nil {
		t.Error("security must be absent for none")
	}
	if name != "v6" {
		t.Errorf("name = %q", name)
	}

	// No fragment: the name comes from the server address.
	_, name = mustParse(t, "vless://"+testID+"@nl.example.com:443")
	if name != "nl.example.com-443" {
		t.Errorf("name = %q", name)
	}
	// A fragment that is not valid percent-encoding is still used.
	_, name = mustParse(t, "vless://"+testID+"@nl.example.com:443#100%")
	if name != "100" {
		t.Errorf("name = %q", name)
	}
	// A fragment with nothing usable falls back to the address.
	_, name = mustParse(t, "vless://"+testID+"@nl.example.com:443#%F0%9F%87%A9%F0%9F%87%AA")
	if name != "nl.example.com-443" {
		t.Errorf("name = %q", name)
	}
}

func TestParseVLESSLenient(t *testing.T) {
	// Trailing slash before the query, upper-case scheme, mixed-case keys and
	// an unescaped path with a '?' inside.
	ob, _ := mustParse(t, "VLESS://"+testID+"@a.example.com:443/?Type=ws&Security=tls&Path=/ws?ed=2048&SNI=a.example.com")
	testutil.Expect(t, ob, "ws", "streamSettings", "network")
	testutil.Expect(t, ob, "/ws?ed=2048", "streamSettings", "wsSettings", "path")
	testutil.Expect(t, ob, "a.example.com", "streamSettings", "tlsSettings", "serverName")
}

func TestParseLinkErrors(t *testing.T) {
	tests := []struct {
		link string
		want string
	}{
		{"example.com", "unsupported link scheme"},
		{"trojan://pw@example.com:443", "unsupported link scheme"},
		{"vless://example.com:443", "missing user id"},
		{"vless://@example.com:443", "empty user id"},
		{"vless://" + testID + "@example.com", "invalid server address"},
		{"vless://" + testID + "@example.com:99999", "invalid port"},
		{"vless://" + testID + "@example.com:abc", "invalid port"},
		{"vless://" + testID + "@:443", "empty server host"},
		{"vless://" + testID + "@example.com:443?security=reality", "pbk"},
		{"vless://" + testID + "@example.com:443?type=kcp", "unsupported transport"},
		{"vless://" + testID + "@example.com:443?security=xtls", "unsupported security"},
		{"vless://" + testID + "@example.com:443?type=xhttp&extra=notjson", "extra"},
		{"vless://" + testID + "@example.com:443?fm=[]", "fm"},
	}
	for _, tt := range tests {
		_, err := Parse(tt.link)
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("Parse(%q) error = %v, want it to contain %q", tt.link, err, tt.want)
		}
	}
}

func TestParseVLESSTLSVerification(t *testing.T) {
	ob, _ := mustParse(t, "vless://"+testID+"@example.com:443?security=tls&ech=ECH&pcs=PIN&vcn=cert.example.com"+
		"&fm=%7B%22tcp%22%3A%5B%7B%22type%22%3A%22fragment%22%7D%5D%7D")
	testutil.Expect(t, ob, "ECH", "streamSettings", "tlsSettings", "echConfigList")
	testutil.Expect(t, ob, "PIN", "streamSettings", "tlsSettings", "pinnedPeerCertSha256")
	testutil.Expect(t, ob, "cert.example.com", "streamSettings", "tlsSettings", "verifyPeerCertByName")
	testutil.Expect(t, ob, "fragment", "streamSettings", "finalmask", "tcp", 0, "type")
}

func TestParseReportsUnknownParameters(t *testing.T) {
	parsed, err := Parse("vless://" + testID + "@example.com:443?type=tcp&zeta=1&Alpha=2&headerType=none")
	if err != nil || !reflect.DeepEqual(parsed.Unknown, []string{"alpha", "zeta"}) {
		t.Errorf("Unknown = %v, %v", parsed.Unknown, err)
	}
}
