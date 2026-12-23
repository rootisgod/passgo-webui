package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rootisgod/passgo-web/internal/config"
	"github.com/rootisgod/passgo-web/pkg/multipass"
)

func TestChatRespectsTemplateProtection(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	s := newRegressionServer(t)
	s.cfg.VMTemplates["gold"] = true
	calls := 0
	s.mp = multipass.NewClientWithRunner(s.logger, func(...string) (string, error) { calls++; return "", errors.New("unexpected VM operation") })
	for _, name := range []string{"start_vm", "delete_vm", "suspend_vm", "recover_vm", "exec_command", "create_snapshot", "restore_snapshot", "delete_snapshot"} {
		t.Run(name, func(t *testing.T) {
			args := `{"name":"gold","vm":"gold","snapshot":"base","command":["true"]}`
			result, err := s.executeTool(name, args)
			if err != nil || !strings.Contains(result, "remove template tag") {
				t.Errorf("unprotected template: result %s err %v", result, err)
			}
		})
	}
	for _, handler := range []http.HandlerFunc{s.handleListFiles, s.handleDownloadFile, s.handleCloudInitStatus} {
		r := httptest.NewRequest("GET", "/?path=/tmp/file", nil)
		r.SetPathValue("name", "gold")
		rr := httptest.NewRecorder()
		handler(rr, r)
		if rr.Code != http.StatusConflict {
			t.Errorf("guest operation on a template returned %d", rr.Code)
		}
	}
	if calls != 0 {
		t.Fatalf("invoked %d guest operations on template", calls)
	}
}

func TestAgentReportsFailedToolsAsErrors(t *testing.T) {
	s := newRegressionServer(t)
	var err error
	s.eventLog, err = NewEventLog(filepath.Join(t.TempDir(), "events.jsonl"), s.logger)
	if err != nil {
		t.Fatal(err)
	}
	defer s.eventLog.Close()
	failure := "unable to start \"my-vm\"\nplease retry"
	s.mp = multipass.NewClientWithRunner(s.logger, func(...string) (string, error) { return "", errors.New(failure) })
	plan := &pendingChatPlan{calls: []toolCall{{Function: functionCall{Name: "start_vm", Arguments: `{"name":"my-vm"}`}}}}
	ch := make(chan sseEvent, 10)
	s.runAgentLoop(t.Context(), &config.LLMConfig{}, nil, plan, ch)
	found := false
	for event := range ch {
		if event.Type == "tool_done" {
			found = true
			var e errorResponse
			if !event.Failed || json.Unmarshal([]byte(event.Result), &e) != nil || e.Error != failure {
				t.Errorf("invalid tool error %q", event.Result)
			}
		}
	}
	if !found {
		t.Error("missing completion event")
	}
	events := s.eventLog.Query(QueryOpts{}).Events
	if len(events) != 1 || events[0].Result != "failed" || events[0].Resource != "my-vm" {
		t.Fatalf("incorrect audit event %+v", events)
	}
}

func TestAgentChecksWholeBatchBeforeExecuting(t *testing.T) {
	s := newRegressionServer(t)
	calls := 0
	s.mp = multipass.NewClientWithRunner(s.logger, func(...string) (string, error) { calls++; return "", nil })
	plan := &pendingChatPlan{}
	for range maxAgentIterations + 1 {
		plan.calls = append(plan.calls, toolCall{Function: functionCall{Name: "start_vm", Arguments: `{"name":"my-vm"}`}})
	}
	ch := make(chan sseEvent, 200)
	s.runAgentLoop(t.Context(), &config.LLMConfig{}, nil, plan, ch)
	var blocked bool
	for event := range ch {
		if event.Type == "error" {
			blocked = true
		}
	}
	if !blocked || calls != 0 {
		t.Fatalf("oversized batch executed %d tools", calls)
	}
}

func TestApprovalDescriptionsIdentifyTargets(t *testing.T) {
	for _, name := range []string{"delete_group", "delete_cloud_init_template", "delete_playbook"} {
		if !destructiveTools[name] || !strings.Contains(describeDestructiveAction(name, `{"name":"confidential.yml"}`), "confidential.yml") {
			t.Errorf("incomplete approval for %s", name)
		}
	}
	desc := describeBulkOperation([]toolCall{
		{Function: functionCall{Name: "create_snapshot", Arguments: `{"vm":"my-server","name":"safe"}`}},
		{Function: functionCall{Name: "exec_command", Arguments: `{"vm":"other","command":["echo","two words"]}`}},
		{Function: functionCall{Name: "rename_group", Arguments: `{"old_name":"before","new_name":"after"}`}},
	})
	for _, arg := range []string{"my-server", "safe", "other", "echo", "two words", "before", "after"} {
		if !strings.Contains(desc, arg) {
			t.Errorf("approval omits %q: %s", arg, desc)
		}
	}
}

func TestTrimMessagesPreservesToolPairs(t *testing.T) {
	history := []chatMessage{
		{Role: "system"}, {Role: "user", Content: "earlier"}, {Role: "assistant", ToolCalls: []toolCall{{ID: "a"}, {ID: "b"}}},
		{Role: "tool", ToolCallID: "a"}, {Role: "tool", ToolCallID: "b"}, {Role: "assistant", Content: "result"}, {Role: "user", Content: "latest"},
	}
	trimmed := trimMessages(history, 4)
	if len(trimmed) > 4 || trimmed[0].Role != "system" || trimmed[1].Role == "tool" || trimmed[len(trimmed)-1].Content != "latest" {
		t.Errorf("invalid history after trimming: %+v", trimmed)
	}
}
