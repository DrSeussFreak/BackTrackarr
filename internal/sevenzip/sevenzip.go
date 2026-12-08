// Package sevenzip writes and reads 7z archives protected with AES-256, the
// format 7-Zip, Keka, PeaZip and p7zip open. It covers what a backup needs:
// each file is its own stream, compressed with LZMA2 (7-Zip's own method) on
// servers with memory to spare or Deflate otherwise, then (optionally)
// encrypted with 7-Zip's AES-256 method. Both are read. The reader opens archives this
// package wrote, so a backup can be checked and restored without other tools.
package sevenzip

import (
	"bytes"
	"compress/flate"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"hash/crc32"
	"io"
	"os"
	"time"
	"unicode/utf16"

	"github.com/DrSeussFreak/BackTrackarr/internal/memlimit"
	"github.com/ulikunitz/xz/lzma"
)

var signature = []byte{'7', 'z', 0xBC, 0xAF, 0x27, 0x1C}

const (
	idEnd            = 0x00
	idHeader         = 0x01
	idMainStreams    = 0x04
	idFilesInfo      = 0x05
	idPackInfo       = 0x06
	idUnpackInfo     = 0x07
	idSubStreams     = 0x08
	idSize           = 0x09
	idCRC            = 0x0A
	idFolder         = 0x0B
	idCodersUnpack   = 0x0C
	idNames          = 0x11
	idMTime          = 0x14
	idAttributes     = 0x15
	idDummy          = 0x19
	cyclesPower      = 19 // 7-Zip's own choice: 524,288 rounds of SHA-256
	headerSize       = 32
	maxHeader        = 16 << 20
	attributeArchive = 0x20
)

var (
	methodDeflate = []byte{0x04, 0x01, 0x08}
	methodLZMA2   = []byte{0x21}
	methodAES     = []byte{0x06, 0xF1, 0x07, 0x01}
)

// ErrPassword means the password is wrong or the archive is damaged: the two
// can't be told apart.
var ErrPassword = errors.New("wrong password, or the archive is damaged")

// deriveKey is 7-Zip's key derivation: SHA-256 over 2^power rounds of
// salt + password (UTF-16LE) + an 8-byte counter.
func deriveKey(password string, salt []byte, power int) []byte {
	u := utf16.Encode([]rune(password))
	pw := make([]byte, 2*len(u))
	for i, c := range u {
		binary.LittleEndian.PutUint16(pw[2*i:], c)
	}
	h := sha256.New()
	block := make([]byte, 0, len(salt)+len(pw)+8)
	block = append(append(block, salt...), pw...)
	n := len(block)
	block = block[:n+8]
	for i := uint64(0); i < 1<<uint(power); i++ {
		binary.LittleEndian.PutUint64(block[n:], i)
		h.Write(block)
	}
	return h.Sum(nil)
}

type entry struct {
	name      string
	mod       time.Time
	size      uint64 // the file itself
	mid       uint64 // after compression, before encryption
	packed    uint64 // as stored
	crc       uint32
	encrypted bool
	lzma2     bool // LZMA2; false means Deflate (archives made before LZMA2)
	dictProp  byte // LZMA2's dictionary-size property
	iv        []byte
	offset    uint64 // of its stream, after the 32-byte start header
	salt      []byte
	power     int
}

// Writer builds an archive. Files are written as they are added, so memory
// use stays small whatever their size.
type Writer struct {
	// Deflate forces Deflate over LZMA2. LZMA2 is used only when the process
	// has a roomy memory limit (see memlimit), since it needs a few hundred MB.
	Deflate bool

	f       *os.File
	key     []byte
	salt    []byte
	entries []entry
	pos     uint64
	err     error
}

// Create starts an archive at path. Files added with encrypt set need the
// password to open.
func Create(path, password string) (*Writer, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	w := &Writer{f: f, salt: make([]byte, 16)}
	if _, err := rand.Read(w.salt); err != nil {
		f.Close()
		os.Remove(path)
		return nil, err
	}
	if password != "" {
		w.key = deriveKey(password, w.salt, cyclesPower)
	}
	if _, err := f.Write(make([]byte, headerSize)); err != nil {
		f.Close()
		os.Remove(path)
		return nil, err
	}
	return w, nil
}

type countWriter struct {
	w io.Writer
	n uint64
}

func (c *countWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += uint64(n)
	return n, err
}

// cbcWriter encrypts whole blocks as they fill. Close pads the last one with
// zeros, as 7-Zip does.
type cbcWriter struct {
	w    io.Writer
	mode cipher.BlockMode
	buf  []byte
	out  []byte
}

