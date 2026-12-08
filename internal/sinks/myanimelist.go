package sinks

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// ---------- MyAnimeList (https://myanimelist.net/apiconfig/references/api/v2) ----------

// MAL moves your MyAnimeList progress forward as you watch, the same way as
// AniList (titles are matched through AniList's search, which gives the
// MyAnimeList id). Sign-in is MyAnimeList's OAuth with PKCE: Connect on
// Sync opens MyAnimeList, which sends the browser back to
// /sync/myanimelist/callback on this app's public address.
type MAL struct {
	ClientID, Secret string
	APIURL, AuthURL  string // https://api.myanimelist.net, https://myanimelist.net
	AppURL           string // this app's public address
	st               *store.Store

	mu      sync.Mutex
	pending map[string]string // state to PKCE verifier
}

func (s *MAL) Name() string     { return "myanimelist" }
func (s *MAL) Label() string    { return "MyAnimeList" }
func (s *MAL) Kind() string     { return "myanimelist" }
func (s *MAL) Configured() bool { return s.ClientID != "" }

func (s *MAL) Ready(ctx context.Context) bool {
	if !s.Configured() {
		return false
	}
	tok, err := s.st.GetToken(ctx, s.Name())
	return err == nil && tok != nil
}

// Problem explains settings that can't work.
func (s *MAL) Problem() string {
	if s.AppURL == "" {
		return "Set the public address in Settings first: MyAnimeList sends you back to it after you approve."
	}
	return ""
}

func (s *MAL) CanSend(m model.Media) bool { return animeCanSend(m) }

// RemovesWholeItem is true: MyAnimeList keeps progress, not dated plays.
func (s *MAL) RemovesWholeItem() bool { return true }

// RedirectURL is the address to register in the MyAnimeList app.
func (s *MAL) RedirectURL() string { return s.AppURL + "/sync/myanimelist/callback" }

func randomToken(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// StartAuth makes the MyAnimeList approval link. There is no code to type:
// approving sends the browser back here, which finishes the sign-in.
func (s *MAL) StartAuth(ctx context.Context) (*DeviceCode, error) {
	if p := s.Problem(); p != "" {
		return nil, errors.New(p)
	}
	verifier := randomToken(64) // 86 characters; MyAnimeList allows 43 to 128
	state := randomToken(16)
	s.mu.Lock()
	if s.pending == nil {
		s.pending = map[string]string{}
	}
	s.pending[state] = verifier
	s.mu.Unlock()
	q := url.Values{"response_type": {"code"}, "client_id": {s.ClientID}, "state": {state},
		"redirect_uri": {s.RedirectURL()}, "code_challenge": {verifier}, "code_challenge_method": {"plain"}}
	return &DeviceCode{DeviceCode: state, UserCode: "no code: approve and you'll come back here",
		VerificationURL: s.AuthURL + "/v1/oauth2/authorize?" + q.Encode(), ExpiresIn: 600, Interval: 3}, nil
}

// PollAuth reports whether the callback has stored a token.
func (s *MAL) PollAuth(ctx context.Context, dc *DeviceCode) (bool, error) {
	return s.Ready(ctx), nil
}

func (s *MAL) Disconnect(ctx context.Context) error { return s.st.DeleteToken(ctx, s.Name()) }

type malTokenReply struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
}

func (s *MAL) token(ctx context.Context, form url.Values) error {
	form.Set("client_id", s.ClientID)
	if s.Secret != "" {
		form.Set("client_secret", s.Secret)
	}
	req, err := http.NewRequestWithContext(ctx, "POST", s.AuthURL+"/v1/oauth2/token", strings.NewReader(form.Encode()))
	if err != nil {
		return Permanent(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", UserAgent)
	res, err := send(req)
	if err != nil {
		if res != nil && (res.Status == 400 || res.Status == 401) {
			return Permanent(fmt.Errorf("MyAnimeList refused the sign-in (HTTP %d): connect again on Sync", res.Status))
		}
		return withoutURL(err)
	}
	var tr malTokenReply
	if err := json.Unmarshal(res.Body, &tr); err != nil || tr.AccessToken == "" {
		return errors.New("MyAnimeList sent no token")
	}
	exp := time.Time{}
	if tr.ExpiresIn > 0 {
		exp = time.Now().Add(time.Duration(tr.ExpiresIn) * time.Second)
	}
	return s.st.SetToken(ctx, s.Name(), store.Token{Access: tr.AccessToken, Refresh: tr.RefreshToken, ExpiresAt: exp})
}

// FinishAuth trades the code from the callback for a token.
func (s *MAL) FinishAuth(ctx context.Context, state, code string) error {
	s.mu.Lock()
	verifier, ok := s.pending[state]
	delete(s.pending, state)
	s.mu.Unlock()
	if !ok || code == "" {
		return errors.New("that MyAnimeList approval doesn't match one started here: press Connect again")
	}
	return s.token(ctx, url.Values{"grant_type": {"authorization_code"}, "code": {code},
		"redirect_uri": {s.RedirectURL()}, "code_verifier": {verifier}})
}

// headers returns the bearer header, refreshing a token about to expire.
func (s *MAL) headers(ctx context.Context) (map[string]string, error) {
	tok, err := s.st.GetToken(ctx, s.Name())
	if err != nil {
		return nil, err
	}
	if tok == nil {
		return nil, errors.New("MyAnimeList is not connected")
	}
	if !tok.ExpiresAt.IsZero() && time.Until(tok.ExpiresAt) < 10*time.Minute && tok.Refresh != "" {
		if err := s.token(ctx, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tok.Refresh}}); err != nil {
			return nil, err
		}
		if tok, err = s.st.GetToken(ctx, s.Name()); err != nil || tok == nil {
			return nil, errors.New("MyAnimeList is not connected")
		}
	}
	return map[string]string{"Authorization": "Bearer " + tok.Access}, nil
}

