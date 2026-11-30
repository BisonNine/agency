/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package middleware

import (
	"net/http"

	"go.bison9.com/agency/config"
)

// TrustedProxy attributes a request to the client behind a trusted reverse
// proxy (gateway.trusted_proxies): when the TCP peer is in the set read
// through current, r.RemoteAddr is replaced with the address from X-Real-IP
// (else the first X-Forwarded-For entry), so the IP allowlist, the login
// lockout, lockout_exempt, logs and the audit log all see the real client.
// From any other peer those headers are ignored. It must be the outermost
// handler. The set is read per request, so a config reload applies at once.
// A forwarded request from an untrusted loopback peer is recorded in watch
// (nil records nothing); it is handled like any other.
func TrustedProxy(current func() *config.TrustedProxySet, watch *ProxyWatch, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		trusted := current()
		watch.observe(r, trusted)
		addr := trusted.ClientAddr(r.RemoteAddr, r.Header.Get("X-Real-IP"), r.Header.Get("X-Forwarded-For"))
		if peer := clientIPFromRemoteAddr(r.RemoteAddr); peer == nil || peer.String() != addr {
			r.RemoteAddr = addr
		}
		next.ServeHTTP(w, r)
	})
}
