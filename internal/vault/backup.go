package vault

import (
	"bufio"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/DrSeussFreak/BackTrackarr/internal/memlimit"
	"github.com/klauspost/compress/zstd"
)

// A backup file carries its own wrapped data key, so it can be restored on a
// new server with only the key file or the recovery key. Its contents use
// AES-256-GCM in numbered chunks: changing, reordering or cutting off any part
// makes the restore fail instead of producing a damaged database.
//
// Older backups hold the page-encrypted database as it is. Newer ones hold an
// ordinary database compressed with zstd ("comp" in the header), which is far
// smaller: encrypted pages can't be compressed, so compression comes first.
// See ZstdOptions for how hard it compresses.

const (
	backupMagic = "BTBK1\n"
	chunkSize   = 1 << 20
	backupInfo  = "backtrackarr backup v1"
	maxHeader   = 64 << 10
)

type backupHeader struct {
	Vault  Vault  `json:"vault"`
	Salt   []byte `json:"salt"`
	Prefix []byte `json:"prefix"`
	Comp   string `json:"comp,omitempty"` // "zstd": an ordinary database, compressed
}

const compZstd = "zstd"

var errDamaged = errors.New("this backup is incomplete or damaged")

func chunkAEAD(data, salt []byte) (cipher.AEAD, error) {
	key, err := hkdf.Key(sha256.New, data, salt, backupInfo, 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func chunkNonce(prefix []byte, n uint32, final bool) []byte {
	nonce := make([]byte, 12)
	copy(nonce, prefix[:7])
	binary.BigEndian.PutUint32(nonce[7:], n)
	if final {
		nonce[11] = 1
	}
	return nonce
}

// SealFile writes src to dst as an encrypted backup, as it is.
func SealFile(src, dst string, v *Vault, data []byte) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	return sealBackup(in, dst, v, data, "")
}

// ZstdOptions are the backup compression settings. On a roomy server: zstd's
// strongest level with a 64 MiB window (about 140 MB of memory). With a small
// memory limit: a strong level with a 4 MiB window (about 15 MB), so a backup
// never pushes the app past a container's limit.
func ZstdOptions() []zstd.EOption {
	if memlimit.Small() {
		return []zstd.EOption{zstd.WithEncoderLevel(zstd.SpeedBetterCompression), zstd.WithWindowSize(4 << 20),
			zstd.WithEncoderConcurrency(1), zstd.WithLowerEncoderMem(true)}
	}
	return []zstd.EOption{zstd.WithEncoderLevel(zstd.SpeedBestCompression), zstd.WithWindowSize(64 << 20),
		zstd.WithEncoderConcurrency(1)}
}

// SealCompressed compresses src, an ordinary (not page-encrypted) database,
// with zstd at its strongest setting, then writes it to dst as an encrypted
// backup. OpenFile reports such a backup as plain.
func SealCompressed(src, dst string, v *Vault, data []byte) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	pr, pw := io.Pipe()
	go func() {
		zw, err := zstd.NewWriter(pw, ZstdOptions()...)
		if err == nil {
			if _, err = io.Copy(zw, bufio.NewReaderSize(in, 256<<10)); err == nil {
				err = zw.Close()
			} else {
				zw.Close()
			}
		}
		pw.CloseWithError(err)
	}()
	err = sealBackup(pr, dst, v, data, compZstd)
	pr.CloseWithError(errors.New("stopped")) // unblocks the compressor if sealing failed
	return err
}

func sealBackup(in io.Reader, dst string, v *Vault, data []byte, comp string) (err error) {
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			os.Remove(dst)
		}
	}()
	h := backupHeader{Vault: *v, Salt: make([]byte, 32), Prefix: make([]byte, 7), Comp: comp}
	if _, err := rand.Read(h.Salt); err != nil {
		return err
	}
	if _, err := rand.Read(h.Prefix); err != nil {
		return err
	}
	head, err := json.Marshal(h)
	if err != nil {
		return err
	}
	aead, err := chunkAEAD(data, h.Salt)
	if err != nil {
		return err
	}
	w := bufio.NewWriterSize(out, 256<<10)
	if _, err := w.WriteString(backupMagic); err != nil {
		return err
	}
	if err := binary.Write(w, binary.BigEndian, uint32(len(head))); err != nil {
		return err
	}
	if _, err := w.Write(head); err != nil {
		return err
	}
	r := bufio.NewReaderSize(in, 64<<10)
	plain := make([]byte, chunkSize)
	ct := make([]byte, 0, chunkSize+aead.Overhead())
	for n := uint32(0); ; n++ {
		if n == 0xFFFFFFFF {
			return errors.New("backup is too large")
		}
		got, err := io.ReadFull(r, plain)
		if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
			return err
		}
		_, peek := r.Peek(1)
		final := err != nil || peek == io.EOF
		if peek != nil && peek != io.EOF {
			return peek
		}
		ct = aead.Seal(ct[:0], chunkNonce(h.Prefix, n, final), plain[:got], head)
		if _, err := w.Write(ct); err != nil {
			return err
		}
		if final {
			break
		}
	}
	if err := w.Flush(); err != nil {
		return err
	}
	return out.Sync()
}