type malStatus struct {
	Status      string `json:"status"`
	Episodes    int    `json:"num_episodes_watched"`
	IsRewatched bool   `json:"is_rewatching"`
}

// listStatus reads your list entry for this anime, or nil.
func (s *MAL) listStatus(ctx context.Context, h map[string]string, id int) (*malStatus, error) {
	var res struct {
		MyListStatus *malStatus `json:"my_list_status"`
	}
	err := doJSON(ctx, "GET", s.APIURL+"/v2/anime/"+strconv.Itoa(id)+"?fields=my_list_status,num_episodes", h, nil, &res)
	if StatusOf(err) == 404 {
		return nil, nil
	}
	return res.MyListStatus, err
}

// patch updates your list entry (form fields, as MyAnimeList wants them).
func (s *MAL) patch(ctx context.Context, h map[string]string, id int, form url.Values) error {
	req, err := http.NewRequestWithContext(ctx, "PATCH", s.APIURL+"/v2/anime/"+strconv.Itoa(id)+"/my_list_status", strings.NewReader(form.Encode()))
	if err != nil {
		return Permanent(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", UserAgent)
	for k, v := range h {
		req.Header.Set(k, v)
	}
	_, err = send(req)
	return err
}

func (s *MAL) apply(ctx context.Context, h map[string]string, p animePlay) error {
	if p.match.MAL == 0 {
		return nil // AniList knows it, MyAnimeList doesn't
	}
	cur, err := s.listStatus(ctx, h, p.match.MAL)
	if err != nil {
		return err
	}
	if cur != nil && (cur.Status == "completed" || cur.Episodes >= p.ep) {
		return nil
	}
	form := url.Values{"num_watched_episodes": {strconv.Itoa(p.ep)}, "status": {"watching"}}
	if p.finished() {
		form.Set("status", "completed")
	}
	return s.patch(ctx, h, p.match.MAL, form)
}

func (s *MAL) Send(ctx context.Context, ev model.Event) error {
	switch ev.Action {
	case model.ActWatched:
		return s.SendHistory(ctx, []model.Event{ev})
	case model.ActRate:
		if ev.Media.Kind != model.Movie || ev.Rating < 1 {
			return nil
		}
		hit, err := matchAnime(ctx, s.st, aniListAPI, ev.Media)
		if err != nil || hit == nil || hit.MAL == 0 {
			return err
		}
		h, err := s.headers(ctx)
		if err != nil {
			return err
		}
		score := int(math.Round(math.Min(ev.Rating, 10)))
		return s.patch(ctx, h, hit.MAL, url.Values{"score": {strconv.Itoa(score)}})
	}
	return nil
}

func (s *MAL) SendHistory(ctx context.Context, evs []model.Event) error {
	plays, err := animeBatch(ctx, s.st, aniListAPI, evs)
	if err != nil || len(plays) == 0 {
		return err
	}
	h, err := s.headers(ctx)
	if err != nil {
		return err
	}
	for _, p := range plays {
		if err := s.apply(ctx, h, p); err != nil {
			return err
		}
	}
	return nil
}

// RemoveHistory works like AniList's: progress goes back one only when the
// removed episode is the last one counted, and a movie's entry is deleted.
func (s *MAL) RemoveHistory(ctx context.Context, evs []model.Event) error {
	var h map[string]string
	for _, ev := range evs {
		if !animeCanSend(ev.Media) {
			continue
		}
		hit, err := matchAnime(ctx, s.st, aniListAPI, ev.Media)
		if err != nil {
			return err
		}
		if hit == nil || hit.MAL == 0 {
			continue
		}
		if h == nil {
			if h, err = s.headers(ctx); err != nil {
				return err
			}
		}
		cur, err := s.listStatus(ctx, h, hit.MAL)
		if err != nil {
			return err
		}
		ep := animeEpisode(ev.Media)
		if cur == nil || cur.Episodes != ep && ev.Media.Kind != model.Movie {
			continue
		}
		if ev.Media.Kind == model.Movie || ep <= 1 {
			err := doJSON(ctx, "DELETE", s.APIURL+"/v2/anime/"+strconv.Itoa(hit.MAL)+"/my_list_status", h, nil, nil)
			if err != nil && StatusOf(err) != 404 { // 404: not on the list
				return err
			}
			continue
		}
		if err := s.patch(ctx, h, hit.MAL, url.Values{"num_watched_episodes": {strconv.Itoa(ep - 1)}, "status": {"watching"}}); err != nil {
			return err
		}
	}
	return nil
}