func (c *cbcWriter) Write(p []byte) (int, error) {
	total := len(p)
	c.buf = append(c.buf, p...)
	if n := len(c.buf) / aes.BlockSize * aes.BlockSize; n > 0 {
		if cap(c.out) < n {
			c.out = make([]byte, n)
		}
		c.mode.CryptBlocks(c.out[:n], c.buf[:n])
		if _, err := c.w.Write(c.out[:n]); err != nil {
			return 0, err
		}
		c.buf = append(c.buf[:0], c.buf[n:]...)
	}
	return total, nil
}

func (c *cbcWriter) Close() error {
	if len(c.buf) == 0 {
		return nil
	}
	c.buf = append(c.buf, make([]byte, aes.BlockSize-len(c.buf))...)
	out := make([]byte, aes.BlockSize)
	c.mode.CryptBlocks(out, c.buf)
	_, err := c.w.Write(out)
	return err
}

// Add stores one file. An empty file can't be stored.
func (w *Writer) Add(name string, mod time.Time, r io.Reader, encrypt bool) error {
	if w.err != nil {
		return w.err
	}
	if encrypt && w.key == nil {
		return errors.New("sevenzip: no password was given")
	}
	e := entry{name: name, mod: mod, encrypted: encrypt, offset: w.pos, salt: w.salt, power: cyclesPower}
	packed := &countWriter{w: w.f}
	var sink io.Writer = packed
	var enc *cbcWriter
	if encrypt {
		e.iv = make([]byte, aes.BlockSize)
		if _, err := rand.Read(e.iv); err != nil {
			return w.fail(err)
		}
		block, err := aes.NewCipher(w.key)
		if err != nil {
			return w.fail(err)
		}
		enc = &cbcWriter{w: packed, mode: cipher.NewCBCEncrypter(block, e.iv)}
		sink = enc
	}
	mid := &countWriter{w: sink}
	var fw io.WriteCloser
	var err error
	if w.Deflate || memlimit.Small() {
		// LZMA2 needs a few hundred MB of memory; Deflate needs about one.
		fw, err = flate.NewWriter(mid, flate.BestCompression)
	} else {
		e.lzma2, e.dictProp = true, lzma2DictProp
		fw, err = lzma.Writer2Config{DictCap: lzma2Dict, Matcher: lzma.HashTable4}.NewWriter2(mid)
	}
	if err != nil {
		return w.fail(err)
	}
	crc := crc32.NewIEEE()
	n, err := io.Copy(io.MultiWriter(fw, crc), r)
	if err != nil {
		return w.fail(err)
	}
	if n == 0 {
		return w.fail(fmt.Errorf("sevenzip: %s is empty", name))
	}
	if err := fw.Close(); err != nil {
		return w.fail(err)
	}
	if enc != nil {
		if err := enc.Close(); err != nil {
			return w.fail(err)
		}
	}
	e.size, e.mid, e.packed, e.crc = uint64(n), mid.n, packed.n, crc.Sum32()
	w.pos += packed.n
	w.entries = append(w.entries, e)
	return nil
}

func (w *Writer) fail(err error) error {
	w.err = err
	return err
}

func putNum(b *bytes.Buffer, v uint64) {
	first, mask := byte(0), byte(0x80)
	i := 0
	for ; i < 8; i++ {
		if v < uint64(1)<<(7*uint(i+1)) {
			first |= byte(v >> (8 * uint(i)))
			break
		}
		first |= mask
		mask >>= 1
	}
	b.WriteByte(first)
	for ; i > 0; i-- {
		b.WriteByte(byte(v))
		v >>= 8
	}
}

// LZMA2 with a 64 MiB dictionary: property 28 is 2 << (28/2 + 11) bytes.
const (
	lzma2Dict     = 64 << 20
	lzma2DictProp = 28
)

// lzma2DictSize turns LZMA2's one-byte property into a dictionary size.
func lzma2DictSize(p byte) (int, bool) {
	if p > 40 {
		return 0, false
	}
	if p == 40 {
		return 0xFFFFFFFF, true
	}
	return int(2|uint32(p&1)) << (p/2 + 11), true
}

func writeCompressor(b *bytes.Buffer, e entry) {
	if !e.lzma2 {
		b.WriteByte(byte(len(methodDeflate)))
		b.Write(methodDeflate)
		return
	}
	b.WriteByte(byte(len(methodLZMA2)) | 0x20)
	b.Write(methodLZMA2)
	putNum(b, 1)
	b.WriteByte(e.dictProp)
}

