package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/rootisgod/passgo-web/internal/config"
	"github.com/rootisgod/passgo-web/pkg/multipass"
)

func TestBulkConfirmationResumesExactPlanOnce(t *testing.T) {
	s := newRegressionServer(t)
	calls := []toolCall{{ID: "one", Type: "function", Function: functionCall{Name: "delete_vm", Arguments: `{"name":"alpha"}`}}, {ID: "two", Type: "function", Function: functionCall{Name: "delete_vm", Arguments: `{"name":"beta"}`}}}
	var modelCalls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		modelCalls.Add(1)
		json.NewEncoder(w).Encode(llmChatResponse{Choices: []llmChoice{{Message: chatMessage{Role: "assistant", ToolCalls: calls}}}})
	}))
	defer provider.Close()
	cfg := &config.LLMConfig{BaseURL: provider.URL, Model: "fake"}
	var deleted []string
	s.mp = multipass.NewClientWithRunner(s.logger, func(args ...string) (string, error) {
		if args[0] == "delete" {
			deleted = append(deleted, args[1])
		}
		return `{"info":{}}`, nil
	})
	ctx := context.WithValue(context.Background(), authIdentityKey{}, "session-a")
	ch := make(chan sseEvent, 64)
	s.runAgentLoop(ctx, cfg, []chatMessage{{Role: "user", Content: "delete two VMs"}}, nil, ch)
	id := ""
	for event := range ch {
		if event.Type == "confirm_required" {
			if id != "" {
				t.Fatal("multiple confirmation prompts")
			}
			id = event.ConfirmID
		}
	}
	if id == "" || len(deleted) != 0 {
		t.Fatal("plan was not held for approval")
	}
	if _, err := s.confirmations.take("session-b", id); err == nil {
		t.Fatal("another session consumed approval")
	}
	plan, err := s.confirmations.take("session-a", id)
	if err != nil {
		t.Fatal(err)
	}
	ch = make(chan sseEvent, 64)
	s.runAgentLoop(ctx, cfg, nil, plan, ch)
	for event := range ch {
		if event.Type == "confirm_required" {
			t.Fatal("approved plan asked again")
		}
	}
	if len(deleted) != 2 || deleted[0] != "alpha" || deleted[1] != "beta" {
		t.Fatalf("wrong execution: %v", deleted)
	}
	if modelCalls.Load() != 1 {
		t.Fatal("confirmation regenerated the plan")
	}
	if _, err := s.confirmations.take("session-a", id); err == nil {
		t.Fatal("approval replay accepted")
	}
}

func TestReadOnlyModeBlocksPreviouslyApprovedPlan(t *testing.T) {
	s := newRegressionServer(t)
	plan := &pendingChatPlan{calls: []toolCall{{Function: functionCall{Name: "delete_vm", Arguments: `{"name":"alpha"}`}}}}
	s.mp = multipass.NewClientWithRunner(s.logger, func(args ...string) (string, error) {
		if args[0] == "delete" {
			t.Fatal("read-only mode allowed deletion")
		}
		return `{"info":{}}`, nil
	})
	ch := make(chan sseEvent, 64)
	s.runAgentLoop(context.Background(), &config.LLMConfig{ReadOnly: true}, nil, plan, ch)
}

func TestFinalAnswerRequiresOnlyOneCompletion(t *testing.T) {
	s := newRegressionServer(t)
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		json.NewEncoder(w).Encode(llmChatResponse{Choices: []llmChoice{{Message: chatMessage{Role: "assistant", Content: "answer"}}}})
	}))
	defer provider.Close()
	ch := make(chan sseEvent, 64)
	s.runAgentLoop(context.Background(), &config.LLMConfig{BaseURL: provider.URL, Model: "fake"}, nil, nil, ch)
	if calls.Load() != 1 {
		t.Fatalf("completion calls=%d", calls.Load())
	}
}
