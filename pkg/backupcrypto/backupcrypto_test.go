package backupcrypto

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const testPassphrase = "correct-horse-battery-staple"

func testOptions(scope string, schemaVersion int) Options {
	return Options{
		Scope:         scope,
		SchemaVersion: schemaVersion,
		CreatedAt:     time.Date(2026, 12, 29, 16, 0, 0, 0, time.UTC),
		ChunkSize:     4096,
		KDFTime:       1,
		KDFMemoryKiB:  minKDFMemoryKiB,
		KDFThreads:    1,
	}
}

type frameSpan struct {
	offset      int
	cipherStart int
	totalLen    int
	isFinal     byte
}

func parseContainerLayout(t *testing.T, data []byte) (int, int, []frameSpan) {
	t.Helper()
	if len(data) < len(Magic)+headerLenSize {
		t.Fatalf("container too short: %d", len(data))
	}
	if string(data[:len(Magic)]) != Magic {
		t.Fatalf("unexpected magic: %q", data[:len(Magic)])
	}
	headerLen := int(binary.BigEndian.Uint32(data[len(Magic) : len(Magic)+headerLenSize]))
	headerStart := len(Magic) + headerLenSize
	headerEnd := headerStart + headerLen
	if headerEnd > len(data) {
		t.Fatalf("header exceeds container: %d > %d", headerEnd, len(data))
	}

	pos := headerEnd
	var frames []frameSpan
	for pos < len(data) {
		if pos+frameHeaderLen > len(data) {
			t.Fatalf("truncated frame header at %d", pos)
		}
		frameLen := int(binary.BigEndian.Uint32(data[pos : pos+headerLenSize]))
		isFinal := data[pos+headerLenSize]
		totalLen := frameHeaderLen + frameLen
		if pos+totalLen > len(data) {
			t.Fatalf("truncated frame payload at %d", pos)
		}
		frames = append(frames, frameSpan{
			offset:      pos,
			cipherStart: pos + frameHeaderLen,
			totalLen:    totalLen,
			isFinal:     isFinal,
		})
		pos += totalLen
	}
	return headerStart, headerEnd, frames
}

func encryptTestBytes(t *testing.T, plaintext []byte, opts Options) ([]byte, Header) {
	t.Helper()
	var buf bytes.Buffer
	header, err := EncryptStream(&buf, bytes.NewReader(plaintext), testPassphrase, opts)
	if err != nil {
		t.Fatalf("EncryptStream failed: %v", err)
	}
	return buf.Bytes(), header
}

func makePatternBytes(n int) []byte {
	out := make([]byte, n)
	for i := range out {
		out[i] = byte((i*31 + 17) & 0xff)
	}
	return out
}

func TestRoundTripBoundaries(t *testing.T) {
	opts := testOptions("memory", 4)
	cases := []struct {
		name           string
		size           int
		expectedFrames int
	}{
		{name: "empty", size: 0, expectedFrames: 1},
		{name: "single_byte", size: 1, expectedFrames: 1},
		{name: "exact_chunk", size: opts.ChunkSize, expectedFrames: 1},
		{name: "chunk_plus_one", size: opts.ChunkSize + 1, expectedFrames: 2},
		{name: "two_chunks_exact", size: opts.ChunkSize * 2, expectedFrames: 2},
		{name: "multi_chunk", size: opts.ChunkSize*2 + 123, expectedFrames: 3},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plaintext := makePatternBytes(tc.size)
			encrypted, encHeader := encryptTestBytes(t, plaintext, opts)

			_, _, frames := parseContainerLayout(t, encrypted)
			if len(frames) != tc.expectedFrames {
				t.Fatalf("frame count mismatch: got %d, want %d", len(frames), tc.expectedFrames)
			}
			for i, frame := range frames {
				wantFinal := chunkFlagMiddle
				if i == len(frames)-1 {
					wantFinal = chunkFlagFinal
				}
				if frame.isFinal != wantFinal {
					t.Fatalf("frame %d final flag: got %#x, want %#x", i, frame.isFinal, wantFinal)
				}
			}

			var out bytes.Buffer
			decHeader, err := DecryptStream(&out, bytes.NewReader(encrypted), testPassphrase)
			if err != nil {
				t.Fatalf("DecryptStream failed: %v", err)
			}
			if decHeader != encHeader {
				t.Fatalf("header mismatch: got %+v, want %+v", decHeader, encHeader)
			}
			if !bytes.Equal(out.Bytes(), plaintext) {
				t.Fatalf("plaintext mismatch: got len %d, want len %d", out.Len(), len(plaintext))
			}
		})
	}
}

