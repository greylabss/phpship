// Package secret encrypts values at rest with the platform master key.
// Ciphertext is versioned ("v1:<base64 nonce|ciphertext>") so the scheme can
// rotate without silent misreads.
package secret

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
)

// Box encrypts and decrypts with one AES-256-GCM key.
type Box struct {
	aead cipher.AEAD
}

// New builds a Box from a 32-byte key.
func New(key []byte) (*Box, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("master key must be 32 bytes, got %d", len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Box{aead: aead}, nil
}

// FromHex builds a Box from 64 hex characters (32 bytes).
func FromHex(s string) (*Box, error) {
	key, err := hex.DecodeString(strings.TrimSpace(s))
	if err != nil {
		return nil, fmt.Errorf("bad master key hex: %v", err)
	}
	return New(key)
}

// Encrypt seals plaintext. The same value encrypts differently every time.
func (b *Box) Encrypt(plaintext string) (string, error) {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := b.aead.Seal(nonce, nonce, []byte(plaintext), nil)
	return "v1:" + base64.StdEncoding.EncodeToString(sealed), nil
}

// Decrypt opens ciphertext produced by Encrypt.
func (b *Box) Decrypt(ciphertext string) (string, error) {
	body, ok := strings.CutPrefix(ciphertext, "v1:")
	if !ok {
		return "", fmt.Errorf("unknown ciphertext version")
	}
	raw, err := base64.StdEncoding.DecodeString(body)
	if err != nil {
		return "", fmt.Errorf("bad ciphertext encoding: %v", err)
	}
	open, err := b.openRaw(raw)
	if err != nil {
		return "", err
	}
	return string(open), nil
}

// Seal encrypts arbitrary bytes (backup blobs). The output carries a
// version marker so future schemes fail loudly instead of misreading.
func (b *Box) Seal(plain []byte) ([]byte, error) {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	sealed := b.aead.Seal(nonce, nonce, plain, nil)
	out := make([]byte, 0, len(sealVersion)+len(sealed))
	out = append(out, sealVersion...)
	return append(out, sealed...), nil
}

var sealVersion = []byte("v1:")

// Open reverses Seal.
func (b *Box) Open(sealed []byte) ([]byte, error) {
	raw, ok := bytes.CutPrefix(sealed, sealVersion)
	if !ok {
		return nil, fmt.Errorf("unknown sealed version")
	}
	return b.openRaw(raw)
}

func (b *Box) openRaw(raw []byte) ([]byte, error) {
	if len(raw) < b.aead.NonceSize() {
		return nil, fmt.Errorf("ciphertext too short")
	}
	nonce, sealed := raw[:b.aead.NonceSize()], raw[b.aead.NonceSize():]
	open, err := b.aead.Open(nil, nonce, sealed, nil)
	if err != nil {
		return nil, fmt.Errorf("cannot decrypt (wrong key or tampered data)")
	}
	return open, nil
}
