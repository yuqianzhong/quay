package httpx_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/yuqianzhong/quay/httpx"
	"github.com/yuqianzhong/quay/log"
)

func TestTrustedProxyIPMiddleware(t *testing.T) {
	t.Parallel()

	t.Run("DefaultIgnoresForwardedHeadersAndStripsRemotePort", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name       string
			remoteAddr string
			wantIP     string
		}{
			{name: "IPv4WithPort", remoteAddr: "198.51.100.7:54321", wantIP: "198.51.100.7"},
			{name: "IPv6WithPort", remoteAddr: "[2001:db8::1]:54321", wantIP: "2001:db8::1"},
			{name: "IPv4MappedIPv6", remoteAddr: "[::ffff:198.51.100.7]:54321", wantIP: "198.51.100.7"},
			{name: "BareIPv4", remoteAddr: "198.51.100.7", wantIP: "198.51.100.7"},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				mem, logger := newMemoryLogHandler()
				var gotCtxIP string
				h := httpx.TrustedProxyIP()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					gotCtxIP = log.ClientIPFromContext(r.Context())
					logger.InfoContext(r.Context(), "handled")
					w.WriteHeader(http.StatusOK)
				}))

				req := httptest.NewRequest(http.MethodGet, "/ip", nil)
				req.RemoteAddr = tc.remoteAddr
				req.Header.Set("X-Forwarded-For", "203.0.113.9")
				req.Header.Set("X-Real-IP", "203.0.113.10")
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, req)

				if gotCtxIP != tc.wantIP {
					t.Fatalf("ClientIPFromContext = %q, want %q", gotCtxIP, tc.wantIP)
				}
				entries := mem.Entries()
				if len(entries) != 1 || entries[0].Attrs["client_ip"] != tc.wantIP {
					t.Fatalf("log entries = %+v, want client_ip=%q", entries, tc.wantIP)
				}
			})
		}
	})

	t.Run("RightToLeftXFFStrippingAndSecurityBoundaries", func(t *testing.T) {
		t.Parallel()

		prefixes, err := httpx.ParseTrustedProxies([]string{"10.0.0.0/8", "172.16.0.0/12", "fd00::/8"})
		if err != nil {
			t.Fatalf("ParseTrustedProxies failed: %v", err)
		}

		cases := []struct {
			name       string
			remoteAddr string
			xffHeaders []string
			xRealIP    string
			trustReal  bool
			wantIP     string
		}{
			{
				name:       "UntrustedPeerCannotSpoofXFF",
				remoteAddr: "198.51.100.7:12345",
				xffHeaders: []string{"203.0.113.9"},
				xRealIP:    "203.0.113.88",
				trustReal:  true,
				wantIP:     "198.51.100.7",
			},
			{
				name:       "TrustedPeerStripsRightToLeftIgnoringSpoofedLeft",
				remoteAddr: "10.0.0.5:12345",
				xffHeaders: []string{"1.1.1.1, 203.0.113.9, 172.16.0.2"},
				wantIP:     "203.0.113.9",
			},
			{
				name:       "MultipleXFFHeaderLinesMergedInOrder",
				remoteAddr: "10.0.0.5:12345",
				xffHeaders: []string{"1.1.1.1, 203.0.113.9", "172.16.0.2, 10.1.2.3"},
				wantIP:     "203.0.113.9",
			},
			{
				name:       "MalformedHopStopsWalkAtLastValidRightmost",
				remoteAddr: "10.0.0.5:12345",
				xffHeaders: []string{"203.0.113.9, not-an-ip, 172.16.0.2"},
				wantIP:     "172.16.0.2",
			},
			{
				name:       "MalformedRightmostHopFallsBackToRemoteAddr",
				remoteAddr: "10.0.0.5:12345",
				xffHeaders: []string{"203.0.113.9, garbage"},
				wantIP:     "10.0.0.5",
			},
			{
				name:       "AllTrustedHopsReturnLeftmostValidIP",
				remoteAddr: "10.0.0.5:12345",
				xffHeaders: []string{"10.0.0.1, 172.16.0.2"},
				wantIP:     "10.0.0.1",
			},
			{
				name:       "IPv6TrustedProxyStripsRightToLeft",
				remoteAddr: "[fd00::1]:9999",
				xffHeaders: []string{"2001:db8::42, fd00::2"},
				wantIP:     "2001:db8::42",
			},
			{
				name:       "IPv4MappedIPv6TrustedPeerUnmappedBeforeMatch",
				remoteAddr: "[::ffff:10.0.0.5]:9999",
				xffHeaders: []string{"203.0.113.77, ::ffff:172.16.0.2"},
				wantIP:     "203.0.113.77",
			},
			{
				name:       "XRealIPIgnoredByDefault",
				remoteAddr: "10.0.0.5:12345",
				xRealIP:    "203.0.113.88",
				trustReal:  false,
				wantIP:     "10.0.0.5",
			},
			{
				name:       "XRealIPUsedWhenEnabledAndNoXFF",
				remoteAddr: "10.0.0.5:12345",
				xRealIP:    "203.0.113.88",
				trustReal:  true,
				wantIP:     "203.0.113.88",
			},
			{
				name:       "XFFTakesPrecedenceOverXRealIP",
				remoteAddr: "10.0.0.5:12345",
				xffHeaders: []string{"203.0.113.9, 172.16.0.2"},
				xRealIP:    "203.0.113.88",
				trustReal:  true,
				wantIP:     "203.0.113.9",
			},
			{
				name:       "InvalidXRealIPFallsBackToRemoteAddr",
				remoteAddr: "10.0.0.5:12345",
				xRealIP:    "invalid-ip",
				trustReal:  true,
				wantIP:     "10.0.0.5",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				var gotIP string
				h := httpx.TrustedProxyIP(
					httpx.WithTrustedProxies(prefixes...),
					httpx.WithTrustRealIPHeader(tc.trustReal),
				)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					gotIP = log.ClientIPFromContext(r.Context())
					w.WriteHeader(http.StatusOK)
				}))

				req := httptest.NewRequest(http.MethodGet, "/ip", nil)
				req.RemoteAddr = tc.remoteAddr
				for _, v := range tc.xffHeaders {
					req.Header.Add("X-Forwarded-For", v)
				}
				if tc.xRealIP != "" {
					req.Header.Set("X-Real-IP", tc.xRealIP)
				}
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, req)

				if gotIP != tc.wantIP {
					t.Fatalf("client_ip = %q, want %q", gotIP, tc.wantIP)
				}
			})
		}
	})

	t.Run("RealHTTPServerLoopbackTrustedProxy", func(t *testing.T) {
		t.Parallel()

		prefixes, err := httpx.ParseTrustedProxies([]string{"127.0.0.0/8", "::1/128"})
		if err != nil {
			t.Fatalf("ParseTrustedProxies failed: %v", err)
		}

		mem, logger := newMemoryLogHandler()
		r := chi.NewRouter()
		r.Use(httpx.TrustedProxyIP(httpx.WithTrustedProxies(prefixes...)))
		r.Get("/whoami", func(w http.ResponseWriter, r *http.Request) {
			logger.InfoContext(r.Context(), "whoami")
			_, _ = w.Write([]byte(log.ClientIPFromContext(r.Context())))
		})

		srv := httptest.NewServer(r)
		defer srv.Close()

		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/whoami", nil)
		req.Header.Set("X-Forwarded-For", "198.51.100.2, 203.0.113.55, 127.0.0.1")
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("GET failed: %v", err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()

		if string(body) != "203.0.113.55" {
			t.Fatalf("body = %q, want %q", string(body), "203.0.113.55")
		}
		entries := mem.Entries()
		if len(entries) != 1 || entries[0].Attrs["client_ip"] != "203.0.113.55" {
			t.Fatalf("log entries = %+v, want client_ip=203.0.113.55", entries)
		}
	})
}
