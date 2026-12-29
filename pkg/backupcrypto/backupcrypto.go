package backupcrypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/argon2"
)

const (
	// EncryptedExt is the canonical filename suffix for encrypted backup archives.
	EncryptedExt = ".tar.gz.enc"
	// FormatVersion is the supported encrypted backup container version.
	FormatVersion = 1
	// Magic identifies a PicoClaw encrypted backup stream (8 bytes).
	Magic = "PCLWBK1\x00"
	// DefaultChunkSize is the default plaintext chunk size (1 MiB).
	DefaultChunkSize = 1 << 20

	// MinChunkSize is the minimum allowed plaintext chunk size.
	MinChunkSize = 1024
	// MaxChunkSize is the maximum allowed plaintext chunk size (16 MiB).
	MaxChunkSize = 16 << 20
	// MaxHeaderLen caps the serialized plaintext JSON header size (64 KiB).
	MaxHeaderLen = 64 << 10

	// KDFArgon2id identifies the Argon2id key derivation function.
	KDFArgon2id = "argon2id"

	// DefaultKDFTime is the default Argon2id iteration count.
	DefaultKDFTime uint32 = 1
	// DefaultKDFMemoryKiB is the default Argon2id memory parameter (64 MiB).
	DefaultKDFMemoryKiB uint32 = 65536
	// DefaultKDFThreads is the default Argon2id parallelism parameter.
	DefaultKDFThreads uint8 = 2

	minKDFTime      uint32 = 1
	maxKDFTime      uint32 = 10
	minKDFMemoryKiB uint32 = 8192
	maxKDFMemoryKiB uint32 = 1048576
	minKDFThreads   uint8  = 1
	maxKDFThreads   uint8  = 16

	headerLenSize   = 4
	frameHeaderLen  = 5
	saltLen         = 16
	nonceLen        = 12
	keyLen          = 32
	chunkFlagMiddle = byte(0x00)
	chunkFlagFinal  = byte(0x01)
)

var (
	// ErrPassphraseRequired is returned when an empty passphrase is supplied.
	ErrPassphraseRequired = errors.New("backupcrypto: passphrase is required")
	// ErrInvalidFormat is returned when the container structure or header bounds are invalid.
	ErrInvalidFormat = errors.New("backupcrypto: invalid encrypted backup format")
	// ErrDecryptFailed is returned on wrong passphrase, tampering, truncation, or reordering.
	ErrDecryptFailed = errors.New("backupcrypto: decryption failed")
)

// Header stores unencrypted metadata and KDF parameters for an encrypted backup stream.
type Header struct {
	Version       int    `json:"version"`
	Scope         string `json:"scope,omitempty"`
	CreatedAt     string `json:"created_at,omitempty"`
	SchemaVersion int    `json:"schema_version,omitempty"`
	KDF           string `json:"kdf"`
	KDFTime       uint32 `json:"kdf_time"`
	KDFMemoryKiB  uint32 `json:"kdf_memory_kib"`
	KDFThreads    uint8  `json:"kdf_threads"`
	SaltB64       string `json:"salt_b64"`
	BaseNonceB64  string `json:"base_nonce_b64"`
	ChunkSize     int    `json:"chunk_size"`
}

// Options configures header metadata, chunking, and KDF parameters for encryption.
type Options struct {
	Scope         string
	SchemaVersion int
	CreatedAt     time.Time
	ChunkSize     int
	KDFTime       uint32
	KDFMemoryKiB  uint32
	KDFThreads    uint8
}

// IsEncryptedName reports whether name ends with EncryptedExt (case-insensitive).
func IsEncryptedName(name string) bool {
	return strings.HasSuffix(strings.ToLower(name), EncryptedExt)
}

// IsEncryptedFile reports whether the file at path begins with Magic.
func IsEncryptedFile(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()

	var magic [len(Magic)]byte
	_, err = io.ReadFull(f, magic[:])
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return string(magic[:]) == Magic, nil
}

