package web

import (
	"context"
	"net/url"
	"strings"
	"testing"
)

// An admin's own request is approved at once; a member's still waits. A
// link from IMDb, TMDB or TVDB is taken as the name.
func TestAdminRequestsApproveThemselves(t *testing.T) {
	_, h, st := newPermServer(t)
	ctx := context.Background()
	addAccount(t, st, "kim", roleMember, "kim-password-1")
	owner := signIn(t, h, "10.9.3.1", "admin", "s3cret-owner")
	kim := signIn(t, h, "10.9.3.2", "kim", "kim-password-1")

	owner.form("/requests", url.Values{"kind": {"title"}, "title": {"Heat (1995)"}})
	owner.form("/requests", url.Values{"kind": {"other"}, "title": {"A reminder to myself"}})
	kim.form("/requests", url.Values{"kind": {"title"}, "title": {"https://thetvdb.com/series/the-west-wing"}, "detail": {"all of it"}})

	mine, _ := st.Requests(ctx, "admin", 10)
	if len(mine) != 2 {
		t.Fatalf("the owner's requests: %+v", mine)
	}
	for _, rq := range mine {
		if rq.Status != "approved" || rq.DecidedBy != autoBy {
			t.Errorf("the owner's %q wasn't approved automatically: %+v", rq.Title, rq)
		}
	}
	kims, _ := st.Requests(ctx, "kim", 10)
	if len(kims) != 1 || kims[0].Status != "waiting" {
		t.Fatalf("kim's request should wait: %+v", kims)
	}
	if kims[0].Title != "The West Wing" || !strings.Contains(kims[0].Detail, "all of it") || !strings.Contains(kims[0].Detail, "thetvdb.com/series/the-west-wing") {
		t.Errorf("the link wasn't read: %+v", kims[0])
	}
}
