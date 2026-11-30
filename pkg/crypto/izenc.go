package crypto

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

const (
	Magic             = "IZENC1"
	HeaderLen         = 48
	FormatVersion     = 1
	DefaultIterations = 600000
	DefaultChunkSize  = 4 * 1024 * 1024 // 4 MiB plaintext chunks (matches web IzCrypto)
	MinIterations     = 100000
	MaxIterations     = 5000000
	MinPassphraseLen  = 6
)

var passphraseAlphabet = []byte("23456789abcdefghjkmnpqrstuvwxyz")

// GeneratePassphrase produces a 4x5-character high-entropy passphrase matching the web app.
func GeneratePassphrase() (string, error) {
	buf := make([]byte, 20)
	if _, err := io.ReadFull(rand.Reader, buf); err != nil {
		return "", err
	}
	groups := make([]string, 4)
	for g := 0; g < 4; g++ {
		part := make([]byte, 5)
		for c := 0; c < 5; c++ {
			part[c] = passphraseAlphabet[int(buf[g*5+c])%len(passphraseAlphabet)]
		}
		groups[g] = string(part)
	}
	return strings.Join(groups, "-"), nil
}

func buildIV(baseIV []byte, chunkIndex uint32) []byte {
	iv := make([]byte, 12)
	copy(iv[0:8], baseIV)
	binary.BigEndian.PutUint32(iv[8:12], chunkIndex)
	return iv
}

func buildAAD(header []byte, chunkIndex uint32, isFinal bool) []byte {
	aad := make([]byte, HeaderLen+5)
	copy(aad[0:HeaderLen], header)
	binary.BigEndian.PutUint32(aad[HeaderLen:HeaderLen+4], chunkIndex)
	if isFinal {
		aad[HeaderLen+4] = 1
	} else {
		aad[HeaderLen+4] = 0
	}
	return aad
}

// EncryptFile encrypts srcPath into dstPath using the browser-compatible IZENC1 format.
func EncryptFile(srcPath, dstPath, passphrase string) error {
	return EncryptFileWithOptions(srcPath, dstPath, passphrase, DefaultIterations, DefaultChunkSize)
}

// EncryptFileWithOptions allows custom PBKDF2 iterations and chunk size (useful for tests).
func EncryptFileWithOptions(srcPath, dstPath, passphrase string, iterations, chunkSize uint32) error {
	if len(passphrase) < MinPassphraseLen {
		return fmt.Errorf("passphrase must be at least %d characters", MinPassphraseLen)
	}

	in, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer in.Close()

	stat, err := in.Stat()
	if err != nil {
		return err
	}
	origSize := uint64(stat.Size())

	out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	defer out.Close()

	if err := EncryptStream(in, out, origSize, passphrase, iterations, chunkSize); err != nil {
		out.Close()
		os.Remove(dstPath)
		return err
	}
	return out.Close()
}

// EncryptStream encrypts exactly origSize bytes from r into w using IZENC1.
func EncryptStream(r io.Reader, w io.Writer, origSize uint64, passphrase string, iterations, chunkSize uint32) error {
	if len(passphrase) < MinPassphraseLen {
		return fmt.Errorf("passphrase must be at least %d characters", MinPassphraseLen)
	}
	if chunkSize == 0 {
		chunkSize = DefaultChunkSize
	}
	if iterations == 0 {
		iterations = DefaultIterations
	}

	salt := make([]byte, 16)
	baseIV := make([]byte, 8)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return err
	}
	if _, err := io.ReadFull(rand.Reader, baseIV); err != nil {
		return err
	}

	header := make([]byte, HeaderLen)
	copy(header[0:6], Magic)
	header[6] = FormatVersion
	header[7] = 0
	binary.BigEndian.PutUint32(header[8:12], iterations)
	copy(header[12:28], salt)
	copy(header[28:36], baseIV)
	binary.BigEndian.PutUint32(header[36:40], chunkSize)
	binary.BigEndian.PutUint64(header[40:48], origSize)

	key, err := pbkdf2.Key(sha256.New, passphrase, salt, int(iterations), 32)
	if err != nil {
		return fmt.Errorf("key derivation failed: %w", err)
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}

	if _, err := w.Write(header); err != nil {
		return err
	}

	totalChunks := uint64(1)
	if origSize > 0 {
		totalChunks = (origSize + uint64(chunkSize) - 1) / uint64(chunkSize)
	}

	buf := make([]byte, chunkSize)
	var lenBuf [4]byte

	for i := uint64(0); i < totalChunks; i++ {
		want := uint64(chunkSize)
		remaining := origSize - i*uint64(chunkSize)
		if remaining < want {
			want = remaining
		}

		plain := buf[:0]
		if want > 0 {
			plain = buf[:want]
			if _, err := io.ReadFull(r, plain); err != nil {
				return fmt.Errorf("reading chunk %d: %w", i, err)
			}
		}

		isFinal := i == totalChunks-1
		iv := buildIV(baseIV, uint32(i))
		aad := buildAAD(header, uint32(i), isFinal)
		ct := gcm.Seal(nil, iv, plain, aad)

		binary.BigEndian.PutUint32(lenBuf[:], uint32(len(ct)))
		if _, err := w.Write(lenBuf[:]); err != nil {
			return err
		}
		if _, err := w.Write(ct); err != nil {
			return err
		}
	}

	return nil
}