// InspectHeader safely reads and validates the unencrypted header without a passphrase.
func InspectHeader(r io.Reader) (Header, error) {
	if r == nil {
		return Header{}, fmt.Errorf("%w: nil reader", ErrInvalidFormat)
	}
	header, _, _, _, err := readHeader(r)
	if err != nil {
		return Header{}, err
	}
	return header, nil
}

// InspectHeaderFile opens path and reads its unencrypted header without a passphrase.
func InspectHeaderFile(path string) (Header, error) {
	f, err := os.Open(path)
	if err != nil {
		return Header{}, err
	}
	defer f.Close()

	return InspectHeader(f)
}

// EncryptStream encrypts src into dst as an authenticated chunked AES-256-GCM stream.
func EncryptStream(dst io.Writer, src io.Reader, passphrase string, opts Options) (Header, error) {
	if dst == nil || src == nil {
		return Header{}, fmt.Errorf("%w: nil stream", ErrInvalidFormat)
	}
	if passphrase == "" {
		return Header{}, ErrPassphraseRequired
	}

	header := buildHeader(opts)
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return Header{}, fmt.Errorf("backupcrypto: generate salt: %w", err)
	}
	baseNonce := make([]byte, nonceLen)
	if _, err := rand.Read(baseNonce); err != nil {
		return Header{}, fmt.Errorf("backupcrypto: generate nonce: %w", err)
	}
	header.SaltB64 = base64.StdEncoding.EncodeToString(salt)
	header.BaseNonceB64 = base64.StdEncoding.EncodeToString(baseNonce)

	if _, _, err := validateHeader(header); err != nil {
		return Header{}, err
	}

	headerRaw, err := json.Marshal(header)
	if err != nil {
		return Header{}, fmt.Errorf("backupcrypto: marshal header: %w", err)
	}
	if len(headerRaw) == 0 || len(headerRaw) > MaxHeaderLen {
		return Header{}, fmt.Errorf("%w: header length %d out of range", ErrInvalidFormat, len(headerRaw))
	}

	aead, cleanup, err := newCipher(passphrase, salt, header)
	if err != nil {
		return Header{}, err
	}
	defer cleanup()

	var preamble [len(Magic) + headerLenSize]byte
	copy(preamble[:len(Magic)], Magic)
	binary.BigEndian.PutUint32(preamble[len(Magic):], uint32(len(headerRaw)))
	if err := writeAll(dst, preamble[:]); err != nil {
		return Header{}, err
	}
	if err := writeAll(dst, headerRaw); err != nil {
		return Header{}, err
	}

	// Read one byte ahead so exact multiples of ChunkSize mark the last chunk directly
	// without emitting a spurious trailing empty frame.
	chunkBuf := make([]byte, header.ChunkSize+1)
	carry := 0
	var chunkIndex uint64
	var aadBuf []byte
	var cipherBuf []byte
	var frameHeader [frameHeaderLen]byte

	for {
		n, readErr := io.ReadFull(src, chunkBuf[carry:])
		total := carry + n
		switch {
		case readErr == nil:
			if err := writeChunk(
				dst,
				aead,
				baseNonce,
				headerRaw,
				chunkIndex,
				chunkFlagMiddle,
				chunkBuf[:header.ChunkSize],
				&aadBuf,
				&cipherBuf,
				&frameHeader,
			); err != nil {
				return Header{}, err
			}
			if chunkIndex == math.MaxUint64 {
				return Header{}, fmt.Errorf("%w: chunk index overflow", ErrInvalidFormat)
			}
			chunkBuf[0] = chunkBuf[header.ChunkSize]
			carry = 1
			chunkIndex++
		case errors.Is(readErr, io.EOF), errors.Is(readErr, io.ErrUnexpectedEOF):
			if err := writeChunk(
				dst,
				aead,
				baseNonce,
				headerRaw,
				chunkIndex,
				chunkFlagFinal,
				chunkBuf[:total],
				&aadBuf,
				&cipherBuf,
				&frameHeader,
			); err != nil {
				return Header{}, err
			}
			return header, nil
		default:
			return Header{}, readErr
		}
	}
}

