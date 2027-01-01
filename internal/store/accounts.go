package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// People who sign in besides the owner, the roles that say what they may do,
// the invite links that let them make their own sign-in, and what they ask for.

// Account is one person who can sign in. The owner (ADMIN_USER) is not one:
// it is set in the config and always has every permission.
type Account struct {
	Name      string   // the sign-in name, lower case
	Display   string   // how the name is shown; Name when empty
	Password  string   // a hash
	Role      string   // a role id
	PlexUser  string   // whose plays are theirs
	Grants    []string // permissions added on top of the role
	Denies    []string // permissions taken away from the role
	Disabled  bool
	CreatedAt int64
}

// Shown is the name to show for the account.
func (a Account) Shown() string {
	if a.Display != "" {
		return a.Display
	}
	return a.Name
}

func permList(v []string) string {
	if v == nil {
		v = []string{}
	}
	b, _ := json.Marshal(v)
	return string(b)
}

const accountCols = `name,display,password,role,plex_user,grants,denies,disabled,created_at`

func scanAccount(sc interface{ Scan(...any) error }) (Account, error) {
	var a Account
	var grants, denies string
	err := sc.Scan(&a.Name, &a.Display, &a.Password, &a.Role, &a.PlexUser, &grants, &denies, &a.Disabled, &a.CreatedAt)
	a.Grants, a.Denies = parseList(grants), parseList(denies)
	return a, err
}

// ErrNameTaken: an account with that name exists already.
var ErrNameTaken = errors.New("that name is taken")

func (s *Store) CreateAccount(ctx context.Context, a Account) error {
	a.Name = strings.ToLower(a.Name)
	res, err := s.DB.ExecContext(ctx, `INSERT INTO accounts(`+accountCols+`) VALUES(?,?,?,?,?,?,?,?,?) ON CONFLICT(name) DO NOTHING`,
		a.Name, a.Display, a.Password, a.Role, a.PlexUser, permList(a.Grants), permList(a.Denies), a.Disabled, time.Now().Unix())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNameTaken
	}
	return nil
}

// GetAccount returns nil when there is no such account.
func (s *Store) GetAccount(ctx context.Context, name string) (*Account, error) {
	a, err := scanAccount(s.DB.QueryRowContext(ctx, `SELECT `+accountCols+` FROM accounts WHERE name=?`, strings.ToLower(name)))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

func (s *Store) Accounts(ctx context.Context) ([]Account, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+accountCols+` FROM accounts ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Account
	for rows.Next() {
		a, err := scanAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// UpdateAccount saves everything but the password and when it was made.
func (s *Store) UpdateAccount(ctx context.Context, a Account) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE accounts SET display=?, role=?, plex_user=?, grants=?, denies=?, disabled=? WHERE name=?`,
		a.Display, a.Role, a.PlexUser, permList(a.Grants), permList(a.Denies), a.Disabled, a.Name)
	return err
}

func (s *Store) SetAccountPassword(ctx context.Context, name, hash string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE accounts SET password=? WHERE name=?`, hash, name)
	return err
}

// DeleteAccount removes the person and every way they had to sign in.
func (s *Store) DeleteAccount(ctx context.Context, name string) error {
	return s.accountsTx(ctx, func(tx *sql.Tx) error {
		for _, q := range []string{
			`DELETE FROM accounts WHERE name=?`,
			`DELETE FROM auth_sessions WHERE user=?`,
			`DELETE FROM auth_totp WHERE user=?`,
			`DELETE FROM auth_recovery WHERE user=?`,
			`DELETE FROM auth_passkeys WHERE user=?`,
			`DELETE FROM auth_tokens WHERE user=?`,
		} {
			if _, err := tx.ExecContext(ctx, q, name); err != nil {
				return err
			}
		}
		return nil
	})
}

// SignOutEverywhere ends every session a person has, but keeps their tokens.
func (s *Store) SignOutEverywhere(ctx context.Context, user string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM auth_sessions WHERE user=?`, user)
	return err
}

// ---------- roles ----------

type Role struct {
	ID    string
	Name  string
	Perms []string
}

func (s *Store) Roles(ctx context.Context) ([]Role, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id,name,perms FROM roles ORDER BY created_at, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Role
	for rows.Next() {
		var r Role
		var perms string
		if err := rows.Scan(&r.ID, &r.Name, &perms); err != nil {
			return nil, err
		}
		r.Perms = parseList(perms)
		out = append(out, r)
	}
	return out, rows.Err()
}

// SaveRole adds the role or replaces its name and permissions.
func (s *Store) SaveRole(ctx context.Context, r Role) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO roles(id,name,perms,created_at) VALUES(?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, perms=excluded.perms`, r.ID, r.Name, permList(r.Perms), time.Now().UnixNano())
	return err
}

// DeleteRole removes a role; its people move to moveTo.
func (s *Store) DeleteRole(ctx context.Context, id, moveTo string) error {
	return s.accountsTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE accounts SET role=? WHERE role=?`, moveTo, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE invites SET role=? WHERE role=?`, moveTo, id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM roles WHERE id=?`, id)
		return err
	})
}

// ---------- invites ----------

type Invite struct {
	CodeHash  string
	Role      string
	PlexUser  string
	Note      string
	ResetFor  string // a password reset for this account, not a new person
	CreatedAt int64
	ExpiresAt int64
	UsedBy    string
	UsedAt    int64
}

