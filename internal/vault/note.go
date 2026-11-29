package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"strings"
)

const noteInfo = "backtrackarr backup note v1"

// noteKey is a key for notes, made from the data key but not equal to it.
func noteKey(data []byte) ([]byte, error) {
	return hkdf.Key(sha256.New, data, nil, noteInfo, 32)
}

// SealNote encrypts a short secret under the data key.
func SealNote(data, plain []byte) (Wrap, error) {
	key, err := noteKey(data)
	if err != nil {
		return Wrap{}, err
	}
	nonce, ct, err := seal(key, plain, []byte(noteInfo))
	if err != nil {
		return Wrap{}, err
	}
	return Wrap{Nonce: nonce, Data: ct}, nil
}

// OpenNote reverses SealNote.
func OpenNote(data []byte, w Wrap) ([]byte, error) {
	key, err := noteKey(data)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(w.Nonce) != gcm.NonceSize() {
		return nil, ErrWrongKey
	}
	plain, err := gcm.Open(nil, w.Nonce, w.Data, []byte(noteInfo))
	if err != nil {
		return nil, ErrWrongKey
	}
	return plain, nil
}

// FormatRecovery writes a recovery key the one way it is shown: capitals, in
// groups of four with dashes. However it was typed, the result is the same.
func FormatRecovery(s string) string {
	s = normalizeRecovery(s)
	var parts []string
	for len(s) > 0 {
		n := min(4, len(s))
		parts = append(parts, s[:n])
		s = s[n:]
	}
	return strings.Join(parts, "-")
}
