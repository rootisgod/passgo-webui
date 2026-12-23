package api

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rootisgod/passgo-web/pkg/multipass"
)

func TestDownloadResponseReflectsTransferResult(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	for _, tc := range []struct {
		name, data string
		err        error
		status     int
	}{
		{"binary", "\x00hello\n", nil, 200}, {"empty", "", nil, 200}, {"failed", "", errors.New("missing file"), 500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newRegressionServer(t)
			s.mp = multipass.NewClientWithRunner(s.logger, func(args ...string) (string, error) { return tc.data, tc.err })
			rr := httptest.NewRecorder()
			r := httptest.NewRequest("GET", "/?path=/tmp/my%20file", nil)
			r.SetPathValue("name", "vm")
			s.handleDownloadFile(rr, r)
			if rr.Code != tc.status {
				t.Fatalf("status=%d, want %d", rr.Code, tc.status)
			}
			if tc.err != nil {
				if rr.Header().Get("Content-Disposition") != "" || !strings.Contains(rr.Body.String(), tc.err.Error()) {
					t.Error("failure sent as attachment")
				}
			} else if rr.Body.String() != tc.data || rr.Header().Get("Content-Disposition") == "" {
				t.Error("unexpected download")
			}
		})
	}
}

func TestPartialDownloadClosesConnection(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	s := newRegressionServer(t)
	s.mp = multipass.NewClientWithRunner(s.logger, func(...string) (string, error) { return strings.Repeat("x", 16<<10), errors.New("connection lost") })
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.SetPathValue("name", "vm")
		s.handleDownloadFile(w, r)
	}))
	defer server.Close()
	res, err := server.Client().Get(server.URL + "/?path=/tmp/file")
	if err != nil {
		return
	} // Server aborted before the client received headers.
	defer res.Body.Close()
	if _, err = io.ReadAll(res.Body); err == nil && res.StatusCode == http.StatusOK {
		t.Fatal("partial file looked like a successful download")
	}
}

func TestGuestListingPreservesNamesAndEmptyDirectories(t *testing.T) {
	for _, tc := range []struct {
		output string
		status int
		want   string
	}{
		{"", 200, "[]"},
		{"-rw-------\x0018\x002026-08-01 11:17\x00two  spaces.txt\x00", 200, "two  spaces.txt"},
		{"lrwxrwxrwx\x002\x002026-08-01 11:17\x00shortcut\x00", 200, "shortcut"},
		{"drwxr-xr-x\x004096\x002026-08-01 11:17\x00.test\x00", 200, `"isDir":true`},
		{"incomplete\x00", 500, "incomplete"},
	} {
		s := newRegressionServer(t)
		s.mp = multipass.NewClientWithRunner(s.logger, func(...string) (string, error) { return tc.output, nil })
		rr := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/", nil)
		r.SetPathValue("name", "vm")
		s.handleListFiles(rr, r)
		if rr.Code != tc.status || !strings.Contains(rr.Body.String(), tc.want) {
			t.Errorf("listing %q: status %d body %s", tc.output, rr.Code, rr.Body.String())
		}
	}
}
