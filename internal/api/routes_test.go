package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestAuthenticatedAPIRoutingWithEmbeddedUI(t *testing.T) {
	s := newRegressionServer(t)
	s.launches = newLaunchTracker()
	t.Cleanup(s.launches.shutdown)
	s.sessions = newSessionStore(time.Hour)
	t.Cleanup(s.sessions.Shutdown)
	token, err := s.sessions.Create()
	if err != nil {
		t.Fatal(err)
	}
	ui := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("app")) })
	handler := s.Handler(ui)
	for _, tc := range []struct {
		method, path string
		login        bool
		code         int
		match        string
	}{
		{"GET", "/", false, 200, "app"},
		{"GET", "/api/v1/overview", false, 401, "authentication required"},
		{"GET", "/api/v1/overview", true, 200, `"vms":[]`},
		{"GET", "/api/v1/missing", true, 404, ""},
		{"PUT", "/api/v1/overview", true, 405, ""},
	} {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		if tc.login {
			r.AddCookie(&http.Cookie{Name: "session", Value: token})
		}
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, r)
		if rr.Code != tc.code || !strings.Contains(rr.Body.String(), tc.match) {
			t.Errorf("%s %s returned %d %s", tc.method, tc.path, rr.Code, rr.Body.String())
		}
	}
}

func TestJSONBodiesRejectNullAndPreserveChunkedInput(t *testing.T) {
	type request struct {
		Purge bool `json:"purge"`
	}
	for _, tc := range []struct {
		body                      string
		required, optional, purge bool
	}{
		{"", false, true, false},
		{"null", false, false, false},
		{"{}", true, true, false},
		{`{"purge":true}`, true, true, true},
		{`{} {}`, false, false, false},
	} {
		for _, optional := range []bool{false, true} {
			r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.body))
			r.ContentLength = -1
			w := httptest.NewRecorder()
			var req request
			read, want := readJSON[request], tc.required
			if optional {
				read, want = readOptionalJSON[request], tc.optional
			}
			if ok := read(w, r, &req); ok != want || req.Purge != tc.purge || !ok && w.Code != http.StatusBadRequest {
				t.Errorf("body %q optional=%v: accepted=%v status=%d purge=%v", tc.body, optional, ok, w.Code, req.Purge)
			}
		}
	}
}

// Check the shipped examples against the real mux without executing them.
func TestPostmanCollectionMatchesRoutes(t *testing.T) {
	data, err := os.ReadFile("../../frontend/public/passgo-postman-collection.json")
	if err != nil {
		t.Fatal(err)
	}
	var collection struct {
		Item []struct {
			Item []struct {
				Name    string
				Request struct {
					Method string
					URL    json.RawMessage
					Body   struct{ Raw string }
				}
			}
		}
	}
	if err := json.Unmarshal(data, &collection); err != nil {
		t.Fatal(err)
	}
	mux := newRegressionServer(t).routes()
	replace := strings.NewReplacer("{{base_url}}", "", "{{vm_name}}", "demo", "{{run_id}}", "sample")
	count := 0
	for _, folder := range collection.Item {
		for _, item := range folder.Item {
			count++
			req := item.Request
			var url string
			if err := json.Unmarshal(req.URL, &url); err != nil {
				var structured struct{ Raw string }
				if err := json.Unmarshal(req.URL, &structured); err != nil {
					t.Fatal(err)
				}
				url = structured.Raw
			}
			r := httptest.NewRequest(req.Method, replace.Replace(url), nil)
			_, pattern := mux.Handler(r)
			if pattern == "" {
				t.Errorf("%s does not match a route: %s %s", item.Name, req.Method, req.URL)
			}
			if req.Body.Raw == "" {
				continue
			}
			raw := []byte(req.Body.Raw)
			if !json.Valid(raw) {
				t.Errorf("invalid JSON in %q", item.Name)
				continue
			}
			switch pattern {
			case "POST /api/v1/vms/{name}/exec":
				var cmd execRequest
				if json.Unmarshal(raw, &cmd) != nil || len(cmd.Command) == 0 {
					t.Errorf("%s requires a nonempty array of arguments", item.Name)
				}
			case "POST /api/v1/vms":
				var launch createVMRequest
				if err := json.Unmarshal(raw, &launch); err != nil {
					t.Fatal(err)
				}
				if launch.MemoryMB+launch.MemoryAlias == 0 || launch.DiskGB+launch.DiskAlias == 0 {
					t.Error("VM creation example lost its resource options")
				}
			case "POST /api/v1/ansible/run":
				var run ansibleRunRequest
				if json.Unmarshal(raw, &run) != nil || run.Playbook == "" || len(run.VMs)+len(run.Groups) == 0 {
					t.Error("playbook example is missing a target")
				}
			}
		}
	}
	if count == 0 {
		t.Error("collection contains no requests")
	}
}
