package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
)

func TestListenAddress(t *testing.T) {
	for _, tc := range []struct {
		configured string
		port       int
		want       string
	}{
		{"127.0.0.1:8080", 0, "127.0.0.1:8080"},
		{"127.0.0.1:8080", 9090, "127.0.0.1:9090"},
		{"[::1]:8080", 9090, "[::1]:9090"},
		{":8080", 9090, ":9090"},
		{"8080", 0, ":8080"},
		{"8080", 9090, "127.0.0.1:9090"},
	} {
		if got := listenAddress(tc.configured, tc.port); got != tc.want {
			t.Errorf("listenAddress(%q, %d) = %q, want %q", tc.configured, tc.port, got, tc.want)
		}
	}
}

func TestEmbeddedFrontend(t *testing.T) {
	files := fstest.MapFS{"frontend/README.md": {Data: []byte("internal")}}
	if embeddedFrontend(files) != nil {
		t.Error("an unbuilt frontend should run in API-only mode")
	}
	files["frontend/dist/index.html"] = &fstest.MapFile{Data: []byte("app")}
	files["frontend/dist/assets/app.js"] = &fstest.MapFile{Data: []byte("script")}
	handler := embeddedFrontend(files)
	if handler == nil {
		t.Fatal("built frontend not loaded")
	}
	for _, tc := range []struct {
		method, path string
		code         int
		body         string
	}{
		{"GET", "/", 200, "app"}, {"GET", "/vm/example", 200, "app"}, {"GET", "/assets/app.js", 200, "script"},
		{"GET", "/assets/obsolete.js", 404, ""}, {"HEAD", "/", 200, ""}, {"POST", "/vm/example", http.StatusMethodNotAllowed, ""},
	} {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, r)
		if rr.Code != tc.code || tc.code == 200 && rr.Body.String() != tc.body || r.URL.Path != tc.path {
			t.Errorf("%s %s returned %d %q, path now %q", tc.method, tc.path, rr.Code, rr.Body.String(), r.URL.Path)
		}
	}
}
