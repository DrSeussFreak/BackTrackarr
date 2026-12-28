package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// The notification center and requests as JSON, for the apps and for
// Frontarr. Frontarr calls with the owner's key and says, in a header, which
// Plex person it is asking for; that person's own permissions then decide
// everything, exactly as if they had signed in here.

func (s *Server) routesCenterAPI(admin *routeMux) {
	admin.HandleFunc("GET /api/notices/center", s.apiNoticeCenter)
	admin.HandleFunc("GET /api/notices/{id}", s.apiNoticeOne)
	admin.HandleFunc("POST /api/notices/{id}", s.apiNoticeDo)
	admin.HandleFunc("POST /api/requests/{id}/{do}", s.apiRequestDo)
}

// frontarrPersonHeader names the Plex person Frontarr asks for. "owner" is
// Frontarr's owner, who is this app's owner too.
const frontarrPersonHeader = "X-Frontarr-Person"

// unlinkedPerson matches no account: a Plex person nobody here is linked to
// may do nothing.
const unlinkedPerson = "\x00unlinked"

// actAs is who a request with a key is for. Only the owner's key may ask for
// someone else, and only ever as someone with fewer rights: the person whose
// Plex name it gives, or nobody.
func (s *Server) actAs(r *http.Request, user string) string {
	who := strings.TrimSpace(r.Header.Get(frontarrPersonHeader))
	if who == "" || !s.isOwner(r.Context(), user) {
		return user
	}
	if who == "owner" {
		return user
	}
	if a := s.accountForPlex(r.Context(), who); a != "" {
		return a
	}
	return unlinkedPerson
}

// accountForPlex is the account whose plays are this Plex person's, or "".
func (s *Server) accountForPlex(ctx context.Context, plex string) string {
	as, err := s.st.Accounts(ctx)
	if err != nil {
		return ""
	}
	for _, a := range as {
		if !a.Disabled && a.PlexUser != "" && strings.EqualFold(a.PlexUser, plex) {
			return a.Name
		}
	}
	return ""
}

// centerNotice is one notice with its kind's state, as the center shows it.
type centerNotice struct {
	ID          int64       `json:"id"`
	At          int64       `json:"at"`
	Title       string      `json:"title"`
	From        string      `json:"from"`
	Description string      `json:"description,omitempty"`
	Fields      [][2]string `json:"fields,omitempty"`
	Link        string      `json:"link,omitempty"`
	Status      string      `json:"status"`
	Why         string      `json:"why,omitempty"`
	Dismissed   bool        `json:"dismissed"`
	Critical    bool        `json:"critical,omitempty"` // shown even though its kind may be muted
	New         bool        `json:"new"`
	Kind        *centerKind `json:"kind,omitempty"`
}

type centerKind struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	App    string `json:"app"`
	State  string `json:"state"` // on, silent, paused or muted
	Until  int64  `json:"until,omitempty"`
	AppOff bool   `json:"app_off,omitempty"`
	Also   string `json:"also,omitempty"` // the paired kind changed with this one: "Health restored"
}

func (s *Server) centerNoticeFor(ctx context.Context, row noticeRow) centerNotice {
	l := row.NoticeLog
	n := centerNotice{ID: l.ID, At: l.At, Title: l.Title, From: l.From, Description: l.Description, Fields: l.Fields, Link: l.Link,
		Status: l.Status, Why: l.Why, Dismissed: l.Dismissed, Critical: l.Critical, New: row.New}
	if row.Has {
		k := row.Kind
		n.From = k.App
		n.Kind = &centerKind{Key: k.Key, Label: k.Label, App: k.App, State: k.State(), AppOff: k.AppOff, Also: k.PartnerLabel}
		if k.Paused {
			n.Kind.Until = k.Until
		}
	}
	return n
}