func TestInspectHeaderWithoutPassphrase(t *testing.T) {
	opts := testOptions("full", 4)
	encrypted, encHeader := encryptTestBytes(t, makePatternBytes(128), opts)

	inspected, err := InspectHeader(bytes.NewReader(encrypted))
	if err != nil {
		t.Fatalf("InspectHeader failed: %v", err)
	}
	if inspected != encHeader {
		t.Fatalf("inspected header mismatch: got %+v, want %+v", inspected, encHeader)
	}
	if inspected.Scope != "full" || inspected.SchemaVersion != 4 || inspected.KDF != KDFArgon2id {
		t.Fatalf("unexpected metadata: %+v", inspected)
	}
	if inspected.Version != FormatVersion || inspected.CreatedAt != "2026-12-29T16:00:00Z" {
		t.Fatalf("unexpected version/timestamp: %+v", inspected)
	}
}

func TestPassphraseRequired(t *testing.T) {
	var buf bytes.Buffer
	if _, err := EncryptStream(&buf, bytes.NewReader([]byte("x")), "", testOptions("memory", 4)); !errors.Is(
		err,
		ErrPassphraseRequired,
	) {
		t.Fatalf("EncryptStream empty passphrase error: got %v, want %v", err, ErrPassphraseRequired)
	}
	if _, err := DecryptStream(&buf, bytes.NewReader([]byte("x")), ""); !errors.Is(err, ErrPassphraseRequired) {
		t.Fatalf("DecryptStream empty passphrase error: got %v, want %v", err, ErrPassphraseRequired)
	}

	dir := t.TempDir()
	src := filepath.Join(dir, "in.tar.gz")
	dst := filepath.Join(dir, "out"+EncryptedExt)
	if err := os.WriteFile(src, []byte("data"), 0o600); err != nil {
		t.Fatalf("write src: %v", err)
	}
	if _, err := EncryptFile(src, dst, "", testOptions("memory", 4)); !errors.Is(err, ErrPassphraseRequired) {
		t.Fatalf("EncryptFile empty passphrase error: got %v, want %v", err, ErrPassphraseRequired)
	}
	if _, err := DecryptFile(src, dst, ""); !errors.Is(err, ErrPassphraseRequired) {
		t.Fatalf("DecryptFile empty passphrase error: got %v, want %v", err, ErrPassphraseRequired)
	}
}

func TestDecryptRejectsWrongPassphraseAndDoesNotLeakPlaintext(t *testing.T) {
	encrypted, _ := encryptTestBytes(t, makePatternBytes(500), testOptions("memory", 4))
	var out bytes.Buffer
	if _, err := DecryptStream(
		&out,
		bytes.NewReader(encrypted),
		"wrong-passphrase",
	); !errors.Is(
		err,
		ErrDecryptFailed,
	) {
		t.Fatalf("wrong passphrase error: got %v, want %v", err, ErrDecryptFailed)
	}
	if out.Len() != 0 {
		t.Fatalf("expected no output on wrong passphrase, got %d bytes", out.Len())
	}
}

