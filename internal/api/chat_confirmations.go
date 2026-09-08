package api

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"slices"
	"sync"
	"time"
)

type authIdentityKey struct{}
type pendingChatPlan struct {
	owner   string
	calls   []toolCall
	expires time.Time
}
type chatConfirmations struct {
	mu    sync.Mutex
	plans map[string]pendingChatPlan
}

// put records exact arguments behind an opaque, short-lived, one-use token.
func (c *chatConfirmations) put(owner string, calls []toolCall) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	if c.plans == nil {
		c.plans = make(map[string]pendingChatPlan)
	}
	for id, p := range c.plans {
		if !now.Before(p.expires) {
			delete(c.plans, id)
		}
	}
	if len(c.plans) >= 64 {
		return "", fmt.Errorf("too many pending confirmations; retry after five minutes")
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	id := hex.EncodeToString(raw[:])
	c.plans[id] = pendingChatPlan{owner: owner, calls: slices.Clone(calls), expires: now.Add(5 * time.Minute)}
	return id, nil
}

func (c *chatConfirmations) take(owner, id string) (*pendingChatPlan, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	plan, ok := c.plans[id]
	if !ok || plan.owner != owner {
		return nil, fmt.Errorf("confirmation not found for this session")
	}
	delete(c.plans, id)
	if !time.Now().Before(plan.expires) {
		return nil, fmt.Errorf("confirmation expired; request a new plan")
	}
	return &plan, nil
}
