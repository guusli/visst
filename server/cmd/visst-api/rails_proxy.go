package main

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
)

// railsProxy passes requests Go does not serve on to Rails, so the app is
// reached through Go while endpoints move over one at a time. Rails sees the
// request as it arrived: same Host, and the X-Forwarded-* headers set by the
// proxy in front, which its CSRF origin check and secure cookies depend on.
func railsProxy(railsURL string) (http.Handler, error) {
	if railsURL == "" {
		return nil, nil
	}
	target, err := url.Parse(railsURL)
	if err != nil || target.Scheme == "" || target.Host == "" {
		return nil, fmt.Errorf("RAILS_URL %q is not a URL like http://web:3000", railsURL)
	}
	return &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(target)
			r.Out.Host = r.In.Host
			for name, values := range r.In.Header {
				if name == "Forwarded" || strings.HasPrefix(name, "X-Forwarded-") {
					r.Out.Header[name] = values
				}
			}
			r.SetXForwarded()
			restoreHeader(r, "X-Forwarded-Host")
			restoreHeader(r, "X-Forwarded-Proto")
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			slog.Error("rails unreachable", "method", r.Method, "path", r.URL.Path, "err", err)
			w.WriteHeader(http.StatusBadGateway)
		},
	}, nil
}

func restoreHeader(r *httputil.ProxyRequest, name string) {
	if value := r.In.Header.Get(name); value != "" {
		r.Out.Header.Set(name, value)
	}
}