func TestDecryptRejectsTamperedHeader(t *testing.T) {
	encrypted, _ := encryptTestBytes(t, makePatternBytes(512), testOptions("memory", 4))
	headerStart, headerEnd, _ := parseContainerLayout(t, encrypted)

	tampered := append([]byte(nil), encrypted...)
	idx := bytes.Index(tampered[headerStart:headerEnd], []byte(`"scope":"memory"`))
	if idx < 0 {
		t.Fatalf("scope field not found in header: %s", tampered[headerStart:headerEnd])
	}
	tampered[headerStart+idx+len(`"scope":"`)] = 'x'

	var out bytes.Buffer
	if _, err := DecryptStream(&out, bytes.NewReader(tampered), testPassphrase); !errors.Is(err, ErrDecryptFailed) {
		t.Fatalf("tampered header error: got %v, want %v", err, ErrDecryptFailed)
	}
	if out.Len() != 0 {
		t.Fatalf("expected no output on tampered header, got %d bytes", out.Len())
	}
}

func TestDecryptRejectsTamperedCiphertext(t *testing.T) {
	encrypted, _ := encryptTestBytes(t, makePatternBytes(512), testOptions("memory", 4))
	_, _, frames := parseContainerLayout(t, encrypted)

	tampered := append([]byte(nil), encrypted...)
	tampered[frames[0].cipherStart+10] ^= 0x01

	var out bytes.Buffer
	if _, err := DecryptStream(&out, bytes.NewReader(tampered), testPassphrase); !errors.Is(err, ErrDecryptFailed) {
		t.Fatalf("tampered ciphertext error: got %v, want %v", err, ErrDecryptFailed)
	}
	if out.Len() != 0 {
		t.Fatalf("expected no output on tampered ciphertext, got %d bytes", out.Len())
	}
}

func TestDecryptRejectsTruncationAndMissingFinalChunk(t *testing.T) {
	opts := testOptions("memory", 4)
	encrypted, _ := encryptTestBytes(t, makePatternBytes(opts.ChunkSize*2+123), opts)
	_, _, frames := parseContainerLayout(t, encrypted)
	if len(frames) != 3 {
		t.Fatalf("expected 3 frames, got %d", len(frames))
	}

	truncated := encrypted[:len(encrypted)-1]
	var outTrunc bytes.Buffer
	if _, err := DecryptStream(&outTrunc, bytes.NewReader(truncated), testPassphrase); !errors.Is(
		err,
		ErrDecryptFailed,
	) {
		t.Fatalf("truncated final frame error: got %v, want %v", err, ErrDecryptFailed)
	}

	missingFinal := encrypted[:frames[2].offset]
	var outMissing bytes.Buffer
	if _, err := DecryptStream(&outMissing, bytes.NewReader(missingFinal), testPassphrase); !errors.Is(
		err,
		ErrDecryptFailed,
	) {
		t.Fatalf("missing final frame error: got %v, want %v", err, ErrDecryptFailed)
	}
}

func TestDecryptRejectsSwappedChunks(t *testing.T) {
	opts := testOptions("memory", 4)
	encrypted, _ := encryptTestBytes(t, makePatternBytes(opts.ChunkSize*2+123), opts)
	_, _, frames := parseContainerLayout(t, encrypted)
	if len(frames) != 3 || frames[0].totalLen != frames[1].totalLen {
		t.Fatalf("unexpected frame layout: %+v", frames)
	}

	swapped := append([]byte(nil), encrypted...)
	first := append([]byte(nil), encrypted[frames[0].offset:frames[0].offset+frames[0].totalLen]...)
	second := append([]byte(nil), encrypted[frames[1].offset:frames[1].offset+frames[1].totalLen]...)
	copy(swapped[frames[0].offset:], second)
	copy(swapped[frames[1].offset:], first)

	var out bytes.Buffer
	if _, err := DecryptStream(&out, bytes.NewReader(swapped), testPassphrase); !errors.Is(err, ErrDecryptFailed) {
		t.Fatalf("swapped chunks error: got %v, want %v", err, ErrDecryptFailed)
	}
	if out.Len() != 0 {
		t.Fatalf("expected no output when chunk 0 fails auth, got %d bytes", out.Len())
	}
}