// DecryptStream authenticates and decrypts src into dst, writing each chunk only after GCM verification.
func DecryptStream(dst io.Writer, src io.Reader, passphrase string) (Header, error) {
	if dst == nil || src == nil {
		return Header{}, fmt.Errorf("%w: nil stream", ErrInvalidFormat)
	}
	if passphrase == "" {
		return Header{}, ErrPassphraseRequired
	}

	header, headerRaw, salt, baseNonce, err := readHeader(src)
	if err != nil {
		return Header{}, err
	}

	aead, cleanup, err := newCipher(passphrase, salt, header)
	if err != nil {
		return Header{}, err
	}
	defer cleanup()

	minFrameLen := int64(aead.Overhead())
	maxFrameLen := int64(header.ChunkSize) + int64(aead.Overhead())

	var frameHeader [frameHeaderLen]byte
	var cipherBuf []byte
	var plainBuf []byte
	var aadBuf []byte
	var chunkIndex uint64

	for {
		_, err := io.ReadFull(src, frameHeader[:])
		if errors.Is(err, io.EOF) {
			return Header{}, fmt.Errorf("%w: unexpected EOF before final chunk", ErrDecryptFailed)
		}
		if errors.Is(err, io.ErrUnexpectedEOF) {
			return Header{}, fmt.Errorf("%w: truncated frame header", ErrDecryptFailed)
		}
		if err != nil {
			return Header{}, fmt.Errorf("%w: read frame header: %w", ErrDecryptFailed, err)
		}

		frameLen := binary.BigEndian.Uint32(frameHeader[:headerLenSize])
		isFinal := frameHeader[headerLenSize]
		if isFinal != chunkFlagMiddle && isFinal != chunkFlagFinal {
			return Header{}, fmt.Errorf("%w: invalid final flag %#x", ErrInvalidFormat, isFinal)
		}
		if int64(frameLen) < minFrameLen || int64(frameLen) > maxFrameLen {
			return Header{}, fmt.Errorf("%w: invalid frame length %d", ErrInvalidFormat, frameLen)
		}

		if cap(cipherBuf) < int(frameLen) {
			cipherBuf = make([]byte, frameLen)
		} else {
			cipherBuf = cipherBuf[:frameLen]
		}
		if _, err := io.ReadFull(src, cipherBuf); err != nil {
			return Header{}, fmt.Errorf("%w: truncated ciphertext frame: %w", ErrDecryptFailed, err)
		}

		nonce := deriveChunkNonce(baseNonce, chunkIndex)
		aadBuf = appendChunkAAD(aadBuf, headerRaw, chunkIndex, isFinal)
		plain, err := aead.Open(plainBuf[:0], nonce[:], cipherBuf, aadBuf)
		if err != nil {
			return Header{}, fmt.Errorf("%w: chunk %d authentication failed", ErrDecryptFailed, chunkIndex)
		}
		plainBuf = plain

		if len(plain) > 0 {
			if err := writeAll(dst, plain); err != nil {
				return Header{}, err
			}
		}

		if isFinal == chunkFlagFinal {
			var trailing [1]byte
			n, trailErr := io.ReadFull(src, trailing[:])
			switch {
			case trailErr == nil && n > 0:
				return Header{}, fmt.Errorf("%w: trailing data after final chunk", ErrInvalidFormat)
			case errors.Is(trailErr, io.EOF):
				return header, nil
			default:
				return Header{}, fmt.Errorf("%w: read trailing bytes: %w", ErrDecryptFailed, trailErr)
			}
		}

		if chunkIndex == math.MaxUint64 {
			return Header{}, fmt.Errorf("%w: chunk index overflow", ErrInvalidFormat)
		}
		chunkIndex++
	}
}

// EncryptFile encrypts srcPath into dstPath atomically with mode 0600.
func EncryptFile(srcPath, dstPath, passphrase string, opts Options) (Header, error) {
	if passphrase == "" {
		return Header{}, ErrPassphraseRequired
	}
	src, err := os.Open(srcPath)
	if err != nil {
		return Header{}, err
	}
	defer src.Close()

	return writeFileAtomic(dstPath, func(w io.Writer) (Header, error) {
		return EncryptStream(w, src, passphrase, opts)
	})
}

