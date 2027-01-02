package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
)

// Config is what the client remembers: the server, the sign-in and the folders.  The file holds the token, never the
// password, and only its owner can read it.
type Config struct {
	Server string     `json:"server"`
	User   string     `json:"user,omitempty"`
	Token  string     `json:"token,omitempty"`
	TLS    TLSOptions `json:"tls"`
	Pairs  []Pair     `json:"pairs,omitempty"`
	// NoPrivate: accounts (server and owner) whose private folder the person chose not to sync here.
	NoPrivate map[string]bool `json:"no_private,omitempty"`
	// InKeyring: the token is in the desktop's keyring and not in this file.
	InKeyring bool `json:"in_keyring,omitempty"`
	// Parallel is how many files are sent or fetched at once; 0: not chosen.
	Parallel int `json:"parallel,omitempty"`
	// UpMbps and DownMbps limit how fast files are sent and fetched; 0: no limit.
	UpMbps int `json:"up_mbps,omitempty"`
	// FollowLinks: sync what symbolic links lead to.
	FollowLinks bool `json:"follow_links,omitempty"`
	DownMbps    int  `json:"down_mbps,omitempty"`
	// NoCompress: files go as they are.  Unset, they are compressed where that helps.
	NoCompress bool `json:"no_compress,omitempty"`
	// BadBuild: an update that turned out not to be the release its name says; it is not offered again.
	BadBuild string `json:"bad_build,omitempty"`

	mu      sync.Mutex
	dir     string
	secrets SecretStore
	up      Limiter
	down    Limiter
	plain   atomic.Bool // NoCompress, as the clients see it

	kept *link // the connection, from one pass to the next

	heard, heardFrom string // the release the server last said it is, and which server that was
}

// Bad says whether the build with this ID was found to be wrong.
func (c *Config) Bad(id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.BadBuild == id
}

// Limits returns the speed limits in Mbps.
func (c *Config) Limits() (up, down int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.UpMbps, c.DownMbps
}

// SetLimits changes the speed limits, for what is on its way too, and saves them.
func (c *Config) SetLimits(up, down int) error {
	return c.Update(func() {
		c.UpMbps, c.DownMbps = max(up, 0), max(down, 0)
		c.up.SetMbps(c.UpMbps)
		c.down.SetMbps(c.DownMbps)
	})
}

// Follows says whether symbolic links are followed.
func (c *Config) Follows() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.FollowLinks
}

// OlderServer stands for the release of a server too old to say.
const OlderServer = "older"

// ServerVersion is the release the configured server said it is when last asked: "" when it has not been.
func (c *Config) ServerVersion() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.heardFrom != c.Server {
		return ""
	}
	return c.heard
}

// Compresses says whether files are compressed on the way.
func (c *Config) Compresses() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.NoCompress
}

// SetCompress turns compression on or off, for what is on its way too, and saves it.
func (c *Config) SetCompress(on bool) error {
	return c.Update(func() {
		c.NoCompress = !on
		c.plain.Store(!on)
	})
}

// How many files may move at once, and how many do unless chosen.
const (
	MostParallel    = 10
	DefaultParallel = 4
)

// Transfers is how many files to move at once.
func (c *Config) Transfers() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.Parallel == 0 {
		return DefaultParallel
	}
	return max(1, min(c.Parallel, MostParallel))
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
	if err := json.Unmarshal(b, c); err != nil {
		return c, err
	}
	c.up.SetMbps(c.UpMbps)
	c.down.SetMbps(c.DownMbps)
	return c, nil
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
	c.plain.Store(c.NoCompress)
	c.mu.Unlock()
	cl := NewClient(server, token, opt, func(t string) {
		c.mu.Lock()
		c.Token = t
		c.mu.Unlock()
		c.Save()
	})
	c.mu.Lock()
	if c.kept == nil || c.kept.server != cl.Server || c.kept.opt != opt {
		if c.kept != nil {
			c.kept.drop(c.kept.get())
		}
		c.kept = cl.link
	}
	cl.link = c.kept
	c.mu.Unlock()
	cl.up, cl.down = &c.up, &c.down
	cl.plain = &c.plain
	cl.answered = func(v string) {
		if v == "" {
			v = OlderServer
		}
		c.mu.Lock()
		c.heard, c.heardFrom = v, server
		c.mu.Unlock()
	}
	return cl
}

// StateFile is where the pair's state is kept.
func (c *Config) StateFile(p Pair) string {
	rev, _, _ := revOfReader(strings.NewReader(c.Server+"\x00"+p.Folder+"\x00"+p.Sub+"\x00"+p.Local), 0)
	return filepath.Join(c.dir, "state-"+rev[:24]+".json")
}
