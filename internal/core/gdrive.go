package core

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// Backups go to the owner's Google Drive only after they're encrypted here, so
// Google never holds a key. The drive.file scope lets this app see only files
// it created, and old backups go to Drive's trash rather than being erased.

const (
	driveScope     = "https://www.googleapis.com/auth/drive.file"
	driveTokenKey  = "gdrive|token"
	driveFolderKey = "gdrive|folder"
	// The GDRIVE_FOLDER path the cached folder was found for.
	driveFolderPathKey = "gdrive|folderpath"
	driveStatusKey     = "gdrive|status"
	driveChunk         = 4 << 20 // a multiple of 256 KiB, as Google requires
	driveMark          = "backtrackarr"
)

// Replaced in tests.
var (
	googleOAuth  = "https://oauth2.googleapis.com"
	driveAPI     = "https://www.googleapis.com/drive/v3"
	driveUpload  = "https://www.googleapis.com/upload/drive/v3"
	driveBackoff = 2 * time.Second
)

type driveToken struct {
	Access  string `json:"access"`
	Refresh string `json:"refresh"`
	Expires int64  `json:"expires"`
}

// DriveAuth is a sign-in waiting for the owner.
type DriveAuth struct {
	UserCode string
	URL      string
	Err      string
}

// DriveStatus is the last upload.
type DriveStatus struct {
	At   int64  `json:"at"`
	File string `json:"file"`
	Err  string `json:"err,omitempty"`
}

type driveState struct {
	mu   sync.Mutex
	auth *DriveAuth
}

// DriveConfigured reports whether a Google client has been entered.
func (e *Engine) DriveConfigured() bool {
	return e.cfg.DriveClientID != "" && e.cfg.DriveClientSecret != ""
}

// DriveConnected reports whether Drive is signed in.
func (e *Engine) DriveConnected(ctx context.Context) bool {
	v, _ := e.st.GetKV(ctx, driveTokenKey)
	return v != ""
}

// DrivePending returns the sign-in in progress, if any.
func (e *Engine) DrivePending() *DriveAuth {
	e.drive.mu.Lock()
	defer e.drive.mu.Unlock()
	if e.drive.auth == nil {
		return nil
	}
	a := *e.drive.auth
	return &a
}

// DriveLastUpload returns the most recent upload's result.
func (e *Engine) DriveLastUpload(ctx context.Context) DriveStatus {
	var s DriveStatus
	if v, _ := e.st.GetKV(ctx, driveStatusKey); v != "" {
		_ = json.Unmarshal([]byte(v), &s)
	}
	return s
}

func oauthPost(ctx context.Context, path string, form url.Values, out any) (int, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, googleOAuth+path, strings.NewReader(form.Encode()))
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, "", errors.New("couldn't reach Google")
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(b, &e)
		return resp.StatusCode, e.Error, nil
	}
	return resp.StatusCode, "", json.Unmarshal(b, out)
}

// DriveConnect starts Google's device sign-in. Backups are never sent
// unencrypted, so this needs encryption to be on.
func (e *Engine) DriveConnect(ctx context.Context) (*DriveAuth, error) {
	if !e.st.Encrypted() {
		return nil, errors.New("turn on encryption first, so nothing readable reaches Google")
	}
	if !e.DriveConfigured() {
		return nil, errors.New("enter the Google client ID and secret in Settings first")
	}
	var dc struct {
		DeviceCode string `json:"device_code"`
		UserCode   string `json:"user_code"`
		URL        string `json:"verification_url"`
		ExpiresIn  int    `json:"expires_in"`
		Interval   int    `json:"interval"`
	}
	status, code, err := oauthPost(ctx, "/device/code", url.Values{"client_id": {e.cfg.DriveClientID}, "scope": {driveScope}}, &dc)
	if err != nil {
		return nil, err
	}
	if status >= 300 {
		return nil, fmt.Errorf("Google refused the sign-in (%s); check the client is the \"TVs and Limited Input\" type", code)
	}
	a := &DriveAuth{UserCode: dc.UserCode, URL: dc.URL}
	e.drive.mu.Lock()
	e.drive.auth = a
	e.drive.mu.Unlock()
	go e.drivePoll(e.ctx, dc.DeviceCode, max(dc.Interval, 1), time.Duration(max(dc.ExpiresIn, 60))*time.Second)
	cp := *a
	return &cp, nil
}

