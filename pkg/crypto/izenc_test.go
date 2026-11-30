package crypto

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGeneratePassphrase(t *testing.T) {
	p, err := GeneratePassphrase()
	if err != nil {
		t.Fatalf("GeneratePassphrase failed: %v", err)
	}
	parts := strings.Split(p, "-")
	if len(parts) != 4 {
		t.Fatalf("expected 4 groups, got %q", p)
	}
	for _, g := range parts {
		if len(g) != 5 {
			t.Fatalf("expected 5-char group, got %q", g)
		}
	}
}

func TestEncryptDecryptRoundTripMultiChunk(t *testing.T) {
	tmp := t.TempDir()
	src := filepath.Join(tmp, "sample.bin")
	enc := filepath.Join(tmp, "sample.bin.izenc")
	dec := filepath.Join(tmp, "sample.dec.bin")

	// 150 KB across multiple 32 KB chunks
	payload := bytes.Repeat([]byte("izerop-zero-knowledge-e2ee-test!"), 4800)
	if err := os.WriteFile(src, payload, 0600); err != nil {
		t.Fatal(err)
	}

	pass := "correct-horse-battery-staple"
	if err := EncryptFileWithOptions(src, enc, pass, MinIterations, 32*1024); err != nil {
		t.Fatalf("EncryptFileWithOptions failed: %v", err)
	}

	rawEnc, err := os.ReadFile(enc)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(rawEnc, []byte(Magic)) {
		t.Fatalf("expected IZENC1 magic prefix, got %q", rawEnc[:6])
	}

	// Wrong passphrase fails cleanly
	if err := DecryptFile(enc, dec, "wrong-passphrase"); err == nil {
		t.Fatal("expected decryption failure with wrong passphrase")
	}

	// Correct passphrase restores exact bytes
	if err := DecryptFile(enc, dec, pass); err != nil {
		t.Fatalf("DecryptFile failed: %v", err)
	}
	got, err := os.ReadFile(dec)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(payload, got) {
		t.Fatalf("roundtrip mismatch: got %d bytes, want %d", len(got), len(payload))
	}

	// Tampering with ciphertext fails authentication
	tampered := append([]byte(nil), rawEnc...)
	tampered[len(tampered)-1] ^= 0xff
	tamperedPath := filepath.Join(tmp, "tampered.izenc")
	_ = os.WriteFile(tamperedPath, tampered, 0600)
	if err := DecryptFile(tamperedPath, dec, pass); err == nil {
		t.Fatal("expected authentication error on tampered ciphertext")
	}
}

func TestEncryptDecryptEmptyFile(t *testing.T) {
	tmp := t.TempDir()
	src := filepath.Join(tmp, "empty.txt")
	enc := filepath.Join(tmp, "empty.txt.izenc")
	dec := filepath.Join(tmp, "empty.dec.txt")

	if err := os.WriteFile(src, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := EncryptFileWithOptions(src, enc, "secret123", MinIterations, 32*1024); err != nil {
		t.Fatalf("Encrypt empty file failed: %v", err)
	}
	if err := DecryptFile(enc, dec, "secret123"); err != nil {
		t.Fatalf("Decrypt empty file failed: %v", err)
	}
	got, _ := os.ReadFile(dec)
	if len(got) != 0 {
		t.Fatalf("expected 0 bytes, got %d", len(got))
	}
}
