package store

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

// Downloads to watch offline: which person has which title on which device,
// reported by Frontarr's apps. A removal asked for here waits until the
// device next checks in, deletes the file and says it's gone.

// OfflineDevice is one phone, computer or browser that downloads.
type OfflineDevice struct {
	ID, Plex, Name, App string
	LastSeen            int64
}

// OfflineFile is one title downloaded to one device.
type OfflineFile struct {
	ID        int64
	Device    string
	Plex      string // the Plex person who downloaded it
	Key       string // the Plex item
	Title     string
	Section   string // the Plex library it is in
	Size      int64
	Converted bool // a smaller copy rather than the original
	Status    string
	Started   int64
	Updated   int64
	RemoveAt  int64 // when a removal was asked for; 0 if none
	RemoveBy  string
}

// Download statuses.
const (
	OfflineDownloading = "downloading"
	OfflineDone        = "done"
	OfflineFailed      = "failed"
	OfflineRemoved     = "removed"
)

// OfflineStatusKnown says whether a device may report this status.
func OfflineStatusKnown(s string) bool {
	switch s {
	case OfflineDownloading, OfflineDone, OfflineFailed, OfflineRemoved:
		return true
	}
	return false
}

// SyncOffline records what one device has. With full, anything the device
// had and no longer lists was removed there. It returns the keys the device
// should delete.
func (s *Store) SyncOffline(ctx context.Context, dev OfflineDevice, files []OfflineFile, full bool) ([]string, error) {
	now := time.Now().Unix()
	var remove []string
	err := s.accountsTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO offline_devices(id,plex,name,app,last_seen) VALUES(?,?,?,?,?)
			ON CONFLICT(id) DO UPDATE SET plex=excluded.plex, name=CASE WHEN excluded.name='' THEN name ELSE excluded.name END,
			app=CASE WHEN excluded.app='' THEN app ELSE excluded.app END, last_seen=excluded.last_seen`,
			dev.ID, dev.Plex, dev.Name, dev.App, now); err != nil {
			return err
		}
		listed := map[string]bool{}
		for _, f := range files {
			listed[f.Key] = true
			started := f.Started
			if started <= 0 {
				started = now
			}
			// A title downloaded again after it was removed starts afresh.
			if _, err := tx.ExecContext(ctx, `INSERT INTO offline_files(device,plex,item_key,title,section,size,converted,status,started,updated)
				VALUES(?,?,?,?,?,?,?,?,?,?)
				ON CONFLICT(device,item_key) DO UPDATE SET plex=excluded.plex,
				  title=CASE WHEN excluded.title='' THEN title ELSE excluded.title END,
				  section=CASE WHEN excluded.section='' THEN section ELSE excluded.section END,
				  size=CASE WHEN excluded.size>0 THEN excluded.size ELSE size END,
				  converted=excluded.converted,
				  started=CASE WHEN status='removed' AND excluded.status<>'removed' THEN excluded.started ELSE started END,
				  remove_at=CASE WHEN status='removed' AND excluded.status<>'removed' THEN 0 ELSE remove_at END,
				  remove_by=CASE WHEN status='removed' AND excluded.status<>'removed' THEN '' ELSE remove_by END,
				  status=excluded.status,
				  updated=CASE WHEN status<>excluded.status THEN excluded.updated ELSE updated END`,
				dev.ID, dev.Plex, f.Key, f.Title, f.Section, f.Size, f.Converted, f.Status, started, now); err != nil {
				return err
			}
		}
		if full {
			rows, err := tx.QueryContext(ctx, `SELECT item_key FROM offline_files WHERE device=? AND status<>'removed'`, dev.ID)
			if err != nil {
				return err
			}
			var gone []string
			for rows.Next() {
				var k string
				if rows.Scan(&k) == nil && !listed[k] {
					gone = append(gone, k)
				}
			}
			rows.Close()
			for _, k := range gone {
				if _, err := tx.ExecContext(ctx, `UPDATE offline_files SET status='removed', updated=? WHERE device=? AND item_key=?`, now, dev.ID, k); err != nil {
					return err
				}
			}
		}
		rows, err := tx.QueryContext(ctx, `SELECT item_key FROM offline_files WHERE device=? AND remove_at>0 AND status<>'removed' ORDER BY id`, dev.ID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k string
			if err := rows.Scan(&k); err != nil {
				return err
			}
			remove = append(remove, k)
		}
		// Removed long ago: no longer worth listing.
		_, err = tx.ExecContext(ctx, `DELETE FROM offline_files WHERE status='removed' AND updated<?`, now-180*24*3600)
		return err
	})
	if remove == nil {
		remove = []string{}
	}
	return remove, err
}

// OfflineFiles lists every download, newest first, with removed ones only
// when asked for.
func (s *Store) OfflineFiles(ctx context.Context, withRemoved bool) ([]OfflineFile, error) {
	q := `SELECT id,device,plex,item_key,title,section,size,converted,status,started,updated,remove_at,remove_by FROM offline_files`
	if !withRemoved {
		q += ` WHERE status<>'removed'`
	}
	rows, err := s.DB.QueryContext(ctx, q+` ORDER BY started DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OfflineFile
	for rows.Next() {
		var f OfflineFile
		if err := rows.Scan(&f.ID, &f.Device, &f.Plex, &f.Key, &f.Title, &f.Section, &f.Size, &f.Converted, &f.Status, &f.Started, &f.Updated, &f.RemoveAt, &f.RemoveBy); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// OfflineDevices lists every device by id.
func (s *Store) OfflineDevices(ctx context.Context) (map[string]OfflineDevice, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id,plex,name,app,last_seen FROM offline_devices`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]OfflineDevice{}
	for rows.Next() {
		var d OfflineDevice
		if err := rows.Scan(&d.ID, &d.Plex, &d.Name, &d.App, &d.LastSeen); err != nil {
			return nil, err
		}
		out[d.ID] = d
	}
	return out, rows.Err()
}

// AskOfflineRemove asks the devices to delete these downloads. Ones already
// removed or already asked for are left as they are.
func (s *Store) AskOfflineRemove(ctx context.Context, ids []int64, by string) (int, error) {
	n := 0
	now := time.Now().Unix()
	err := s.accountsTx(ctx, func(tx *sql.Tx) error {
		for _, id := range ids {
			res, err := tx.ExecContext(ctx, `UPDATE offline_files SET remove_at=?, remove_by=? WHERE id=? AND status<>'removed' AND remove_at=0`, now, by, id)
			if err != nil {
				return err
			}
			c, _ := res.RowsAffected()
			n += int(c)
		}
		return nil
	})
	return n, err
}

// KeepOffline takes back a removal that a device hasn't done yet.
func (s *Store) KeepOffline(ctx context.Context, ids []int64) (int, error) {
	n := 0
	err := s.accountsTx(ctx, func(tx *sql.Tx) error {
		for _, id := range ids {
			res, err := tx.ExecContext(ctx, `UPDATE offline_files SET remove_at=0, remove_by='' WHERE id=? AND status<>'removed'`, id)
			if err != nil {
				return err
			}
			c, _ := res.RowsAffected()
			n += int(c)
		}
		return nil
	})
	return n, err
}

// SamePlex compares Plex names the way Plex does: case aside.
func SamePlex(a, b string) bool {
	return a != "" && strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
}