func aesProps(salt, iv []byte) []byte {
	// Both sizes are stored as "one flag bit, plus four more bits".
	p := []byte{cyclesPower | 0x80 | 0x40, byte(len(salt)-1)<<4 | byte(len(iv)-1)}
	return append(append(p, salt...), iv...)
}

func (w *Writer) header() []byte {
	var b bytes.Buffer
	b.WriteByte(idHeader)
	b.WriteByte(idMainStreams)

	b.WriteByte(idPackInfo)
	putNum(&b, 0)
	putNum(&b, uint64(len(w.entries)))
	b.WriteByte(idSize)
	for _, e := range w.entries {
		putNum(&b, e.packed)
	}
	b.WriteByte(idEnd)

	b.WriteByte(idUnpackInfo)
	b.WriteByte(idFolder)
	putNum(&b, uint64(len(w.entries)))
	b.WriteByte(0) // not external
	for _, e := range w.entries {
		if !e.encrypted {
			putNum(&b, 1)
			writeCompressor(&b, e)
			continue
		}
		putNum(&b, 2)
		writeCompressor(&b, e)
		props := aesProps(e.salt, e.iv)
		b.WriteByte(byte(len(methodAES)) | 0x20)
		b.Write(methodAES)
		putNum(&b, uint64(len(props)))
		b.Write(props)
		putNum(&b, 0) // the decompressor reads from...
		putNum(&b, 1) // ...what AES-256 decrypts
		// One packed stream is left (the encrypted one), so no index list follows.
	}
	b.WriteByte(idCodersUnpack)
	for _, e := range w.entries {
		putNum(&b, e.size)
		if e.encrypted {
			putNum(&b, e.mid)
		}
	}
	b.WriteByte(idEnd)
	// One file per stream, so only the checksums go here, as 7-Zip writes them.
	b.WriteByte(idSubStreams)
	b.WriteByte(idCRC)
	b.WriteByte(1) // every one is given
	for _, e := range w.entries {
		binary.Write(&b, binary.LittleEndian, e.crc)
	}
	b.WriteByte(idEnd)
	b.WriteByte(idEnd) // main streams

	b.WriteByte(idFilesInfo)
	putNum(&b, uint64(len(w.entries)))
	var names bytes.Buffer
	names.WriteByte(0)
	for _, e := range w.entries {
		for _, c := range utf16.Encode([]rune(e.name)) {
			binary.Write(&names, binary.LittleEndian, c)
		}
		names.Write([]byte{0, 0})
	}
	b.WriteByte(idNames)
	putNum(&b, uint64(names.Len()))
	b.Write(names.Bytes())

	b.WriteByte(idMTime)
	putNum(&b, uint64(2+8*len(w.entries)))
	b.Write([]byte{1, 0})
	for _, e := range w.entries {
		// Windows file time: 100 ns steps since 1601.
		binary.Write(&b, binary.LittleEndian, uint64(e.mod.Unix()+11644473600)*10_000_000)
	}
	b.WriteByte(idAttributes)
	putNum(&b, uint64(2+4*len(w.entries)))
	b.Write([]byte{1, 0})
	for range w.entries {
		binary.Write(&b, binary.LittleEndian, uint32(attributeArchive))
	}
	b.WriteByte(idEnd)
	b.WriteByte(idEnd)
	return b.Bytes()
}

// Close writes the index and finishes the archive.
func (w *Writer) Close() error {
	defer w.f.Close()
	if w.err != nil {
		return w.err
	}
	if len(w.entries) == 0 {
		return errors.New("sevenzip: nothing was added")
	}
	head := w.header()
	if _, err := w.f.Write(head); err != nil {
		return err
	}
	start := make([]byte, 20)
	binary.LittleEndian.PutUint64(start, w.pos)
	binary.LittleEndian.PutUint64(start[8:], uint64(len(head)))
	binary.LittleEndian.PutUint32(start[16:], crc32.ChecksumIEEE(head))
	first := append(append([]byte{}, signature...), 0, 4)
	first = binary.LittleEndian.AppendUint32(first, crc32.ChecksumIEEE(start))
	first = append(first, start...)
	if _, err := w.f.WriteAt(first, 0); err != nil {
		return err
	}
	return w.f.Sync()
}

// ---------- reading ----------

// File describes one file in an archive.
type File struct {
	Name      string
	Size      int64
	Encrypted bool
	e         entry
}

// Reader opens an archive written by this package.
type Reader struct {
	f     *os.File
	Files []File
	keys  map[string][]byte
}