func TestDecryptRejectsTrailingGarbage(t *testing.T) {
	encrypted, _ := encryptTestBytes(t, makePatternBytes(256), testOptions("memory", 4))
	withGarbage := append(append([]byte(nil), encrypted...), 0xde, 0xad)

	var out bytes.Buffer
	_, err := DecryptStream(&out, bytes.NewReader(withGarbage), testPassphrase)
	if !errors.Is(err, ErrInvalidFormat) && !errors.Is(err, ErrDecryptFailed) {
		t.Fatalf("trailing garbage error: got %v, want ErrInvalidFormat or ErrDecryptFailed", err)
	}
}

func TestRejectsMaliciousHeaderParameters(t *testing.T) {
	salt := make([]byte, saltLen)
	nonce := make([]byte, nonceLen)
	if _, err := rand.Read(salt); err != nil {
		t.Fatalf("rand salt: %v", err)
	}
	if _, err := rand.Read(nonce); err != nil {
		t.Fatalf("rand nonce: %v", err)
	}

	badHeader := Header{
		Version:      FormatVersion,
		Scope:        "memory",
		KDF:          KDFArgon2id,
		KDFTime:      1,
		KDFMemoryKiB: maxKDFMemoryKiB + 1,
		KDFThreads:   1,
		SaltB64:      base64.StdEncoding.EncodeToString(salt),
		BaseNonceB64: base64.StdEncoding.EncodeToString(nonce),
		ChunkSize:    DefaultChunkSize,
	}
	raw, err := json.Marshal(badHeader)
	if err != nil {
		t.Fatalf("marshal bad header: %v", err)
	}

	var hugeMem bytes.Buffer
	hugeMem.WriteString(Magic)
	var lenBuf [headerLenSize]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(raw)))
	hugeMem.Write(lenBuf[:])
	hugeMem.Write(raw)

	if _, err := InspectHeader(bytes.NewReader(hugeMem.Bytes())); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("InspectHeader huge kdf_memory_kib error: got %v, want %v", err, ErrInvalidFormat)
	}
	var out bytes.Buffer
	if _, err := DecryptStream(&out, bytes.NewReader(hugeMem.Bytes()), testPassphrase); !errors.Is(
		err,
		ErrInvalidFormat,
	) {
		t.Fatalf("DecryptStream huge kdf_memory_kib error: got %v, want %v", err, ErrInvalidFormat)
	}

	var hugeLen bytes.Buffer
	hugeLen.WriteString(Magic)
	binary.BigEndian.PutUint32(lenBuf[:], uint32(MaxHeaderLen+1))
	hugeLen.Write(lenBuf[:])

	if _, err := InspectHeader(bytes.NewReader(hugeLen.Bytes())); !errors.Is(err, ErrInvalidFormat) {
		t.Fatalf("InspectHeader huge headerLen error: got %v, want %v", err, ErrInvalidFormat)
	}
	if _, err := DecryptStream(&out, bytes.NewReader(hugeLen.Bytes()), testPassphrase); !errors.Is(
		err,
		ErrInvalidFormat,
	) {
		t.Fatalf("DecryptStream huge headerLen error: got %v, want %v", err, ErrInvalidFormat)
	}
}