// DecryptFile decrypts srcPath into dstPath atomically with mode 0600.
func DecryptFile(srcPath, dstPath, passphrase string) (Header, error) {
	if passphrase == "" {
		return Header{}, ErrPassphraseRequired
	}
	src, err := os.Open(srcPath)
	if err != nil {
		return Header{}, err
	}
	defer src.Close()

	return writeFileAtomic(dstPath, func(w io.Writer) (Header, error) {
		return DecryptStream(w, src, passphrase)
	})
}

func buildHeader(opts Options) Header {
	createdAt := opts.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	} else {
		createdAt = createdAt.UTC()
	}

	chunkSize := opts.ChunkSize
	if chunkSize == 0 {
		chunkSize = DefaultChunkSize
	}
	kdfTime := opts.KDFTime
	if kdfTime == 0 {
		kdfTime = DefaultKDFTime
	}
	kdfMemoryKiB := opts.KDFMemoryKiB
	if kdfMemoryKiB == 0 {
		kdfMemoryKiB = DefaultKDFMemoryKiB
	}
	kdfThreads := opts.KDFThreads
	if kdfThreads == 0 {
		kdfThreads = DefaultKDFThreads
	}

	return Header{
		Version:       FormatVersion,
		Scope:         opts.Scope,
		CreatedAt:     createdAt.Format(time.RFC3339),
		SchemaVersion: opts.SchemaVersion,
		KDF:           KDFArgon2id,
		KDFTime:       kdfTime,
		KDFMemoryKiB:  kdfMemoryKiB,
		KDFThreads:    kdfThreads,
		ChunkSize:     chunkSize,
	}
}

func readHeader(r io.Reader) (Header, []byte, []byte, []byte, error) {
	var preamble [len(Magic) + headerLenSize]byte
	if _, err := io.ReadFull(r, preamble[:]); err != nil {
		return Header{}, nil, nil, nil, fmt.Errorf("%w: read preamble: %w", ErrInvalidFormat, err)
	}
	if string(preamble[:len(Magic)]) != Magic {
		return Header{}, nil, nil, nil, fmt.Errorf("%w: invalid magic", ErrInvalidFormat)
	}

	headerLen := binary.BigEndian.Uint32(preamble[len(Magic):])
	if headerLen == 0 || headerLen > MaxHeaderLen {
		return Header{}, nil, nil, nil, fmt.Errorf("%w: invalid header length %d", ErrInvalidFormat, headerLen)
	}

	headerRaw := make([]byte, headerLen)
	if _, err := io.ReadFull(r, headerRaw); err != nil {
		return Header{}, nil, nil, nil, fmt.Errorf("%w: read header: %w", ErrInvalidFormat, err)
	}

	var header Header
	if err := json.Unmarshal(headerRaw, &header); err != nil {
		return Header{}, nil, nil, nil, fmt.Errorf("%w: unmarshal header: %w", ErrInvalidFormat, err)
	}

	salt, baseNonce, err := validateHeader(header)
	if err != nil {
		return Header{}, nil, nil, nil, err
	}
	return header, headerRaw, salt, baseNonce, nil
}

func validateHeader(header Header) ([]byte, []byte, error) {
	if header.Version != FormatVersion {
		return nil, nil, fmt.Errorf("%w: unsupported version %d", ErrInvalidFormat, header.Version)
	}
	if header.KDF != KDFArgon2id {
		return nil, nil, fmt.Errorf("%w: unsupported kdf %q", ErrInvalidFormat, header.KDF)
	}
	if header.KDFTime < minKDFTime || header.KDFTime > maxKDFTime {
		return nil, nil, fmt.Errorf("%w: kdf_time %d out of range", ErrInvalidFormat, header.KDFTime)
	}
	if header.KDFMemoryKiB < minKDFMemoryKiB || header.KDFMemoryKiB > maxKDFMemoryKiB {
		return nil, nil, fmt.Errorf("%w: kdf_memory_kib %d out of range", ErrInvalidFormat, header.KDFMemoryKiB)
	}
	if header.KDFThreads < minKDFThreads || header.KDFThreads > maxKDFThreads {
		return nil, nil, fmt.Errorf("%w: kdf_threads %d out of range", ErrInvalidFormat, header.KDFThreads)
	}
	if header.ChunkSize < MinChunkSize || header.ChunkSize > MaxChunkSize {
		return nil, nil, fmt.Errorf("%w: chunk_size %d out of range", ErrInvalidFormat, header.ChunkSize)
	}

	salt, err := base64.StdEncoding.DecodeString(header.SaltB64)
	if err != nil || len(salt) != saltLen {
		return nil, nil, fmt.Errorf("%w: invalid salt", ErrInvalidFormat)
	}
	baseNonce, err := base64.StdEncoding.DecodeString(header.BaseNonceB64)
	if err != nil || len(baseNonce) != nonceLen {
		return nil, nil, fmt.Errorf("%w: invalid base nonce", ErrInvalidFormat)
	}
	return salt, baseNonce, nil
}

