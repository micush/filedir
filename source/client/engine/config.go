package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Config is what the client remembers: the server, the sign-in and the folders.  The file holds the token, never the
// password, and only its owner can read it.
type Config struct {
	Server string     `json:"server"`
	User   string     `json:"user,omitempty"`
	Token  string     `json:"token,omitempty"`
	TLS    TLSOptions `json:"tls"`
	Pairs  []Pair     `json:"pairs,omitempty"`
	// InKeyring: the token is in the desktop's keyring and not in this file.
	InKeyring bool `json:"in_keyring,omitempty"`

	mu      sync.Mutex
	dir     string
	secrets SecretStore
}

// SecretStore keeps the token somewhere better than a file: the desktop's keyring.
type SecretStore interface {
	Get() (string, bool)
	Set(token string) bool // false: it could not be kept, so the file has to
	Delete()
}

// UseSecrets keeps the token in s from now on, and reads it from there if that is where it is.
func (c *Config) UseSecrets(s SecretStore) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.secrets = s
	c.fromKeyring()
}

func (c *Config) fromKeyring() {
	if c.InKeyring && c.Token == "" && c.secrets != nil {
		if t, ok := c.secrets.Get(); ok {
			c.Token = t
		}
	}
}

// Forget drops the sign-in from here and from the keyring.
func (c *Config) Forget() error {
	c.mu.Lock()
	c.Token = ""
	if c.InKeyring && c.secrets != nil {
		c.secrets.Delete()
		c.InKeyring = false
	}
	c.mu.Unlock()
	return c.Save()
}

// SignIn returns the token, asking the keyring again if it was not open before.
func (c *Config) SignIn() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.fromKeyring()
	return c.Token
}

// Update changes the configuration and saves it.
func (c *Config) Update(change func()) error {
	c.mu.Lock()
	change()
	c.mu.Unlock()
	return c.Save()
}

// DefaultDir is where the client keeps its files.
func DefaultDir() (string, error) {
	d, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "filedir-sync"), nil
}

// LoadConfig reads the configuration in dir; there being none is not an error.
func LoadConfig(dir string) (*Config, error) {
	c := &Config{dir: dir}
	b, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if os.IsNotExist(err) {
		return c, nil
	}
	if err != nil {
		return nil, err
	}
	return c, json.Unmarshal(b, c)
}

// Save writes it.
func (c *Config) Save() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		return err
	}
	// An empty token leaves the keyring alone: at login it may just not be open yet.  Forget is what removes it.
	if c.Token != "" {
		c.InKeyring = c.secrets != nil && c.secrets.Set(c.Token)
	}
	token := c.Token
	if c.InKeyring {
		c.Token = ""
	}
	b, err := json.MarshalIndent(c, "", "  ")
	c.Token = token
	if err != nil {
		return err
	}
	p := filepath.Join(c.dir, "config.json")
	if err := os.WriteFile(p+".new", b, 0o600); err != nil {
		return err
	}
	return os.Rename(p+".new", p)
}

// Client is a client for the configured server that keeps a renewed token.
func (c *Config) Client() *Client {
	c.mu.Lock()
	server, token, opt := c.Server, c.Token, c.TLS
	c.mu.Unlock()
	return NewClient(server, token, opt, func(t string) {
		c.mu.Lock()
		c.Token = t
		c.mu.Unlock()
		c.Save()
	})
}

// StateFile is where the pair's state is kept.
func (c *Config) StateFile(p Pair) string {
	rev, _, _ := revOfReader(strings.NewReader(c.Server+"\x00"+p.Folder+"\x00"+p.Sub+"\x00"+p.Local), 0)
	return filepath.Join(c.dir, "state-"+rev[:24]+".json")
}