// apiNoticeCenter is the center's list: show is "" (to do), "dismissed" or
// "all". seen=1 marks everything listed as seen, as opening the page does.
func (s *Server) apiNoticeCenter(w http.ResponseWriter, r *http.Request) {
	ctx, q := s.eng.NoticeLook(r.Context()), r.URL.Query()
	user := permsOf(r).user
	seen := s.noticeSeen(ctx, user)
	show := q.Get("show")
	out := struct {
		Items     []centerNotice `json:"items"`
		Unread    int            `json:"unread"`
		Newest    int64          `json:"newest"`
		Dismissed int            `json:"dismissed"`
		Pauses    []M            `json:"pauses"`
	}{Items: []centerNotice{}, Unread: s.unreadNotices(ctx, permsOf(r))}
	for _, p := range pauseChoices {
		out.Pauses = append(out.Pauses, M{"value": "pause:" + p.Value, "label": p.Label})
	}
	for _, l := range s.noticesFor(ctx, permsOf(r)) {
		out.Newest = max(out.Newest, l.ID)
		if l.Dismissed {
			out.Dismissed++
		}
		if (show == "" && l.Dismissed) || (show == "dismissed" && !l.Dismissed) || len(out.Items) >= 200 {
			continue
		}
		out.Items = append(out.Items, s.centerNoticeFor(ctx, s.noticeRowFor(ctx, l, seen)))
	}
	if q.Get("seen") == "1" && out.Newest > seen && user != "" {
		_ = s.st.SetKV(ctx, noticeSeenKey(user), strconv.FormatInt(out.Newest, 10))
		out.Unread = 0
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, out)
}

func (s *Server) apiNoticeOne(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	l, ok := s.noticeFor(ctx, permsOf(r), id)
	if !ok {
		jsonError(w, http.StatusNotFound, "That notice is too old: only the latest 400 are kept.")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, s.centerNoticeFor(ctx, s.noticeRowFor(ctx, l, s.noticeSeen(ctx, permsOf(r).user))))
}

// apiNoticeDo is what the notice page's buttons do: dismiss, undo (bring it
// back), and for its kind on, silent, pause:1h|8h|1d|1w|forever or mute.
func (s *Server) apiNoticeDo(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in struct {
		Do string `json:"do"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in) != nil {
		jsonError(w, http.StatusBadRequest, "Say what to do with it.")
		return
	}
	l, ok := s.noticeFor(ctx, permsOf(r), id)
	if !ok {
		jsonError(w, http.StatusNotFound, "That notice is gone already.")
		return
	}
	msg := ""
	switch in.Do {
	case "dismiss":
		s.eng.DismissNotices(ctx, true, 0, id)
		msg = "Dismissed."
	case "undo":
		s.eng.DismissNotices(ctx, false, 0, id)
		msg = "It's back in the notification center."
	default:
		if l.Mute == "" {
			jsonError(w, http.StatusBadRequest, "This notice has no kind to change.")
			return
		}
		var err error
		if msg, err = s.setKind(ctx, l.Mute, in.Do); errors.Is(err, errKindChoice) {
			jsonError(w, http.StatusBadRequest, msg)
			return
		} else if err != nil {
			jsonError(w, http.StatusInternalServerError, "Not changed: "+err.Error())
			return
		}
	}
	l, _ = s.noticeFor(ctx, permsOf(r), id)
	writeJSON(w, M{"ok": true, "message": msg, "notice": s.centerNoticeFor(ctx, s.noticeRowFor(ctx, l, s.noticeSeen(ctx, permsOf(r).user)))})
}

// apiRequestDo approves, turns down or takes back a request. Approving and
// turning down need "requests.manage"; taking back is only for your own.
func (s *Server) apiRequestDo(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in struct {
		Answer string `json:"answer"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&in)
	var msg string
	var err error
	switch r.PathValue("do") {
	case "approve", "deny":
		if !permsOf(r).can("requests.manage") {
			jsonError(w, http.StatusForbidden, "Only someone who answers requests can do that.")
			return
		}
		status := map[string]string{"approve": "approved", "deny": "denied"}[r.PathValue("do")]
		msg, err = s.decideRequest(r, id, status, in.Answer)
	case "cancel":
		err, msg = s.st.CancelRequest(r.Context(), id, me(r)), "Request taken back."
	default:
		jsonError(w, http.StatusNotFound, "approve, deny or cancel")
		return
	}
	if errors.Is(err, errRequestGone) {
		jsonError(w, http.StatusConflict, msg)
		return
	}
	if err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, M{"ok": true, "message": msg})
}

// apiRequestRow is a request with the words to show for it.
type apiRequestRow struct {
	store.Request
	KindLabel string `json:"kind_label"`
	PermLabel string `json:"perm_label,omitempty"`
	Who       string `json:"who"`
	Mine      bool   `json:"mine"`
}
