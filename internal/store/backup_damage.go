package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// A copy can come out damaged though the database is fine: memory or a disk
// that flips a bit now and then. Making or reading it again gets round it,
// so each time is noted: more than one means the server needs testing.

const (
	backupDamageKey  = "backup|damaged"
	backupDamageDays = 90
)

// damagedCopy marks a new backup that failed its check, so it is worth
// making again.
type damagedCopy struct{ error }

func (d damagedCopy) Unwrap() error { return d.error }

// IsDamagedCopy: did a backup fail because the copy came out damaged?
func IsDamagedCopy(err error) bool {
	var d damagedCopy
	return errors.As(err, &d)
}

// BackupDamage is one copy that was damaged once and fine the next time.
type BackupDamage struct {
	At      int64  `json:"at"`
	Problem string `json:"problem"`
}

// NoteBackupDamage remembers one.
func (s *Store) NoteBackupDamage(ctx context.Context, problem string) {
	list := append(s.BackupDamaged(ctx), BackupDamage{At: time.Now().Unix(), Problem: problem})
	if len(list) > 50 {
		list = list[len(list)-50:]
	}
	if b, err := json.Marshal(list); err == nil {
		_ = s.SetKV(context.WithoutCancel(ctx), backupDamageKey, string(b))
	}
}

// BackupDamaged lists those of the last 90 days, oldest first.
func (s *Store) BackupDamaged(ctx context.Context) []BackupDamage {
	var all, out []BackupDamage
	if v, _ := s.GetKV(ctx, backupDamageKey); v != "" {
		_ = json.Unmarshal([]byte(v), &all)
	}
	for _, d := range all {
		if time.Since(time.Unix(d.At, 0)) < backupDamageDays*24*time.Hour {
			out = append(out, d)
		}
	}
	return out
}

func (s *Store) hooked(what string, check func() error) error {
	if s.CheckHook != nil {
		if err := s.CheckHook(what); err != nil {
			return err
		}
	}
	return check()
}