func newCipher(passphrase string, salt []byte, header Header) (cipher.AEAD, func(), error) {
	key := argon2.IDKey(
		[]byte(passphrase),
		salt,
		header.KDFTime,
		header.KDFMemoryKiB,
		header.KDFThreads,
		keyLen,
	)
	cleanup := func() {
		clear(key)
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		cleanup()
		return nil, nil, fmt.Errorf("backupcrypto: init cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		cleanup()
		return nil, nil, fmt.Errorf("backupcrypto: init gcm: %w", err)
	}
	return aead, cleanup, nil
}

func deriveChunkNonce(baseNonce []byte, chunkIndex uint64) [nonceLen]byte {
	var nonce [nonceLen]byte
	copy(nonce[:], baseNonce)
	var idxBuf [8]byte
	binary.BigEndian.PutUint64(idxBuf[:], chunkIndex)
	for i := range idxBuf {
		nonce[nonceLen-len(idxBuf)+i] ^= idxBuf[i]
	}
	return nonce
}

func appendChunkAAD(dst, headerRaw []byte, chunkIndex uint64, isFinal byte) []byte {
	out := dst[:0]
	needed := len(headerRaw) + 8 + 1
	if cap(out) < needed {
		out = make([]byte, 0, needed)
	}
	out = append(out, headerRaw...)
	out = binary.BigEndian.AppendUint64(out, chunkIndex)
	out = append(out, isFinal)
	return out
}

func writeChunk(
	dst io.Writer,
	aead cipher.AEAD,
	baseNonce []byte,
	headerRaw []byte,
	chunkIndex uint64,
	isFinal byte,
	plain []byte,
	aadBuf *[]byte,
	cipherBuf *[]byte,
	frameHeader *[frameHeaderLen]byte,
) error {
	nonce := deriveChunkNonce(baseNonce, chunkIndex)
	*aadBuf = appendChunkAAD(*aadBuf, headerRaw, chunkIndex, isFinal)
	sealed := aead.Seal((*cipherBuf)[:0], nonce[:], plain, *aadBuf)
	*cipherBuf = sealed

	binary.BigEndian.PutUint32(frameHeader[:headerLenSize], uint32(len(sealed)))
	frameHeader[headerLenSize] = isFinal
	if err := writeAll(dst, frameHeader[:]); err != nil {
		return err
	}
	return writeAll(dst, sealed)
}

func writeAll(dst io.Writer, data []byte) error {
	n, err := dst.Write(data)
	if err != nil {
		return err
	}
	if n != len(data) {
		return io.ErrShortWrite
	}
	return nil
}

func writeFileAtomic(dstPath string, fn func(w io.Writer) (Header, error)) (Header, error) {
	dir := filepath.Dir(dstPath)
	tmp, err := os.CreateTemp(dir, ".backupcrypto-*.tmp")
	if err != nil {
		return Header{}, err
	}
	tmpName := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpName)
		}
	}()

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return Header{}, err
	}

	header, err := fn(tmp)
	if err != nil {
		_ = tmp.Close()
		return Header{}, err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return Header{}, err
	}
	if err := tmp.Close(); err != nil {
		return Header{}, err
	}
	if err := os.Rename(tmpName, dstPath); err != nil {
		return Header{}, err
	}
	committed = true
	return header, nil
}
