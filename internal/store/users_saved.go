package store

import (
	"context"
	"encoding/json"
	"time"
)

const usersKey = "user_counts"

// savedUser is one person's count as it is saved. NameCount's own JSON is for
// the apps, and may leave something out.
type savedUser struct {
	Name  string `json:"n"`
	Count int64  `json:"c"`
	Last  int64  `json:"l"`
}

// saveUsers keeps how many plays each person has for after a restart.
// Counting them reads every play, which took over three seconds on a real
// server, and Home waited for it. Only done when counting was slow.
func (s *Store) saveUsers(ctx context.Context, users []NameCount) {
	out := make([]savedUser, len(users))
	for i, u := range users {
		out[i] = savedUser{u.Name, u.Count, u.Last}
	}
	b, err := json.Marshal(out)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second) // nobody waits long for it
	defer cancel()
	_ = s.SetKV(ctx, usersKey, string(b))
}

// usersSaved starts Users off with the counts of before the restart. They
// count as out of date, so new ones are worked out behind the first answer.
func (s *Store) usersSaved(ctx context.Context) {
	v, err := s.GetKV(context.WithoutCancel(ctx), usersKey)
	if err != nil || v == "" {
		return
	}
	var saved []savedUser
	if json.Unmarshal([]byte(v), &saved) != nil || len(saved) == 0 {
		return
	}
	users := make([]NameCount, len(saved))
	for i, u := range saved {
		users[i] = NameCount{Name: u.Name, Count: u.Count, Last: u.Last}
	}
	c := &s.usersC
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.ok {
		c.val, c.ok, c.gen, c.took = users, true, -1, slowAnswer+1
	}
}

// forgetUsers drops the saved counts, and has the next page count afresh.
func (s *Store) forgetUsers(ctx context.Context) {
	_ = s.SetKV(context.WithoutCancel(ctx), usersKey, "")
	s.usersC.mu.Lock()
	s.usersC.ok = false
	s.usersC.mu.Unlock()
}
