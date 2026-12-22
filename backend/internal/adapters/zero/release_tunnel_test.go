package zero

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

// The local fixture terminates TLS only after accepting a tunnel request for
// the expected destination. No network connection outside loopback is needed.
func TestIssue85ReleaseHTTPSViaDedicatedTunnel(t *testing.T) {
	origin := httptest.NewTLSServer(http.NotFoundHandler())
	defer origin.Close()
	roots := x509.NewCertPool()
	roots.AddCert(origin.Certificate())
	for _, mode := range []string{ReleaseProxyModeHTTP, ReleaseProxyModeSOCKS5} {
		t.Run(mode, func(t *testing.T) {
			ln, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			cfg := ReleaseProxyConfig{Mode: mode, Scheme: mode, Address: ln.Addr().String()}
			if mode == ReleaseProxyModeHTTP {
				cfg.Username, cfg.Password = "test", "fixture"
			}
			allowFixture := func(u *url.URL) error {
				if u.Scheme != "https" || u.Host != "127.0.0.1:443" {
					return fmt.Errorf("unexpected test destination")
				}
				return nil
			}
			client, err := NewReleaseHTTPClient(cfg, allowFixture)
			if err != nil {
				t.Fatal(err)
			}
			defer client.CloseIdleConnections()
			client.Transport.(*http.Transport).TLSClientConfig.RootCAs = roots
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			done := make(chan error, 1)
			go func() {
				done <- serveReleaseTunnelFixture(ln, mode, origin.TLS.Clone())
			}()
			body, _, err := DoSafeReleaseGet(ctx, client, "https://127.0.0.1:443/manifest.json", nil, 1024, ReleaseRetryPolicy{MaxAttempts: 1}, allowFixture)
			ln.Close()
			if serverErr := <-done; serverErr != nil {
				t.Fatalf("tunnel: %v (client: %v)", serverErr, err)
			}
			if err != nil || string(body) != "ok" {
				t.Fatalf("release read failed: %q, %v", body, err)
			}
		})
	}
}

func serveReleaseTunnelFixture(ln net.Listener, mode string, tlsConfig *tls.Config) error {
	conn, err := ln.Accept()
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return err
	}
	if mode == ReleaseProxyModeHTTP {
		req, err := http.ReadRequest(bufio.NewReader(conn))
		if err != nil {
			return err
		}
		if req.Method != http.MethodConnect || req.Host != "127.0.0.1:443" || req.Header.Get("Proxy-Authorization") == "" {
			return fmt.Errorf("expected authenticated CONNECT to release host")
		}
		if _, err := io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
			return err
		}
	} else {
		for _, step := range []struct{ want, reply []byte }{
			{[]byte{5, 1, 0}, []byte{5, 0}},
			{[]byte{5, 1, 0, 1, 127, 0, 0, 1, 1, 187}, []byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0}},
		} {
			got := make([]byte, len(step.want))
			if _, err := io.ReadFull(conn, got); err != nil {
				return err
			}
			if string(got) != string(step.want) {
				return fmt.Errorf("unexpected SOCKS5 handshake")
			}
			if _, err := conn.Write(step.reply); err != nil {
				return err
			}
		}
	}
	secure := tls.Server(conn, tlsConfig)
	req, err := http.ReadRequest(bufio.NewReader(secure))
	if err != nil {
		return err
	}
	if req.Method != http.MethodGet || req.URL.Path != "/manifest.json" || req.Header.Get("Proxy-Authorization") != "" {
		return fmt.Errorf("unexpected upstream request or leaked proxy credentials")
	}
	_, err = io.WriteString(secure, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\nok")
	return err
}