func (s *Store) AddInvite(ctx context.Context, in Invite) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO invites(code_hash,role,plex_user,note,reset_for,created_at,expires_at) VALUES(?,?,?,?,?,?,?)`,
		in.CodeHash, in.Role, in.PlexUser, in.Note, in.ResetFor, time.Now().Unix(), in.ExpiresAt)
	return err
}

const inviteCols = `code_hash,role,plex_user,note,reset_for,created_at,expires_at,used_by,used_at`

func scanInvite(sc interface{ Scan(...any) error }) (Invite, error) {
	var in Invite
	err := sc.Scan(&in.CodeHash, &in.Role, &in.PlexUser, &in.Note, &in.ResetFor, &in.CreatedAt, &in.ExpiresAt, &in.UsedBy, &in.UsedAt)
	return in, err
}

// OpenInvite returns an unused, unexpired invite, or nil.
func (s *Store) OpenInvite(ctx context.Context, codeHash string) (*Invite, error) {
	in, err := scanInvite(s.DB.QueryRowContext(ctx, `SELECT `+inviteCols+` FROM invites WHERE code_hash=? AND used_at=0 AND expires_at>?`, codeHash, time.Now().Unix()))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &in, nil
}

// UseInvite marks it used; false when someone else used it first.
func (s *Store) UseInvite(ctx context.Context, codeHash, by string) (bool, error) {
	res, err := s.DB.ExecContext(ctx, `UPDATE invites SET used_by=?, used_at=? WHERE code_hash=? AND used_at=0 AND expires_at>?`,
		by, time.Now().Unix(), codeHash, time.Now().Unix())
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// Invites lists invites not yet used and not long expired, newest first.
func (s *Store) Invites(ctx context.Context) ([]Invite, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+inviteCols+` FROM invites WHERE used_at=0 AND expires_at>? ORDER BY created_at DESC`, time.Now().Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Invite
	for rows.Next() {
		in, err := scanInvite(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, in)
	}
	return out, rows.Err()
}

func (s *Store) DeleteInvite(ctx context.Context, codeHash string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM invites WHERE code_hash=?`, codeHash)
	return err
}

// ---------- requests ----------

type Request struct {
	ID        int64  `json:"id"`
	User      string `json:"user"`
	Kind      string `json:"kind"` // title | download | access | other
	Title     string `json:"title"`
	Detail    string `json:"detail,omitempty"`
	Perm      string `json:"perm,omitempty"` // for access: the permission asked for
	Status    string `json:"status"`         // waiting | approved | denied
	Answer    string `json:"answer,omitempty"`
	CreatedAt int64  `json:"created_at"`
	DecidedAt int64  `json:"decided_at,omitempty"`
	DecidedBy string `json:"decided_by,omitempty"`
}

func (s *Store) AddRequest(ctx context.Context, r Request) (int64, error) {
	res, err := s.DB.ExecContext(ctx, `INSERT INTO requests(user,kind,title,detail,perm,status,created_at) VALUES(?,?,?,?,?,'waiting',?)`,
		r.User, r.Kind, r.Title, r.Detail, r.Perm, time.Now().Unix())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

const requestCols = `id,user,kind,title,detail,perm,status,answer,created_at,decided_at,decided_by`

func scanRequest(sc interface{ Scan(...any) error }) (Request, error) {
	var r Request
	err := sc.Scan(&r.ID, &r.User, &r.Kind, &r.Title, &r.Detail, &r.Perm, &r.Status, &r.Answer, &r.CreatedAt, &r.DecidedAt, &r.DecidedBy)
	return r, err
}

// Requests lists requests, waiting ones first, then newest. user "" means
// everyone's.
func (s *Store) Requests(ctx context.Context, user string, limit int) ([]Request, error) {
	q := `SELECT ` + requestCols + ` FROM requests`
	args := []any{}
	if user != "" {
		q += ` WHERE user=?`
		args = append(args, user)
	}
	q += ` ORDER BY status='waiting' DESC, created_at DESC, id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Request
	for rows.Next() {
		r, err := scanRequest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) GetRequest(ctx context.Context, id int64) (*Request, error) {
	r, err := scanRequest(s.DB.QueryRowContext(ctx, `SELECT `+requestCols+` FROM requests WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// DecideRequest answers a waiting request; false if it was already answered.
func (s *Store) DecideRequest(ctx context.Context, id int64, status, answer, by string) (bool, error) {
	res, err := s.DB.ExecContext(ctx, `UPDATE requests SET status=?, answer=?, decided_at=?, decided_by=? WHERE id=? AND status='waiting'`,
		status, answer, time.Now().Unix(), by, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// RenameRequest gives a request its title's name, with the link it was asked
// by kept in the detail.
func (s *Store) RenameRequest(ctx context.Context, id int64, title, detail string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE requests SET title=?, detail=? WHERE id=?`, title, detail, id)
	return err
}

// CancelRequest lets a person take back their own waiting request.
func (s *Store) CancelRequest(ctx context.Context, id int64, user string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM requests WHERE id=? AND user=? AND status='waiting'`, id, user)
	return err
}

func (s *Store) WaitingRequests(ctx context.Context) (int, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM requests WHERE status='waiting'`).Scan(&n)
	return n, err
}

// DeleteAuthSessionOf signs out one session, only if it is the user's.
func (s *Store) DeleteAuthSessionOf(ctx context.Context, user, idHash string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM auth_sessions WHERE id_hash=? AND user=?`, idHash, user)
	return err
}

func (s *Store) accountsTx(ctx context.Context, f func(*sql.Tx) error) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := f(tx); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}