var errFormat = errors.New("this isn't a backup archive BackTrackarr can read")

type parser struct {
	b   []byte
	err error
}

func (p *parser) byte() byte {
	if p.err != nil || len(p.b) == 0 {
		p.err = errFormat
		return 0
	}
	v := p.b[0]
	p.b = p.b[1:]
	return v
}

func (p *parser) take(n uint64) []byte {
	if p.err != nil || uint64(len(p.b)) < n {
		p.err = errFormat
		return nil
	}
	v := p.b[:n]
	p.b = p.b[n:]
	return v
}

func (p *parser) num() uint64 {
	first := p.byte()
	mask := byte(0x80)
	var v uint64
	for i := 0; i < 8; i++ {
		if first&mask == 0 {
			return v | uint64(first&(mask-1))<<(8*uint(i))
		}
		v |= uint64(p.byte()) << (8 * uint(i))
		mask >>= 1
	}
	return v
}

func (p *parser) want(id byte) {
	if p.byte() != id && p.err == nil {
		p.err = errFormat
	}
}

// Open reads an archive's index.
func Open(path string) (*Reader, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	r := &Reader{f: f, keys: map[string][]byte{}}
	if err := r.readIndex(); err != nil {
		f.Close()
		return nil, err
	}
	return r, nil
}

func (r *Reader) Close() error { return r.f.Close() }

func (r *Reader) readIndex() error {
	first := make([]byte, headerSize)
	if _, err := io.ReadFull(r.f, first); err != nil || !bytes.Equal(first[:6], signature) {
		return errFormat
	}
	if crc32.ChecksumIEEE(first[12:]) != binary.LittleEndian.Uint32(first[8:]) {
		return errors.New("this backup's start is damaged")
	}
	off, size := binary.LittleEndian.Uint64(first[12:]), binary.LittleEndian.Uint64(first[20:])
	if size == 0 || size > maxHeader {
		return errFormat
	}
	head := make([]byte, size)
	if _, err := r.f.ReadAt(head, int64(headerSize+off)); err != nil {
		return errors.New("this backup is incomplete")
	}
	if crc32.ChecksumIEEE(head) != binary.LittleEndian.Uint32(first[28:]) {
		return errors.New("this backup's index is damaged")
	}
	p := &parser{b: head}
	p.want(idHeader)
	p.want(idMainStreams)
	p.want(idPackInfo)
	pos := p.num()
	n := p.num()
	if p.err != nil || n == 0 || n > 4096 {
		return errFormat
	}
	es := make([]entry, n)
	p.want(idSize)
	for i := range es {
		es[i].offset = pos
		es[i].packed = p.num()
		pos += es[i].packed
	}
	p.want(idEnd)
	p.want(idUnpackInfo)
	p.want(idFolder)
	if p.num() != n || p.byte() != 0 {
		return errFormat
	}
	for i := range es {
		coders := p.num()
		if coders != 1 && coders != 2 {
			return errFormat
		}
		switch flag := p.byte(); flag {
		case byte(len(methodDeflate)):
			if !bytes.Equal(p.take(uint64(len(methodDeflate))), methodDeflate) {
				return errFormat
			}
		case byte(len(methodLZMA2)) | 0x20:
			if !bytes.Equal(p.take(uint64(len(methodLZMA2))), methodLZMA2) {
				return errFormat
			}
			props := p.take(p.num())
			if len(props) != 1 {
				return errFormat
			}
			if _, ok := lzma2DictSize(props[0]); !ok || props[0] > lzma2DictProp {
				return errFormat // over 64 MiB: not one this package wrote
			}
			es[i].lzma2, es[i].dictProp = true, props[0]
		default:
			return errFormat
		}
		if coders == 1 {
			continue
		}
		if flag := p.byte(); flag != byte(len(methodAES))|0x20 || !bytes.Equal(p.take(uint64(len(methodAES))), methodAES) {
			return errFormat
		}
		props := p.take(p.num())
		if len(props) < 2 {
			return errFormat
		}
		saltLen := int(props[0]>>7&1) + int(props[1]>>4)
		ivLen := int(props[0]>>6&1) + int(props[1]&0x0F)
		if len(props) != 2+saltLen+ivLen || ivLen > aes.BlockSize {
			return errFormat
		}
		es[i].encrypted, es[i].power = true, int(props[0]&0x3F)
		es[i].salt = props[2 : 2+saltLen]
		es[i].iv = make([]byte, aes.BlockSize)
		copy(es[i].iv, props[2+saltLen:])
		if es[i].power > 24 || p.num() != 0 || p.num() != 1 {
			return errFormat
		}
	}
	p.want(idCodersUnpack)
	for i := range es {
		es[i].size = p.num()
		es[i].mid = es[i].packed
		if es[i].encrypted {
			es[i].mid = p.num()
		}
	}
	p.want(idEnd)
	p.want(idSubStreams)
	p.want(idCRC)
	if p.byte() != 1 {
		return errFormat
	}
	for i := range es {
		if c := p.take(4); c != nil {
			es[i].crc = binary.LittleEndian.Uint32(c)
		}
	}
	p.want(idEnd)
	p.want(idEnd)
	p.want(idFilesInfo)
	if p.num() != n {
		return errFormat
	}
	for p.err == nil {
		id := p.byte()
		if id == idEnd {
			break
		}
		body := p.take(p.num())
		if id != idNames || len(body) < 1 || body[0] != 0 {
			continue
		}
		body = body[1:]
		for i := range es {
			var u []uint16
			for len(body) >= 2 {
				c := binary.LittleEndian.Uint16(body)
				body = body[2:]
				if c == 0 {
					break
				}
				u = append(u, c)
			}
			es[i].name = string(utf16.Decode(u))
		}
	}
	if p.err != nil {
		return p.err
	}
	for _, e := range es {
		if e.name == "" || e.mid > e.packed {
			return errFormat
		}
		r.Files = append(r.Files, File{Name: e.name, Size: int64(e.size), Encrypted: e.encrypted, e: e})
	}
	return nil
}