func (e *Engine) driveAuthDone(msg string) {
	e.drive.mu.Lock()
	defer e.drive.mu.Unlock()
	if msg == "" {
		e.drive.auth = nil
	} else if e.drive.auth != nil {
		e.drive.auth.Err = msg
	}
}

func (e *Engine) drivePoll(ctx context.Context, device string, interval int, life time.Duration) {
	deadline := time.Now().Add(life)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Duration(interval) * time.Second):
		}
		var tk struct {
			Access    string `json:"access_token"`
			Refresh   string `json:"refresh_token"`
			ExpiresIn int64  `json:"expires_in"`
		}
		status, code, err := oauthPost(ctx, "/token", url.Values{"client_id": {e.cfg.DriveClientID}, "client_secret": {e.cfg.DriveClientSecret},
			"device_code": {device}, "grant_type": {"urn:ietf:params:oauth:grant-type:device_code"}}, &tk)
		switch {
		case err != nil || code == "authorization_pending":
			continue
		case code == "slow_down":
			interval += 5
			continue
		case code == "access_denied":
			// Google says access_denied both when someone presses Cancel and when
			// the Google Cloud project is still in Testing and this account isn't
			// a listed tester ("Access blocked: ... has not completed the Google
			// verification process"). The second is the usual cause.
			e.driveAuthDone("Google refused the sign-in. If it said \"Access blocked: … has not completed the Google verification process\", your Google Cloud project is still in Testing: open Google Auth Platform, Audience, and press Publish app (or add this Google account under Test users), then connect again.")
			return
		case status >= 300:
			e.driveAuthDone("Google didn't complete the sign-in. Try again.")
			return
		}
		if tk.Refresh == "" {
			e.driveAuthDone("Google didn't return a lasting sign-in. Try again.")
			return
		}
		if err := e.saveDriveToken(ctx, driveToken{Access: tk.Access, Refresh: tk.Refresh, Expires: time.Now().Unix() + tk.ExpiresIn}); err != nil {
			e.driveAuthDone("Couldn't save the sign-in.")
			return
		}
		e.driveAuthDone("")
		return
	}
	e.driveAuthDone("The code expired. Try again.")
}

func (e *Engine) saveDriveToken(ctx context.Context, t driveToken) error {
	b, err := json.Marshal(t)
	if err != nil {
		return err
	}
	return e.st.SetKV(ctx, driveTokenKey, string(b))
}

// DriveDisconnect signs out. Backups already in Drive stay there.
func (e *Engine) DriveDisconnect(ctx context.Context) error {
	if v, _ := e.st.GetKV(ctx, driveTokenKey); v != "" {
		var t driveToken
		if json.Unmarshal([]byte(v), &t) == nil && t.Refresh != "" {
			var ignored map[string]any
			_, _, _ = oauthPost(ctx, "/revoke", url.Values{"token": {t.Refresh}}, &ignored)
		}
	}
	for _, k := range []string{driveTokenKey, driveFolderKey, driveFolderPathKey, driveStatusKey} {
		if err := e.st.SetKV(ctx, k, ""); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) driveAccess(ctx context.Context) (string, error) {
	v, err := e.st.GetKV(ctx, driveTokenKey)
	if err != nil {
		return "", err
	}
	var t driveToken
	if v == "" || json.Unmarshal([]byte(v), &t) != nil || t.Refresh == "" {
		return "", errors.New("Google Drive isn't connected")
	}
	if t.Access != "" && t.Expires > time.Now().Unix()+120 {
		return t.Access, nil
	}
	var tk struct {
		Access    string `json:"access_token"`
		ExpiresIn int64  `json:"expires_in"`
	}
	status, code, err := oauthPost(ctx, "/token", url.Values{"client_id": {e.cfg.DriveClientID}, "client_secret": {e.cfg.DriveClientSecret},
		"refresh_token": {t.Refresh}, "grant_type": {"refresh_token"}}, &tk)
	if err != nil {
		return "", err
	}
	if status >= 300 {
		if code == "invalid_grant" {
			return "", errors.New("Google ended this sign-in; reconnect Drive (if the Google app is in Testing, publish it so sign-ins last)")
		}
		return "", fmt.Errorf("Google refused the refresh (%s)", code)
	}
	t.Access, t.Expires = tk.Access, time.Now().Unix()+tk.ExpiresIn
	return t.Access, e.saveDriveToken(ctx, t)
}

func (e *Engine) driveJSON(ctx context.Context, method, target string, in, out any) error {
	token, err := e.driveAccess(ctx)
	if err != nil {
		return err
	}
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return errors.New("couldn't reach Google Drive")
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return driveHTTPError{resp.StatusCode}
	}
	if out == nil {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return nil
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(out)
}

type driveHTTPError struct{ code int }

func (e driveHTTPError) Error() string { return fmt.Sprintf("Google Drive answered HTTP %d", e.code) }

func driveQuote(s string) string {
	return strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s)
}

