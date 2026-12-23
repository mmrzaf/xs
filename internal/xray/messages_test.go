package xray

import "testing"

func TestStartError(t *testing.T) {
	cases := map[string]struct{ output, want string }{
		"rejected config": {
			"Xray 26.1.1 (Xray, Penetrates Everything.)\n" +
				"2026/01/01 00:00:00 [Info] infra/conf/serial: Reading config: &{Name:/x/.xs-1.json Format:json}\n" +
				"Failed to start: main: failed to load config files: [/x/.xs-1.json] > infra/conf: failed to build outbound config with tag proxy > infra/conf: vless without TLS is prohibited\n",
			"failed to build outbound config with tag proxy: vless without TLS is prohibited",
		},
		"failed start": {
			"Failed to start: main: failed to create server > app/proxyman/outbound: existing tag found: a",
			"failed to create server: existing tag found: a",
		},
		"other text": {"exec format error", "exec format error"},
		"empty":      {"\n", ""},
	}
	for name, c := range cases {
		if got := StartError(c.output); got != c.want {
			t.Errorf("%s: StartError = %q, want %q", name, got, c.want)
		}
	}
}

func TestDialError(t *testing.T) {
	const prefix = "2026/01/01 00:00:00.000000 [Info] [1] app/proxyman/outbound: failed to process outbound traffic > "
	cases := map[string]struct{ log, want string }{
		"retried": {
			"x\n" + prefix + "proxy/vless/outbound: failed to find an available destination > common/retry: [transport/internet/tcp: failed to dial to dest > dial tcp: lookup a.invalid: no such host] > common/retry: all retry attempts failed\ny\n",
			"dial tcp: lookup a.invalid: no such host",
		},
		"single":  {prefix + "proxy/masque: the key does not match", "the key does not match"},
		"nothing": {"2026/01/01 00:00:00 [Warning] core: Xray started\n", ""},
	}
	for name, c := range cases {
		if got := DialError(c.log); got != c.want {
			t.Errorf("%s: DialError = %q, want %q", name, got, c.want)
		}
	}
}