// DecryptFile decrypts an IZENC1 archive at srcPath into dstPath.
func DecryptFile(srcPath, dstPath, passphrase string) error {
	in, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	defer out.Close()

	if err := DecryptStream(in, out, passphrase); err != nil {
		out.Close()
		os.Remove(dstPath)
		return err
	}
	return out.Close()
}

// DecryptStream decrypts an IZENC1 stream from r into w.
func DecryptStream(r io.Reader, w io.Writer, passphrase string) error {
	if passphrase == "" {
		return errors.New("passphrase is required")
	}

	header := make([]byte, HeaderLen)
	if _, err := io.ReadFull(r, header); err != nil {
		return fmt.Errorf("invalid or truncated IZENC1 header: %w", err)
	}
	if !bytes.Equal(header[0:6], []byte(Magic)) {
		return errors.New("unrecognized encryption header (expected IZENC1)")
	}
	if header[6] != FormatVersion {
		return fmt.Errorf("unsupported IZENC1 version %d", header[6])
	}

	iterations := binary.BigEndian.Uint32(header[8:12])
	if iterations < MinIterations || iterations > MaxIterations {
		return fmt.Errorf("invalid PBKDF2 iteration count: %d", iterations)
	}
	salt := header[12:28]
	baseIV := header[28:36]
	chunkSize := binary.BigEndian.Uint32(header[36:40])
	origSize := binary.BigEndian.Uint64(header[40:48])

	if chunkSize == 0 || chunkSize > 64*1024*1024 {
		return fmt.Errorf("invalid chunk size: %d", chunkSize)
	}

	key, err := pbkdf2.Key(sha256.New, passphrase, salt, int(iterations), 32)
	if err != nil {
		return fmt.Errorf("key derivation failed: %w", err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}

	totalChunks := uint64(1)
	if origSize > 0 {
		totalChunks = (origSize + uint64(chunkSize) - 1) / uint64(chunkSize)
	}

	var lenBuf [4]byte
	var written uint64

	for i := uint64(0); i < totalChunks; i++ {
		if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
			return fmt.Errorf("truncated archive at chunk %d: %w", i, err)
		}
		ctLen := binary.BigEndian.Uint32(lenBuf[:])
		if ctLen < uint32(gcm.Overhead()) || ctLen > chunkSize+uint32(gcm.Overhead())+1024 {
			return fmt.Errorf("corrupt chunk length %d at chunk %d", ctLen, i)
		}

		ct := make([]byte, ctLen)
		if _, err := io.ReadFull(r, ct); err != nil {
			return fmt.Errorf("truncated chunk %d payload: %w", i, err)
		}

		isFinal := i == totalChunks-1
		iv := buildIV(baseIV, uint32(i))
		aad := buildAAD(header, uint32(i), isFinal)

		plain, err := gcm.Open(nil, iv, ct, aad)
		if err != nil {
			return errors.New("decryption failed: incorrect passphrase or corrupted file")
		}

		if len(plain) > 0 {
			if _, err := w.Write(plain); err != nil {
				return err
			}
			written += uint64(len(plain))
		}
	}

	if written != origSize {
		return fmt.Errorf("decrypted size mismatch: got %d, expected %d", written, origSize)
	}

	return nil
}