const driveFolderType = "application/vnd.google-apps.folder"

// driveLegacyFolder is the single top-level folder older versions used.
const driveLegacyFolder = "BackTrackarr Backups"

// drivePath splits GDRIVE_FOLDER into folder names, from My Drive down.
func drivePath(s string) []string {
	var out []string
	for _, p := range strings.Split(s, "/") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return drivePath(config.DefaultDriveFolder)
	}
	return out
}

func driveMissing(err error) bool {
	var he driveHTTPError
	return errors.As(err, &he) && he.code == http.StatusNotFound
}

// driveFolder returns the folder backups go in, making each folder of the
// path as needed. When the path changes it first moves earlier backups in.
func (e *Engine) driveFolder(ctx context.Context) (string, error) {
	path := drivePath(e.cfg.DriveFolder)
	want := strings.Join(path, "/")
	cached, _ := e.st.GetKV(ctx, driveFolderKey)
	if cached != "" {
		if at, _ := e.st.GetKV(ctx, driveFolderPathKey); at == want {
			var f struct {
				Trashed bool `json:"trashed"`
			}
			err := e.driveJSON(ctx, http.MethodGet, driveAPI+"/files/"+url.PathEscape(cached)+"?fields=id,trashed", nil, &f)
			if err == nil && !f.Trashed {
				return cached, nil
			}
		}
	}
	target, above, err := e.driveResolve(ctx, path)
	if err != nil {
		return "", err
	}
	skip := map[string]bool{target: true}
	for _, id := range above {
		skip[id] = true
	}
	// Older folders: the one last used, and any this app made under a single
	// name (the old default, or a path that was taken as one name).
	old := []string{}
	if cached != "" && !skip[cached] {
		old = append(old, cached)
		skip[cached] = true
	}
	for _, name := range []string{driveLegacyFolder, strings.TrimSpace(e.cfg.DriveFolder), want} {
		if name == "" {
			continue
		}
		q := fmt.Sprintf("name='%s' and mimeType='%s' and trashed=false and appProperties has { key='%s' and value='folder' }", driveQuote(name), driveFolderType, driveMark)
		var list struct {
			Files []struct {
				ID string `json:"id"`
			} `json:"files"`
		}
		if err := e.driveJSON(ctx, http.MethodGet, driveAPI+"/files?fields=files(id)&pageSize=100&q="+url.QueryEscape(q), nil, &list); err != nil {
			return "", err
		}
		for _, f := range list.Files {
			if !skip[f.ID] {
				old = append(old, f.ID)
				skip[f.ID] = true
			}
		}
	}
	moved := true
	for _, id := range old {
		if err := e.driveMigrate(ctx, id, target); err != nil {
			// Back up to the new folder anyway, and try the move again next time.
			e.log.Warn("drive: moving old backups", "err", err)
			moved = false
		}
	}
	if err := e.st.SetKV(ctx, driveFolderKey, target); err != nil {
		return "", err
	}
	if moved {
		return target, e.st.SetKV(ctx, driveFolderPathKey, want)
	}
	return target, e.st.SetKV(ctx, driveFolderPathKey, "")
}

