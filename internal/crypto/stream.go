package crypto

import (
	"bytes"
	"compress/gzip"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
)

const (
	// MagicHeader identifies SynoSQLBackup streaming archives.
	MagicHeader = "SYNOSQL1"

	flagGzip uint8 = 1 << 0
	flagAES  uint8 = 1 << 1

	saltSize       = 16
	nonceSize      = 12
	chunkPlainSize = 1024 * 1024 // 1 MiB chunks keep RAM minimal even for 100+ GB backups
	pbkdf2Iters    = 100_000
	keySize        = 32
)

// ArchiveOptions controls streaming compression and encryption.
type ArchiveOptions struct {
	CompressGzip bool
	EncryptAES   bool
	Passphrase   string
}

// ArchiveResult contains streaming integrity and size metrics.
type ArchiveResult struct {
	SourceBytes int64
	StoredBytes int64
	SHA256      string // SHA-256 of the stored file on disk
}

type countingWriter struct {
	w io.Writer
	n int64
	h io.Writer
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	if n > 0 && c.h != nil {
		_, _ = c.h.Write(p[:n])
	}
	return n, err
}

// StreamArchive reads raw backup data from src, optionally applies Gzip compression
// and/or chunked AES-256-GCM encryption ("SYNOSQL1" format), and writes directly to dst.
func StreamArchive(dst io.Writer, src io.Reader, opts ArchiveOptions) (*ArchiveResult, error) {
	if opts.EncryptAES && opts.Passphrase == "" {
		return nil, errors.New("encryption passphrase is required when AES encryption is enabled")
	}

	hasher := sha256.New()
	storedCW := &countingWriter{w: dst, h: hasher}

	var srcBytes int64
	if !opts.CompressGzip && !opts.EncryptAES {
		n, err := io.Copy(storedCW, src)
		if err != nil {
			return nil, fmt.Errorf("stream raw archive: %w", err)
		}
		return &ArchiveResult{
			SourceBytes: n,
			StoredBytes: storedCW.n,
			SHA256:      hex.EncodeToString(hasher.Sum(nil)),
		}, nil
	}

	var flags uint8
	if opts.CompressGzip {
		flags |= flagGzip
	}
	if opts.EncryptAES {
		flags |= flagAES
	}

	var header bytes.Buffer
	header.WriteString(MagicHeader)
	header.WriteByte(flags)

	var outWriter io.WriteCloser
	var encWriter *chunkedGCMWriter
	if opts.EncryptAES {
		salt := make([]byte, saltSize)
		if _, err := io.ReadFull(rand.Reader, salt); err != nil {
			return nil, fmt.Errorf("generate salt: %w", err)
		}
		baseNonce := make([]byte, nonceSize)
		if _, err := io.ReadFull(rand.Reader, baseNonce); err != nil {
			return nil, fmt.Errorf("generate base nonce: %w", err)
		}
		key, err := pbkdf2.Key(sha256.New, opts.Passphrase, salt, pbkdf2Iters, keySize)
		if err != nil {
			return nil, fmt.Errorf("derive AES key: %w", err)
		}
		block, err := aes.NewCipher(key)
		if err != nil {
			return nil, fmt.Errorf("init AES cipher: %w", err)
		}
		aead, err := cipher.NewGCM(block)
		if err != nil {
			return nil, fmt.Errorf("init GCM: %w", err)
		}
		header.Write(salt)
		header.Write(baseNonce)
		if _, err := storedCW.Write(header.Bytes()); err != nil {
			return nil, fmt.Errorf("write archive header: %w", err)
		}
		encWriter = newChunkedGCMWriter(storedCW, aead, baseNonce)
		outWriter = encWriter
	} else {
		if _, err := storedCW.Write(header.Bytes()); err != nil {
			return nil, fmt.Errorf("write archive header: %w", err)
		}
		outWriter = nopWriteCloser{storedCW}
	}

	var gzWriter *gzip.Writer
	target := io.Writer(outWriter)
	if opts.CompressGzip {
		var err error
		gzWriter, err = gzip.NewWriterLevel(outWriter, gzip.DefaultCompression)
		if err != nil {
			return nil, fmt.Errorf("init gzip writer: %w", err)
		}
		target = gzWriter
	}

	buf := make([]byte, 256*1024)
	srcBytes, err := io.CopyBuffer(target, src, buf)
	if err != nil {
		return nil, fmt.Errorf("compress/encrypt stream: %w", err)
	}
	if gzWriter != nil {
		if err := gzWriter.Close(); err != nil {
			return nil, fmt.Errorf("close gzip stream: %w", err)
		}
	}
	if err := outWriter.Close(); err != nil {
		return nil, fmt.Errorf("finalize encrypted stream: %w", err)
	}

	return &ArchiveResult{
		SourceBytes: srcBytes,
		StoredBytes: storedCW.n,
		SHA256:      hex.EncodeToString(hasher.Sum(nil)),
	}, nil
}

