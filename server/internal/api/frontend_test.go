package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
)

func TestFrontendHandler(t *testing.T) {
	handler := secured(frontendHandler(fstest.MapFS{
		"index.html":       {Data: []byte("page")},
		"assets/app-1a.js": {Data: []byte("script")},
	}))
	tests := []struct {
		path, body, location string
		status               int
	}{
		{path: "/", status: http.StatusOK, body: "page"},
		{path: "/accounts/1", status: http.StatusOK, body: "page"},
		{path: "/assets/app-1a.js", status: http.StatusOK, body: "script"},
		{path: "/assets/old.js", status: http.StatusNotFound},
		{path: "/api/v1/nothing", status: http.StatusNotFound},
		{path: "/next", status: http.StatusMovedPermanently, location: "/"},
		{path: "/next/settings/banks?result=connected", status: http.StatusMovedPermanently, location: "/settings/banks?result=connected"},
		{path: "/next//evil.example", status: http.StatusMovedPermanently, location: "/evil.example"},
		{path: "/nextdoor", status: http.StatusOK, body: "page"},
	}
	for _, test := range tests {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, test.path, nil))
		if recorder.Code != test.status || recorder.Header().Get("Location") != test.location {
			t.Errorf("%s: %d %q", test.path, recorder.Code, recorder.Header().Get("Location"))
		}
		if test.body != "" && recorder.Body.String() != test.body {
			t.Errorf("%s: body %q", test.path, recorder.Body.String())
		}
		if recorder.Header().Get("Content-Security-Policy") == "" {
			t.Errorf("%s: no content security policy", test.path)
		}
	}
}
