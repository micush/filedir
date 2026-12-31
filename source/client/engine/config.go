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

	mu  sync.Mutex
	dir string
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
	b, err := json.MarshalIndent(c, "", "  ")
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
	return NewClient(c.Server, c.Token, c.TLS, func(t string) {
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
