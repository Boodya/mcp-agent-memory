package webui

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"
)

// CredsFile is the name of the UI login file inside the data directory.
const CredsFile = "ui-credentials.json"

const (
	pbkdf2Iterations = 600_000 // OWASP guidance for PBKDF2-HMAC-SHA256
	keyLen           = 32
	// MinPasswordLen is enforced when a password is set.
	MinPasswordLen = 10
)

// Credentials is the web UI login. Only a salted PBKDF2 hash is stored.
type Credentials struct {
	User       string `json:"user"`
	Salt       string `json:"salt"` // base64
	Iterations int    `json:"iterations"`
	Hash       string `json:"hash"` // base64
}

func derive(password string, salt []byte, iter int) ([]byte, error) {
	return pbkdf2.Key(sha256.New, password, salt, iter, keyLen)
}

// NewCredentials hashes a password for user.
func NewCredentials(user, password string) (*Credentials, error) {
	user = strings.ToLower(strings.TrimSpace(user))
	if user == "" || utf8.RuneCountInString(user) > 64 {
		return nil, errors.New("user name must be 1-64 characters")
	}
	if utf8.RuneCountInString(password) < MinPasswordLen {
		return nil, fmt.Errorf("password must be at least %d characters", MinPasswordLen)
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	h, err := derive(password, salt, pbkdf2Iterations)
	if err != nil {
		return nil, err
	}
	return &Credentials{
		User: user, Iterations: pbkdf2Iterations,
		Salt: base64.StdEncoding.EncodeToString(salt), Hash: base64.StdEncoding.EncodeToString(h),
	}, nil
}

// dummy is verified against when the user name is unknown, so a wrong user and a
// wrong password cost the same time.
var (
	dummyOnce sync.Once
	dummy     *Credentials
)

// Verify checks a login attempt in constant time with respect to which part was wrong.
func (c *Credentials) Verify(user, password string) bool {
	target := c
	userOK := subtle.ConstantTimeCompare([]byte(strings.ToLower(strings.TrimSpace(user))), []byte(c.User)) == 1
	salt, err1 := base64.StdEncoding.DecodeString(c.Salt)
	want, err2 := base64.StdEncoding.DecodeString(c.Hash)
	if err1 != nil || err2 != nil || c.Iterations < 1 {
		dummyOnce.Do(func() { dummy, _ = NewCredentials("x", "dummy-password-for-timing") })
		target = dummy
		salt, _ = base64.StdEncoding.DecodeString(dummy.Salt)
		want, _ = base64.StdEncoding.DecodeString(dummy.Hash)
	}
	got, err := derive(password, salt, target.Iterations)
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(got, want) == 1 && userOK && target == c
}

// Fingerprint changes whenever the user or the password changes; sessions are bound to it.
func (c *Credentials) Fingerprint() string { return c.User + "|" + c.Salt + "|" + c.Hash }

// SaveCredentials writes the login file (mode 0600), replacing any previous one.
func SaveCredentials(dir string, c *Credentials) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".ui-credentials-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil && !errors.Is(err, os.ErrPermission) {
		// Windows has no unix modes: ignore, the data directory is private anyway
		_ = err
	}
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(dir, CredsFile))
}

// ClearCredentials removes the login file; the UI falls back to the server token.
func ClearCredentials(dir string) error {
	err := os.Remove(filepath.Join(dir, CredsFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// credsCache re-reads the file only when it changes, so a new password takes effect without a restart.
type credsCache struct {
	path string
	mu   sync.Mutex
	mod  int64
	size int64
	cur  *Credentials
}

func (cc *credsCache) get() *Credentials {
	if cc == nil || cc.path == "" {
		return nil
	}
	st, err := os.Stat(cc.path)
	cc.mu.Lock()
	defer cc.mu.Unlock()
	if err != nil {
		cc.cur, cc.mod, cc.size = nil, 0, 0
		return nil
	}
	if cc.cur != nil && st.ModTime().UnixNano() == cc.mod && st.Size() == cc.size {
		return cc.cur
	}
	b, err := os.ReadFile(cc.path)
	if err != nil {
		return cc.cur
	}
	var c Credentials
	if json.Unmarshal(b, &c) != nil || c.User == "" || c.Hash == "" {
		cc.cur = nil
		return nil
	}
	cc.cur, cc.mod, cc.size = &c, st.ModTime().UnixNano(), st.Size()
	return cc.cur
}