// driveResolve finds or makes each folder of path, starting at My Drive. It
// returns the last folder and the ones above it. Folders it finds needn't be
// this app's (other apps share "App Backups"); folders it makes are marked.
func (e *Engine) driveResolve(ctx context.Context, path []string) (string, []string, error) {
	parent := "root"
	var above []string
	for i, name := range path {
		q := fmt.Sprintf("name='%s' and mimeType='%s' and trashed=false and '%s' in parents", driveQuote(name), driveFolderType, driveQuote(parent))
		var list struct {
			Files []struct {
				ID string `json:"id"`
			} `json:"files"`
		}
		if err := e.driveJSON(ctx, http.MethodGet, driveAPI+"/files?fields=files(id)&orderBy=createdTime&pageSize=1&q="+url.QueryEscape(q), nil, &list); err != nil {
			return "", nil, err
		}
		var id string
		if len(list.Files) > 0 {
			id = list.Files[0].ID
		} else {
			// Something would be made. First look for this app's own last
			// folder moved inside another one: with drive.file the app can't
			// see an "App Backups" another app made, so the owner moves the
			// folder in by hand once and it is used from then on.
			if own, err := e.driveMovedFolder(ctx, path[len(path)-1]); err != nil {
				return "", nil, err
			} else if own != "" {
				return own, nil, nil
			}
			var made struct {
				ID string `json:"id"`
			}
			err := e.driveJSON(ctx, http.MethodPost, driveAPI+"/files?fields=id", map[string]any{"name": name, "mimeType": driveFolderType,
				"parents": []string{parent}, "appProperties": map[string]string{driveMark: "folder"}}, &made)
			if err != nil {
				return "", nil, err
			}
			id = made.ID
		}
		if i < len(path)-1 {
			above = append(above, id)
		}
		parent = id
	}
	return parent, above, nil
}

// driveMovedFolder finds a folder this app made with the given name that
// is inside some other folder, not at the top of My Drive. The oldest wins.
func (e *Engine) driveMovedFolder(ctx context.Context, name string) (string, error) {
	ids := func(q string) ([]string, error) {
		var list struct {
			Files []struct {
				ID string `json:"id"`
			} `json:"files"`
		}
		err := e.driveJSON(ctx, http.MethodGet, driveAPI+"/files?fields=files(id)&orderBy=createdTime&pageSize=100&q="+url.QueryEscape(q), nil, &list)
		var out []string
		for _, f := range list.Files {
			out = append(out, f.ID)
		}
		return out, err
	}
	q := fmt.Sprintf("name='%s' and mimeType='%s' and trashed=false and appProperties has { key='%s' and value='folder' }", driveQuote(name), driveFolderType, driveMark)
	own, err := ids(q)
	if err != nil || len(own) == 0 {
		return "", err
	}
	top, err := ids(q + " and 'root' in parents")
	if err != nil {
		return "", err
	}
	for _, id := range own {
		if !slices.Contains(top, id) {
			return id, nil
		}
	}
	return "", nil
}

// driveMigrate moves this app's backups from an old folder into the new one,
// keeping each file as it is. The old folder goes to Drive's trash only if
// this app made it and nothing is left in it.
func (e *Engine) driveMigrate(ctx context.Context, old, target string) error {
	var f struct {
		Trashed bool              `json:"trashed"`
		Props   map[string]string `json:"appProperties"`
	}
	if err := e.driveJSON(ctx, http.MethodGet, driveAPI+"/files/"+url.PathEscape(old)+"?fields=id,trashed,appProperties", nil, &f); err != nil {
		if driveMissing(err) {
			return nil
		}
		return err
	}
	if f.Trashed {
		return nil
	}
	list := func(q string, all bool) ([]string, error) {
		var ids []string
		for page := ""; ; {
			var l struct {
				Next  string `json:"nextPageToken"`
				Files []struct {
					ID string `json:"id"`
				} `json:"files"`
			}
			u := driveAPI + "/files?fields=nextPageToken,files(id)&pageSize=200&q=" + url.QueryEscape(q)
			if page != "" {
				u += "&pageToken=" + url.QueryEscape(page)
			}
			if err := e.driveJSON(ctx, http.MethodGet, u, nil, &l); err != nil {
				return nil, err
			}
			for _, x := range l.Files {
				ids = append(ids, x.ID)
			}
			if page = l.Next; page == "" || !all {
				return ids, nil
			}
		}
	}
	in := fmt.Sprintf("'%s' in parents and trashed=false", driveQuote(old))
	backups, err := list(in+fmt.Sprintf(" and appProperties has { key='%s' and value='backup' }", driveMark), true)
	if err != nil {
		return err
	}
	for _, id := range backups {
		u := driveAPI + "/files/" + url.PathEscape(id) + "?fields=id&addParents=" + url.QueryEscape(target) + "&removeParents=" + url.QueryEscape(old)
		if err := e.driveJSON(ctx, http.MethodPatch, u, map[string]any{}, nil); err != nil {
			return err
		}
	}
	if len(backups) > 0 {
		e.log.Info("drive: moved backups to the new folder", "count", len(backups))
	}
	if f.Props[driveMark] != "folder" {
		return nil
	}
	left, err := list(in, false)
	if err != nil || len(left) > 0 {
		return err
	}
	return e.driveJSON(ctx, http.MethodPatch, driveAPI+"/files/"+url.PathEscape(old), map[string]any{"trashed": true}, nil)
}