// ReadBackupVault returns the vault stored in a backup file.
func ReadBackupVault(path string) (*Vault, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	h, _, err := readHeader(bufio.NewReader(f))
	if err != nil {
		return nil, err
	}
	return &h.Vault, nil
}

// BackupIsPlain reports whether OpenFile will give an ordinary database for
// this backup (newer, compressed backups) rather than a page-encrypted one.
func BackupIsPlain(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	h, _, err := readHeader(bufio.NewReader(f))
	if err != nil {
		return false, err
	}
	return h.Comp != "", nil
}

func readHeader(r io.Reader) (*backupHeader, []byte, error) {
	magic := make([]byte, len(backupMagic))
	if _, err := io.ReadFull(r, magic); err != nil || string(magic) != backupMagic {
		return nil, nil, errors.New("this isn't a BackTrackarr encrypted backup")
	}
	var size uint32
	if err := binary.Read(r, binary.BigEndian, &size); err != nil || size == 0 || size > maxHeader {
		return nil, nil, errors.New("this backup's header is damaged")
	}
	head := make([]byte, size)
	if _, err := io.ReadFull(r, head); err != nil {
		return nil, nil, errors.New("this backup's header is damaged")
	}
	var h backupHeader
	if err := json.Unmarshal(head, &h); err != nil || len(h.Prefix) != 7 || len(h.Salt) != 32 {
		return nil, nil, errors.New("this backup's header is damaged")
	}
	if h.Comp != "" && h.Comp != compZstd {
		return nil, nil, errors.New("this backup was made by a newer version of BackTrackarr; update to restore it")
	}
	return &h, head, nil
}

// OpenFile decrypts a backup to dst. plain reports that dst holds an
// ordinary database (a compressed backup); otherwise it holds the still
// page-encrypted database. dst is removed if any part fails its check.
func OpenFile(src, dst string, data []byte) (plain bool, err error) {
	in, err := os.Open(src)
	if err != nil {
		return false, err
	}
	defer in.Close()
	r := bufio.NewReaderSize(in, 256<<10)
	h, head, err := readHeader(r)
	if err != nil {
		return false, err
	}
	aead, err := chunkAEAD(data, h.Salt)
	if err != nil {
		return false, err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return false, err
	}
	defer func() {
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			os.Remove(dst)
		}
	}()
	w := bufio.NewWriterSize(out, 256<<10)
	var sink io.Writer = w
	var pw *io.PipeWriter
	done := make(chan error, 1)
	if h.Comp == compZstd {
		var pr *io.PipeReader
		pr, pw = io.Pipe()
		sink = pw
		go func() {
			zr, err := zstd.NewReader(pr, zstd.WithDecoderConcurrency(1), zstd.WithDecoderLowmem(true), zstd.WithDecoderMaxWindow(1<<30))
			if err == nil {
				_, err = io.Copy(w, zr)
				zr.Close()
			}
			pr.CloseWithError(err)
			done <- err
		}()
	}
	err = decryptChunks(r, sink, aead, h, head)
	if pw != nil {
		pw.CloseWithError(err)
		zerr := <-done
		// A write error here means the decompressor stopped: the data is bad.
		if (err == nil && zerr != nil) || (err != nil && !errors.Is(err, ErrWrongKey) && !errors.Is(err, errDamaged)) {
			err = errDamaged
		}
	}
	if err != nil {
		return false, err
	}
	if err := w.Flush(); err != nil {
		return false, err
	}
	return h.Comp != "", out.Sync()
}

func decryptChunks(r *bufio.Reader, w io.Writer, aead cipher.AEAD, h *backupHeader, head []byte) error {
	ct := make([]byte, chunkSize+aead.Overhead())
	plain := make([]byte, 0, chunkSize)
	for n := uint32(0); ; n++ {
		got, err := io.ReadFull(r, ct)
		if err != nil && err != io.ErrUnexpectedEOF {
			return errDamaged
		}
		_, peek := r.Peek(1)
		final := err != nil || peek == io.EOF
		plain, err = aead.Open(plain[:0], chunkNonce(h.Prefix, n, final), ct[:got], head)
		if err != nil {
			return fmt.Errorf("this backup is damaged or the key is wrong: %w", ErrWrongKey)
		}
		if _, err := w.Write(plain); err != nil {
			return err
		}
		if final {
			return nil
		}
	}
}