// StreamExtract reads an archive written by StreamArchive (or a plain raw file)
// and writes the original plaintext/uncompressed backup bytes to dst.
func StreamExtract(dst io.Writer, src io.Reader, encrypted bool, compressed bool, passphrase string) (int64, error) {
	if !encrypted && !compressed {
		return io.Copy(dst, src)
	}

	hdr := make([]byte, len(MagicHeader)+1)
	if _, err := io.ReadFull(src, hdr); err != nil {
		return 0, fmt.Errorf("read archive header: %w", err)
	}
	if string(hdr[:len(MagicHeader)]) != MagicHeader {
		return 0, errors.New("invalid archive header (not SYNOSQL1)")
	}
	flags := hdr[len(MagicHeader)]
	hasGzip := flags&flagGzip != 0
	hasAES := flags&flagAES != 0

	var reader io.Reader = src
	if hasAES {
		if passphrase == "" {
			return 0, errors.New("passphrase required to decrypt backup")
		}
		meta := make([]byte, saltSize+nonceSize)
		if _, err := io.ReadFull(src, meta); err != nil {
			return 0, fmt.Errorf("read encryption header: %w", err)
		}
		salt := meta[:saltSize]
		baseNonce := meta[saltSize:]
		key, err := pbkdf2.Key(sha256.New, passphrase, salt, pbkdf2Iters, keySize)
		if err != nil {
			return 0, fmt.Errorf("derive AES key: %w", err)
		}
		block, err := aes.NewCipher(key)
		if err != nil {
			return 0, fmt.Errorf("init AES cipher: %w", err)
		}
		aead, err := cipher.NewGCM(block)
		if err != nil {
			return 0, fmt.Errorf("init GCM: %w", err)
		}
		reader = newChunkedGCMReader(src, aead, baseNonce)
	}

	var gzReader *gzip.Reader
	if hasGzip {
		var err error
		gzReader, err = gzip.NewReader(reader)
		if err != nil {
			return 0, fmt.Errorf("open gzip stream: %w", err)
		}
		defer gzReader.Close()
		reader = gzReader
	}

	buf := make([]byte, 256*1024)
	n, err := io.CopyBuffer(dst, reader, buf)
	if err != nil {
		return n, fmt.Errorf("extract archive: %w", err)
	}
	if gzReader != nil {
		if err := gzReader.Close(); err != nil {
			return n, fmt.Errorf("verify gzip footer: %w", err)
		}
	}
	return n, nil
}

// chunkNonce derives a unique nonce per chunk via baseNonce XOR big-endian uint64(index).
func chunkNonce(baseNonce []byte, idx uint64) []byte {
	n := make([]byte, len(baseNonce))
	copy(n, baseNonce)
	var idxBytes [8]byte
	binary.BigEndian.PutUint64(idxBytes[:], idx)
	for i := 0; i < 8; i++ {
		n[len(n)-8+i] ^= idxBytes[i]
	}
	return n
}

func chunkAAD(idx uint64, final bool) []byte {
	var aad [9]byte
	binary.BigEndian.PutUint64(aad[:8], idx)
	if final {
		aad[8] = 1
	}
	return aad[:]
}

type chunkedGCMWriter struct {
	w         io.Writer
	aead      cipher.AEAD
	baseNonce []byte
	buf       []byte
	idx       uint64
	closed    bool
}

func newChunkedGCMWriter(w io.Writer, aead cipher.AEAD, baseNonce []byte) *chunkedGCMWriter {
	return &chunkedGCMWriter{
		w:         w,
		aead:      aead,
		baseNonce: append([]byte(nil), baseNonce...),
		buf:       make([]byte, 0, chunkPlainSize),
	}
}