type driveResult struct {
	ID  string `json:"id"`
	MD5 string `json:"md5Checksum"`
}

// driveSend PUTs one range of a resumable upload. It returns the next offset,
// or the finished file when Google reports the upload complete.
func (e *Engine) driveSend(ctx context.Context, session string, body []byte, offset, size int64) (int64, *driveResult, error) {
	token, err := e.driveAccess(ctx)
	if err != nil {
		return offset, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, session, bytes.NewReader(body))
	if err != nil {
		return offset, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if len(body) > 0 {
		req.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", offset, offset+int64(len(body))-1, size))
	} else {
		req.Header.Set("Content-Range", fmt.Sprintf("bytes */%d", size))
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return offset, nil, errors.New("connection to Google Drive was lost")
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusCreated:
		var r driveResult
		if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&r); err != nil {
			return offset, nil, err
		}
		return size, &r, nil
	case resp.StatusCode == http.StatusPermanentRedirect:
		next := int64(0)
		if v := resp.Header.Get("Range"); v != "" {
			if i := strings.LastIndexByte(v, '-'); i >= 0 {
				if n, err := strconv.ParseInt(v[i+1:], 10, 64); err == nil {
					next = n + 1
				}
			}
		}
		return next, nil, nil
	}
	return offset, nil, fmt.Errorf("Google Drive answered HTTP %d", resp.StatusCode)
}

// UploadBackup sends an encrypted backup to Drive, checks what arrived, then
// moves backups past the keep count to Drive's trash.
func (e *Engine) UploadBackup(ctx context.Context, name string) (err error) {
	defer func() {
		st := DriveStatus{At: time.Now().Unix(), File: filepath.Base(name)}
		if err != nil {
			st.Err = err.Error()
		}
		if b, merr := json.Marshal(st); merr == nil {
			_ = e.st.SetKV(context.WithoutCancel(ctx), driveStatusKey, string(b))
		}
	}()
	if !(strings.HasSuffix(name, ".btbak") || strings.HasSuffix(name, ".7z")) || !e.st.Encrypted() {
		return errors.New("only encrypted backups can be sent to Google Drive")
	}
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	size := info.Size()
	h := md5.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	sum := hex.EncodeToString(h.Sum(nil))
	folder, err := e.driveFolder(ctx)
	if err != nil {
		return err
	}
	token, err := e.driveAccess(ctx)
	if err != nil {
		return err
	}
	meta, _ := json.Marshal(map[string]any{"name": filepath.Base(name), "parents": []string{folder},
		"mimeType": "application/octet-stream", "appProperties": map[string]string{driveMark: "backup"}})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, driveUpload+"/files?uploadType=resumable&fields=id,md5Checksum", bytes.NewReader(meta))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json; charset=UTF-8")
	req.Header.Set("X-Upload-Content-Type", "application/octet-stream")
	req.Header.Set("X-Upload-Content-Length", strconv.FormatInt(size, 10))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return errors.New("couldn't reach Google Drive")
	}
	resp.Body.Close()
	session := resp.Header.Get("Location")
	if resp.StatusCode >= 300 || session == "" {
		return fmt.Errorf("Google Drive refused the upload (HTTP %d)", resp.StatusCode)
	}
	buf := make([]byte, driveChunk)
	var done *driveResult
	var offset int64
	for tries := 0; done == nil; {
		n, rerr := f.ReadAt(buf, offset)
		if rerr != nil && rerr != io.EOF {
			return rerr
		}
		next, r, serr := e.driveSend(ctx, session, buf[:n], offset, size)
		if serr == nil {
			done = r
			if next > offset {
				tries = 0
			}
			offset = next
			continue
		}
		if tries++; tries > 5 {
			return serr
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(driveBackoff * time.Duration(tries)):
		}
		// Ask how much actually arrived before sending more.
		if next, r, qerr := e.driveSend(ctx, session, nil, offset, size); qerr == nil {
			done, offset = r, next
		}
	}
	if done.MD5 != sum {
		// A bad copy must never count toward the keep limit.
		_ = e.driveJSON(ctx, http.MethodPatch, driveAPI+"/files/"+url.PathEscape(done.ID), map[string]any{"trashed": true}, nil)
		return errors.New("the copy in Google Drive didn't match, so it was discarded")
	}
	return e.pruneDrive(ctx, folder)
}

