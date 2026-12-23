package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rootisgod/passgo-web/pkg/multipass"
)

func TestTemplateEditorReopensDraftsAndHonorsSource(t *testing.T) {
	s := newRegressionServer(t)
	const name = "draft-72x.YAML"
	const content = "# work in progress"
	if err := multipass.WriteCloudInitTemplate(s.cfg.CloudInitDir, name, content); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		query string
		found bool
	}{{"/", false}, {"/?managed=true", true}} {
		w := httptest.NewRecorder()
		s.handleListCloudInitTemplates(w, httptest.NewRequest(http.MethodGet, tc.query, nil))
		if w.Code != http.StatusOK || strings.Contains(w.Body.String(), name) != tc.found {
			t.Fatalf("list %s: %d %s", tc.query, w.Code, w.Body.String())
		}
	}
	for _, tc := range []struct {
		source string
		status int
	}{{"", 200}, {"custom", 200}, {"builtin", 404}, {"unknown", 400}} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/?source="+tc.source, nil)
		r.SetPathValue("name", name)
		s.handleGetCloudInitTemplate(w, r)
		if w.Code != tc.status {
			t.Fatalf("source %q: %d %s", tc.source, w.Code, w.Body.String())
		}
		var doc cloudInitTemplateResponse
		if tc.status == 200 && (json.Unmarshal(w.Body.Bytes(), &doc) != nil || doc.Content != content || doc.BuiltIn) {
			t.Fatalf("wrong draft response: %s", w.Body.String())
		}
	}
}

func TestManagedYAMLCreateAndUpdate(t *testing.T) {
	s := newRegressionServer(t)
	s.sessions = newSessionStore(time.Hour)
	t.Cleanup(s.sessions.Shutdown)
	token, err := s.sessions.Create()
	if err != nil {
		t.Fatal(err)
	}
	handler := s.Handler(nil)
	request := func(method, path, body string) int {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.AddCookie(&http.Cookie{Name: "session", Value: token})
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w.Code
	}
	for _, base := range []string{"/api/v1/ansible/playbooks", "/api/v1/cloud-init/templates"} {
		t.Run(base, func(t *testing.T) {
			const body = `{"name":"common.yml","content":"#cloud-config\npackages: []"}`
			if status := request("POST", base, `{"name":"bad.txt","content":"example"}`); status != 400 {
				t.Errorf("invalid filename: status %d", status)
			}
			if status := request("PUT", base+"/common.yml", body); status != 404 {
				t.Fatalf("updated missing file: status %d", status)
			}
			start := make(chan struct{})
			var wg sync.WaitGroup
			statuses := make(chan int, 16)
			for i := range cap(statuses) {
				wg.Go(func() {
					<-start
					content := fmt.Sprintf(`{"name":"common.yml","content":"#cloud-config\n# %d"}`, i)
					statuses <- request("POST", base, content)
				})
			}
			close(start)
			wg.Wait()
			close(statuses)
			count := 0
			for status := range statuses {
				if status == 201 {
					count++
				} else if status != 409 {
					t.Errorf("unexpected status %d", status)
				}
			}
			if count != 1 {
				t.Errorf("simultaneous creates reported %d successes", count)
			}
			if status := request("PUT", base+"/common.yml", body); status != 200 {
				t.Errorf("update returned %d", status)
			}
			if status := request("DELETE", base+"/common.yml", ""); status != 200 {
				t.Errorf("delete returned %d", status)
			}
			if status := request("DELETE", base+"/common.yml", ""); status != 404 {
				t.Errorf("duplicate delete returned %d", status)
			}
		})
	}
}
