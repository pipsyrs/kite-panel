// Package secure holds small crypto helpers: random tokens, hashing and AES-GCM sealing.
package secure

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
)

// Token returns n random bytes encoded as URL-safe base64.
func Token(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// Hash returns the hex SHA-256 of s; used to store tokens without keeping them in clear.
func Hash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func Equal(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// Sealer encrypts small secrets (e.g. TOTP seeds) at rest.
type Sealer struct {
	aead cipher.AEAD
	id   string
}

const keyFile = "secret.key"

// LoadSealer reads or creates a 32-byte key file with 0600 permissions.
func LoadSealer(dir string) (*Sealer, error) {
	path := filepath.Join(dir, keyFile)
	key, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		key = make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return nil, err
		}
		if err := os.WriteFile(path, key, 0o600); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	return newSealer(key)
}

func newSealer(key []byte) (*Sealer, error) {
	if len(key) != 32 {
		return nil, errors.New("secret.key must be 32 bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Sealer{aead: aead, id: Hash("kitepanel-key:" + string(key))[:16]}, nil
}

// ID names the key without giving it away.
func (s *Sealer) ID() string { return s.id }

// NextSealer writes a new key beside the current one. It is not used until UseNext.
func NextSealer(dir string) (*Sealer, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, keyFile+".new"), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	_, err = f.Write(key)
	if err := errors.Join(err, f.Sync(), f.Close()); err != nil {
		return nil, err
	}
	return newSealer(key)
}

// UseNext makes the key written by NextSealer the current one if it has this ID: the database
// names the key its values were encrypted with, so a rotation that was cut off is finished.
func UseNext(dir, id string) error {
	next := filepath.Join(dir, keyFile+".new")
	key, err := os.ReadFile(next)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if s, err := newSealer(key); err != nil || s.id != id {
		return os.Remove(next) // the database was not changed yet
	}
	return os.Rename(next, filepath.Join(dir, keyFile))
}

func (s *Sealer) Seal(plain string) string {
	nonce := make([]byte, s.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		panic(err)
	}
	return base64.StdEncoding.EncodeToString(s.aead.Seal(nonce, nonce, []byte(plain), nil))
}

func (s *Sealer) Open(sealed string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(sealed)
	if err != nil || len(raw) < s.aead.NonceSize() {
		return "", errors.New("invalid sealed value")
	}
	n := s.aead.NonceSize()
	out, err := s.aead.Open(nil, raw[:n], raw[n:], nil)
	return string(out), err
}