func (e *Engine) pruneDrive(ctx context.Context, folder string) error {
	keep := e.cfg.DriveKeep
	if keep <= 0 {
		return nil
	}
	q := fmt.Sprintf("'%s' in parents and trashed=false and appProperties has { key='%s' and value='backup' }", driveQuote(folder), driveMark)
	var ids []string
	for page := ""; ; {
		var list struct {
			Next  string `json:"nextPageToken"`
			Files []struct {
				ID string `json:"id"`
			} `json:"files"`
		}
		u := driveAPI + "/files?fields=nextPageToken,files(id)&orderBy=createdTime+desc&pageSize=200&q=" + url.QueryEscape(q)
		if page != "" {
			u += "&pageToken=" + url.QueryEscape(page)
		}
		if err := e.driveJSON(ctx, http.MethodGet, u, nil, &list); err != nil {
			return err
		}
		for _, f := range list.Files {
			ids = append(ids, f.ID)
		}
		if page = list.Next; page == "" {
			break
		}
	}
	for i := keep; i < len(ids); i++ {
		if err := e.driveJSON(ctx, http.MethodPatch, driveAPI+"/files/"+url.PathEscape(ids[i]), map[string]any{"trashed": true}, nil); err != nil {
			return err
		}
	}
	return nil
}

// BackupNow writes a local backup, then sends it to Drive if connected. A
// failed upload is reported but never harms the local copy.
func (e *Engine) BackupNow(ctx context.Context, report func(string)) error {
	name, err := e.st.Backup(ctx, e.cfg.BackupKeep)
	if err != nil && ctx.Err() == nil && store.IsDamagedCopy(err) {
		// A copy that fails its check once is usually a one-off glitch while
		// it was written (a single flipped bit has been seen). A second copy
		// is made from the live database; only a second failure is reported.
		e.log.Warn("backup: the new copy failed its check; making it again", "err", err)
		report("the first copy failed its check; trying again")
		e.st.NoteBackupDamage(ctx, err.Error())
		if name, err = e.st.Backup(ctx, e.cfg.BackupKeep); err == nil {
			e.log.Warn("backup: the second copy passed. A copy that fails once can mean a memory or disk fault on the server; if this repeats, test them")
		}
	}
	if err != nil {
		if ctx.Err() == nil {
			e.setAlert(ctx, "backup", "The last backup failed: "+err.Error()+".")
		}
		return err
	}
	e.setAlert(ctx, "backup", "")
	e.backupAlert(ctx) // the oldest was removed: it may be the one warned about
	report("wrote " + filepath.Base(name))
	e.autoPlaylistBackup(ctx, report) // at least daily, even when Plex can't be reached
	if err := e.st.SetKV(ctx, backupLastKey, strconv.FormatInt(time.Now().Unix(), 10)); err != nil {
		e.log.Warn("backup time not saved", "err", err)
	}
	if !e.DriveConnected(ctx) {
		return nil
	}
	report("sending to Google Drive")
	if err := e.UploadBackup(ctx, name); err != nil {
		return fmt.Errorf("saved here, but not sent to Google Drive: %w", err)
	}
	report("saved here and in Google Drive: " + filepath.Base(name))
	return nil
}