func (cw *chunkedGCMWriter) Write(p []byte) (int, error) {
	if cw.closed {
		return 0, errors.New("writer already closed")
	}
	total := 0
	for len(p) > 0 {
		space := chunkPlainSize - len(cw.buf)
		if space > len(p) {
			space = len(p)
		}
		cw.buf = append(cw.buf, p[:space]...)
		p = p[space:]
		total += space
		if len(cw.buf) == chunkPlainSize {
			if err := cw.flushChunk(false); err != nil {
				return total, err
			}
		}
	}
	return total, nil
}

func (cw *chunkedGCMWriter) flushChunk(final bool) error {
	if len(cw.buf) == 0 && !final {
		return nil
	}
	nonce := chunkNonce(cw.baseNonce, cw.idx)
	sealed := cw.aead.Seal(nil, nonce, cw.buf, chunkAAD(cw.idx, final))
	var lenHdr [4]byte
	binary.BigEndian.PutUint32(lenHdr[:], uint32(len(sealed)))
	if _, err := cw.w.Write(lenHdr[:]); err != nil {
		return err
	}
	if _, err := cw.w.Write(sealed); err != nil {
		return err
	}
	cw.idx++
	cw.buf = cw.buf[:0]
	return nil
}

func (cw *chunkedGCMWriter) Close() error {
	if cw.closed {
		return nil
	}
	cw.closed = true
	// Emit any buffered bytes as a normal chunk, then an explicit authenticated 0-byte EOF chunk
	// (AAD final=1) so any truncation is cryptographically detected on read.
	if len(cw.buf) > 0 {
		if err := cw.flushChunk(false); err != nil {
			return err
		}
	}
	return cw.flushChunk(true)
}

type chunkedGCMReader struct {
	r         io.Reader
	aead      cipher.AEAD
	baseNonce []byte
	idx       uint64
	buf       []byte
	eof       bool
}

func newChunkedGCMReader(r io.Reader, aead cipher.AEAD, baseNonce []byte) *chunkedGCMReader {
	return &chunkedGCMReader{
		r:         r,
		aead:      aead,
		baseNonce: append([]byte(nil), baseNonce...),
	}
}

func (cr *chunkedGCMReader) Read(p []byte) (int, error) {
	for len(cr.buf) == 0 {
		if cr.eof {
			return 0, io.EOF
		}
		var lenHdr [4]byte
		if _, err := io.ReadFull(cr.r, lenHdr[:]); err != nil {
			if errors.Is(err, io.EOF) {
				return 0, errors.New("unexpected EOF: encrypted backup appears truncated")
			}
			return 0, err
		}
		ctLen := binary.BigEndian.Uint32(lenHdr[:])
		if ctLen < uint32(cr.aead.Overhead()) || ctLen > uint32(chunkPlainSize+cr.aead.Overhead()) {
			return 0, fmt.Errorf("invalid encrypted chunk length: %d", ctLen)
		}
		ct := make([]byte, ctLen)
		if _, err := io.ReadFull(cr.r, ct); err != nil {
			return 0, errors.New("unexpected EOF inside encrypted chunk")
		}

		// The 0-byte authenticated EOF marker has ciphertext length == GCM tag overhead.
		isFinal := int(ctLen) == cr.aead.Overhead()
		nonce := chunkNonce(cr.baseNonce, cr.idx)
		plain, err := cr.aead.Open(nil, nonce, ct, chunkAAD(cr.idx, isFinal))
		if err != nil {
			if !isFinal {
				return 0, errors.New("authentication failed: wrong passphrase or corrupted backup")
			}
			// Safety check in case a chunk legitimately matched tag length with final=false
			return 0, errors.New("authentication failed: wrong passphrase or corrupted EOF marker")
		}
		cr.idx++
		if isFinal {
			cr.eof = true
			return 0, io.EOF
		}
		cr.buf = plain
	}

	n := copy(p, cr.buf)
	cr.buf = cr.buf[n:]
	return n, nil
}

type nopWriteCloser struct {
	io.Writer
}

func (nopWriteCloser) Close() error { return nil }
