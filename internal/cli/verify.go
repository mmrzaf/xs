package cli

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"

	"xs/internal/jsonx"
)

// verifyService fetches the verify URL through the inbound of the freshly
// generated config, so a config that starts but does not carry traffic is
// caught. It is skipped when --verify-url is empty or the config has no
// loopback HTTP or SOCKS inbound.
func (a *app) verifyService() error {
	if a.verifyURL == "" {
		return nil
	}
	cfg, err := jsonx.ReadObject(a.store.ConfigPath())
	if err != nil {
		return fmt.Errorf("cannot read the new config: %w", err)
	}
	proxy, ok := localProxy(cfg)
	if !ok {
		return nil
	}
	tr := &http.Transport{
		Proxy:             http.ProxyURL(proxy),
		DisableKeepAlives: true,
	}
	defer tr.CloseIdleConnections()
	client := &http.Client{
		Transport: tr,
		Timeout:   15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.verifyURL, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("request through the service failed: %v", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 400 {
		return fmt.Errorf("request through the service returned HTTP %d", resp.StatusCode)
	}
	return nil
}

// localProxy returns the first loopback HTTP or SOCKS inbound of cfg.
func localProxy(cfg map[string]any) (*url.URL, bool) {
	inbounds, _ := cfg["inbounds"].([]any)
	for _, v := range inbounds {
		m, ok := v.(map[string]any)
		if !ok {
			continue
		}
		protocol := jsonx.Str(m["protocol"])
		if protocol != "http" && protocol != "socks" {
			continue
		}
		switch listen := jsonx.Str(m["listen"]); listen {
		case "", "127.0.0.1", "localhost", "::1", "0.0.0.0", "::":
		default:
			continue
		}
		port := jsonx.Str(m["port"])
		if port == "" {
			continue
		}
		scheme := protocol
		if protocol == "socks" {
			scheme = "socks5"
		}
		proxy := &url.URL{Scheme: scheme, Host: net.JoinHostPort("127.0.0.1", port)}
		if user := jsonx.Str(jsonx.At(m, "settings", "accounts", 0, "user")); user != "" {
			proxy.User = url.UserPassword(user, jsonx.Str(jsonx.At(m, "settings", "accounts", 0, "pass")))
		}
		return proxy, true
	}
	return nil, false
}