func TestIsEncryptedNameAndFile(t *testing.T) {
	if !IsEncryptedName("backup.tar.gz.enc") || !IsEncryptedName("BACKUP.TAR.GZ.ENC") {
		t.Fatalf("expected encrypted names to match case-insensitively")
	}
	if IsEncryptedName("backup.tar.gz") {
		t.Fatalf("expected plain archive name not to match")
	}

	dir := t.TempDir()
	plainPath := filepath.Join(dir, "plain.tar.gz")
	encPath := filepath.Join(dir, "archive"+EncryptedExt)
	shortPath := filepath.Join(dir, "short")

	if err := os.WriteFile(plainPath, makePatternBytes(64), 0o600); err != nil {
		t.Fatalf("write plain: %v", err)
	}
	if err := os.WriteFile(shortPath, []byte("abc"), 0o600); err != nil {
		t.Fatalf("write short: %v", err)
	}
	if _, err := EncryptFile(plainPath, encPath, testPassphrase, testOptions("memory", 4)); err != nil {
		t.Fatalf("EncryptFile failed: %v", err)
	}

	ok, err := IsEncryptedFile(encPath)
	if err != nil || !ok {
		t.Fatalf("IsEncryptedFile(encPath) = (%v, %v), want (true, nil)", ok, err)
	}
	ok, err = IsEncryptedFile(plainPath)
	if err != nil || ok {
		t.Fatalf("IsEncryptedFile(plainPath) = (%v, %v), want (false, nil)", ok, err)
	}
	ok, err = IsEncryptedFile(shortPath)
	if err != nil || ok {
		t.Fatalf("IsEncryptedFile(shortPath) = (%v, %v), want (false, nil)", ok, err)
	}
}

func TestEncryptDecryptFilePermissionsAndCleanup(t *testing.T) {
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "source.tar.gz")
	encPath := filepath.Join(dir, "backup"+EncryptedExt)
	decDir := filepath.Join(dir, "out")
	if err := os.Mkdir(decDir, 0o700); err != nil {
		t.Fatalf("mkdir decDir: %v", err)
	}
	decPath := filepath.Join(decDir, "restored.tar.gz")

	plaintext := makePatternBytes(4096*2 + 77)
	if err := os.WriteFile(srcPath, plaintext, 0o644); err != nil {
		t.Fatalf("write src: %v", err)
	}

	encHeader, err := EncryptFile(srcPath, encPath, testPassphrase, testOptions("full", 4))
	if err != nil {
		t.Fatalf("EncryptFile failed: %v", err)
	}
	encInfo, err := os.Stat(encPath)
	if err != nil {
		t.Fatalf("stat encPath: %v", err)
	}
	if encInfo.Mode().Perm() != 0o600 {
		t.Fatalf("encPath mode: got %o, want 0600", encInfo.Mode().Perm())
	}

	inspected, err := InspectHeaderFile(encPath)
	if err != nil {
		t.Fatalf("InspectHeaderFile failed: %v", err)
	}
	if inspected != encHeader {
		t.Fatalf("InspectHeaderFile mismatch: got %+v, want %+v", inspected, encHeader)
	}

	// Failed decrypt must not leave destination or temporary files behind.
	if _, err := DecryptFile(encPath, decPath, "wrong-passphrase"); !errors.Is(err, ErrDecryptFailed) {
		t.Fatalf("DecryptFile wrong passphrase error: got %v, want %v", err, ErrDecryptFailed)
	}
	entries, err := os.ReadDir(decDir)
	if err != nil {
		t.Fatalf("readdir decDir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected decDir to stay clean after failure, got %d entries", len(entries))
	}

	// Successful decrypt must atomically create mode 0600 file with exact plaintext.
	decHeader, err := DecryptFile(encPath, decPath, testPassphrase)
	if err != nil {
		t.Fatalf("DecryptFile failed: %v", err)
	}
	if decHeader != encHeader {
		t.Fatalf("decHeader mismatch: got %+v, want %+v", decHeader, encHeader)
	}
	decInfo, err := os.Stat(decPath)
	if err != nil {
		t.Fatalf("stat decPath: %v", err)
	}
	if decInfo.Mode().Perm() != 0o600 {
		t.Fatalf("decPath mode: got %o, want 0600", decInfo.Mode().Perm())
	}
	got, err := os.ReadFile(decPath)
	if err != nil {
		t.Fatalf("read decPath: %v", err)
	}
	if !bytes.Equal(got, plaintext) {
		t.Fatalf("restored plaintext mismatch: got len %d, want len %d", len(got), len(plaintext))
	}
}
