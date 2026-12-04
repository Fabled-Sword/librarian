// Package secret keeps the credentials Librarian holds for other services
// sealed in the database: each reader's Hardcover sign-in, the metadata
// providers' API keys and the mail server's password. A copy of the database
// alone, such as a dump or a backup of it, does not give them away.
//
// The key is a file the server writes into its data directory on its first
// start (KeyFile), never into the database. Each kind of credential is sealed
// under its own key derived from it, with AES-256-GCM, and bound to the row it
// is stored on. So a sealed value copied onto another row, or read as another
// kind of credential, does not open.
//
// Losing the key file loses only these credentials: their stored values stop
// opening. Readers link Hardcover again, and an administrator enters the API
// keys and the mail password again.
package secret

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// KeyFile is the key's name in the data directory.
const KeyFile = "secret.key"

const (
	keySize = 32
	// prefix marks the sealed form and versions it, so a later cipher can be
	// told apart from this one.
	prefix = "v1."
)

var (
	// ErrNoKey is a server without a key: nothing can be sealed or opened.
	ErrNoKey = errors.New("secret: this server has no key")
	// ErrUnreadable is a stored value this key did not seal for this row and
	// this kind of credential, or one that was never sealed at all.
	ErrUnreadable = errors.New("secret: the stored value does not open with this server's key")
)

var b64 = base64.RawStdEncoding

// LoadKey is the key in dir, made on the first start.
func LoadKey(dir string) ([]byte, error) {
	path := filepath.Join(dir, KeyFile)
	key, err := readKey(path)
	if !errors.Is(err, fs.ErrNotExist) {
		return key, err
	}
	if err := writeKey(path); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	// Read back whatever is there now, so two servers starting at once on one
	// directory both use the key that was written first.
	return readKey(path)
}

func readKey(path string) ([]byte, error) {
	key, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("secret: read the key: %w", err)
	}
	if len(key) != keySize {
		return nil, fmt.Errorf("secret: %s holds %d bytes, not a %d-byte key", path, len(key), keySize)
	}
	return key, nil
}

// writeKey makes a new key at path, never over an existing one. The key is
// written to a temporary file and linked into place, and the link fails if
// the name is taken. So a crash leaves no key or a whole one, never a part.
func writeKey(path string) error {
	key := make([]byte, keySize)
	if _, err := rand.Read(key); err != nil {
		return fmt.Errorf("secret: make the key: %w", err)
	}
	// CreateTemp makes the file readable by this user alone.
	tmp, err := os.CreateTemp(filepath.Dir(path), KeyFile+".*")
	if err != nil {
		return fmt.Errorf("secret: make the key: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(key); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("secret: write the key: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("secret: write the key: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("secret: write the key: %w", err)
	}
	if err := os.Link(tmp.Name(), path); err != nil {
		return fmt.Errorf("secret: keep the key: %w", err)
	}
	return nil
}

// Box seals and opens one kind of credential.
//
// A nil Box seals nothing: values are stored and read as they are. The server
// always builds one (NewKeys in cmd/fabledlibrarian); a package's tests that
// are not about sealing leave it out.
type Box struct {
	aead cipher.AEAD
}

// NewBox is the sealing for one kind of credential, under its own key derived
// from master, so a value sealed as one kind never opens as another. An empty
// master gives a Box that refuses every value with ErrNoKey, so a server whose
// key could not be read still starts and serves the library.
func NewBox(master []byte, purpose string) (*Box, error) {
	if len(master) == 0 {
		return &Box{}, nil
	}
	key, err := hkdf.Key(sha256.New, master, nil, "fabledlibrarian/"+purpose, keySize)
	if err != nil {
		return nil, fmt.Errorf("secret: derive the %s key: %w", purpose, err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("secret: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("secret: %w", err)
	}
	return &Box{aead: aead}, nil
}

// Seal is plain as it is stored, bound to owner: the row it is stored on. An
// empty value stays empty, because "not set" is not a secret and the screens
// that say whether a credential is set read the stored value's emptiness.
func (b *Box) Seal(plain, owner string) (string, error) {
	if b == nil || plain == "" {
		return plain, nil
	}
	if b.aead == nil {
		return "", ErrNoKey
	}
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("secret: nonce: %w", err)
	}
	return prefix + b64.EncodeToString(b.aead.Seal(nonce, nonce, []byte(plain), []byte(owner))), nil
}

// Open is a stored value as it was before Seal, for the same owner.
func (b *Box) Open(stored, owner string) (string, error) {
	if b == nil || stored == "" {
		return stored, nil
	}
	if b.aead == nil {
		return "", ErrNoKey
	}
	raw, ok := strings.CutPrefix(stored, prefix)
	if !ok {
		return "", ErrUnreadable
	}
	data, err := b64.DecodeString(raw)
	n := b.aead.NonceSize()
	if err != nil || len(data) < n {
		return "", ErrUnreadable
	}
	plain, err := b.aead.Open(nil, data[:n], data[n:], []byte(owner))
	if err != nil {
		return "", ErrUnreadable
	}
	return string(plain), nil
}

// Keyed says the Box can seal: false for one made without a key.
func (b *Box) Keyed() bool { return b != nil && b.aead != nil }

// Sealed says whether a stored value is in the sealed form. The pass at start
// that seals values stored before sealing existed seals those it is false for.
func Sealed(stored string) bool { return strings.HasPrefix(stored, prefix) }

// Keys is a Box for each kind of credential, all from one master key.
type Keys struct {
	// Hardcover is a reader's Hardcover token pair (SealHardcover).
	Hardcover *Box
	// Providers is a metadata provider's API key; the owner is the provider's code.
	Providers *Box
	// Settings is a setting marked Secret; the owner is the setting's key.
	Settings *Box
}

// NewKeys is every Box, from the key LoadKey read. A nil or empty master gives
// Boxes that refuse every value (NewBox).
func NewKeys(master []byte) (Keys, error) {
	var k Keys
	var err error
	if k.Hardcover, err = NewBox(master, "hardcover-tokens"); err != nil {
		return Keys{}, err
	}
	if k.Providers, err = NewBox(master, "provider-api-keys"); err != nil {
		return Keys{}, err
	}
	if k.Settings, err = NewBox(master, "settings"); err != nil {
		return Keys{}, err
	}
	return k, nil
}

// SealHardcover is a reader's token pair as it is stored. Each token is bound
// to the reader (their user id) and to which of the two it is, so the access
// token cannot be read back as the refresh token or as another reader's.
func (k Keys) SealHardcover(user, access, refresh string) (string, string, error) {
	a, err := k.Hardcover.Seal(access, user+"/access")
	if err != nil {
		return "", "", err
	}
	r, err := k.Hardcover.Seal(refresh, user+"/refresh")
	if err != nil {
		return "", "", err
	}
	return a, r, nil
}

// OpenHardcover is a stored token pair as Hardcover takes it.
func (k Keys) OpenHardcover(user, access, refresh string) (string, string, error) {
	a, err := k.Hardcover.Open(access, user+"/access")
	if err != nil {
		return "", "", err
	}
	r, err := k.Hardcover.Open(refresh, user+"/refresh")
	if err != nil {
		return "", "", err
	}
	return a, r, nil
}