type cbcReader struct {
	r    io.Reader
	mode cipher.BlockMode
	buf  []byte
	out  []byte
}

func (c *cbcReader) Read(p []byte) (int, error) {
	for len(c.out) == 0 {
		n, err := io.ReadFull(c.r, c.buf)
		n -= n % aes.BlockSize
		if n == 0 {
			if err == nil || err == io.ErrUnexpectedEOF {
				err = io.EOF
			}
			return 0, err
		}
		c.mode.CryptBlocks(c.buf[:n], c.buf[:n])
		c.out = c.buf[:n]
	}
	n := copy(p, c.out)
	c.out = c.out[n:]
	return n, nil
}

type crcWriter struct {
	w io.Writer
	h hash.Hash32
	n uint64
}

func (c *crcWriter) Write(p []byte) (int, error) {
	c.h.Write(p)
	c.n += uint64(len(p))
	return c.w.Write(p)
}

// Extract writes one file to w and checks it arrived whole. Use io.Discard
// to only check it.
func (r *Reader) Extract(name, password string, w io.Writer) error {
	for _, f := range r.Files {
		if f.Name != name {
			continue
		}
		e := f.e
		var src io.Reader = io.NewSectionReader(r.f, int64(headerSize+e.offset), int64(e.packed))
		if e.encrypted {
			if password == "" {
				return ErrPassword
			}
			id := fmt.Sprintf("%x|%d|%x", e.salt, e.power, sha256.Sum256([]byte(password)))
			key := r.keys[id]
			if key == nil {
				key = deriveKey(password, e.salt, e.power)
				r.keys[id] = key
			}
			block, err := aes.NewCipher(key)
			if err != nil {
				return err
			}
			if e.packed%aes.BlockSize != 0 {
				return errors.New("this backup is incomplete or damaged")
			}
			src = io.LimitReader(&cbcReader{r: src, mode: cipher.NewCBCDecrypter(block, e.iv), buf: make([]byte, 64<<10)}, int64(e.mid))
		}
		out := &crcWriter{w: w, h: crc32.NewIEEE()}
		var err error
		if e.lzma2 {
			dict, _ := lzma2DictSize(e.dictProp)
			var lr io.Reader
			if lr, err = (lzma.Reader2Config{DictCap: max(dict, lzma.MinDictCap)}).NewReader2(src); err == nil {
				_, err = io.Copy(out, io.LimitReader(lr, int64(e.size)+1))
			}
		} else {
			fr := flate.NewReader(src)
			_, err = io.Copy(out, io.LimitReader(fr, int64(e.size)+1))
			fr.Close()
		}
		if err != nil || out.n != e.size || out.h.Sum32() != e.crc {
			if e.encrypted {
				return ErrPassword
			}
			return errors.New("this backup is incomplete or damaged")
		}
		return nil
	}
	return fmt.Errorf("the backup has no file named %s", name)
}

// IsArchive reports whether a file starts like a 7z archive.
func IsArchive(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, len(signature))
	_, err = io.ReadFull(f, head)
	return err == nil && bytes.Equal(head, signature)
}
