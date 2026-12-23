package cli

import (
	"context"
	"flag"
	"fmt"
	"net"
	"net/url"
	"time"

	"xs/internal/jsonx"
	"xs/internal/probe"
	"xs/internal/switcher"
)

const (
	defaultSettle = 5 * time.Second
	verifyTimeout = 10 * time.Second
	// verifyAttempts keeps one lost request from undoing a good switch.
	verifyAttempts = 2
)

// checkOptions are the settings of --check, shared by `use` and `back`.
type checkOptions struct {
	enabled   bool
	settle    time.Duration
	verifyURL string
}

func (o *checkOptions) register(flags *flag.FlagSet) {
	flags.BoolVar(&o.enabled, "check", false, "confirm that the service stays up and passes traffic; roll back when it does not")
	flags.DurationVar(&o.settle, "settle", defaultSettle, "with --check, how long the service must stay up")
	flags.StringVar(&o.verifyURL, "verify-url", defaultProbeURL, "with --check, the URL fetched through the service; empty skips it")
}

func (o checkOptions) validate(flags *flag.FlagSet) error {
	if !o.enabled {
		group := newFlags("check")
		new(checkOptions).register(group)
		if given := givenOf(flags, group); given != "" && given != "check" {
			return usagef("--%s only applies with --check", given)
		}
		return nil
	}
	if o.settle <= 0 {
		return usagef("--settle must be positive")
	}
	if o.verifyURL != "" {
		return checkURL("verify-url", o.verifyURL)
	}
	return nil
}

func (a *app) newSwitcher(o checkOptions) switcher.Switcher {
	s := switcher.Switcher{Store: a.store, Ctl: a.ctl}
	if o.enabled {
		s.Check = &switcher.Check{Settle: o.settle}
		if o.verifyURL != "" {
			s.Check.Verify = func(ctx context.Context) error { return a.verify(ctx, o.verifyURL) }
		}
	}
	return s
}

// verify fetches target through the inbound of the installed config, so a
// config that starts but does not carry traffic is caught.
func (a *app) verify(ctx context.Context, target string) error {
	cfg, err := jsonx.ReadObject(a.store.ConfigPath())
	if err != nil {
		return err
	}
	proxy := localProxy(cfg)
	if proxy == nil {
		fmt.Fprintln(a.errOut, "traffic was not checked: the config has no local HTTP or SOCKS inbound")
		return nil
	}
	for attempt := 1; ; attempt++ {
		err := probe.Fetch(ctx, proxy, target, verifyTimeout)
		if err == nil || attempt == verifyAttempts || ctx.Err() != nil {
			return err
		}
	}
}

// localProxy returns the address of the first HTTP or SOCKS inbound of cfg that
// listens on loopback, or nil.
func localProxy(cfg map[string]any) *url.URL {
	inbounds, _ := cfg["inbounds"].([]any)
	for _, in := range inbounds {
		var scheme string
		switch jsonx.Str(jsonx.At(in, "protocol")) {
		case "http":
			scheme = "http"
		case "socks", "mixed":
			scheme = "socks5"
		default:
			continue
		}
		var host string
		switch jsonx.Str(jsonx.At(in, "listen")) {
		case "", "127.0.0.1", "localhost", "0.0.0.0", "::":
			host = "127.0.0.1"
		case "::1":
			host = "::1"
		default:
			continue
		}
		port := jsonx.Str(jsonx.At(in, "port"))
		if port == "" {
			continue
		}
		proxy := &url.URL{Scheme: scheme, Host: net.JoinHostPort(host, port)}
		if user := jsonx.Str(jsonx.At(in, "settings", "accounts", 0, "user")); user != "" {
			proxy.User = url.UserPassword(user, jsonx.Str(jsonx.At(in, "settings", "accounts", 0, "pass")))
		}
		return proxy
	}
	return nil
}
