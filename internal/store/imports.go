package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"time"
)

// SaveImportExtra keeps anything from an export that has no place in plays or
// ratings (watchlists, lists, comments, show ratings), so nothing is lost. The
// same record imported twice is stored once.
func (s *Store) SaveImportExtra(ctx context.Context, source, kind, title string, raw []byte) (bool, error) {
	h := sha256.Sum256(append([]byte(source+"\x00"+kind+"\x00"), raw...))
	res, err := s.q(ctx).ExecContext(ctx, `INSERT OR IGNORE INTO import_extras(hash,source,kind,title,raw,imported_at) VALUES(?,?,?,?,?,?)`,
		hex.EncodeToString(h[:16]), source, kind, ns(title), pack(raw), time.Now().Unix())
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		s.extrasGen.Add(1)
	}
	return n > 0, nil
}

// ImportExtraCounts summarizes kept records by source and kind.
//
// It counts every kept record, which is slow after large imports, so the
// answer is held until another record is kept. Callers must not change it.
func (s *Store) ImportExtraCounts(ctx context.Context) ([]NameCount, error) {
	gen := s.extrasGen.Load()
	s.extrasMu.Lock()
	if s.extrasOK && s.extrasAt == gen {
		out := s.extras
		s.extrasMu.Unlock()
		return out, nil
	}
	s.extrasMu.Unlock()
	out, err := s.nameCounts(ctx, `SELECT source || ': ' || kind, COUNT(*) c FROM import_extras GROUP BY source, kind ORDER BY c DESC LIMIT 30`)
	if err != nil {
		return nil, err
	}
	s.extrasMu.Lock()
	s.extras, s.extrasAt, s.extrasOK = out, gen, true
	s.extrasMu.Unlock()
	return out, nil
}
