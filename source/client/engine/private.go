package engine

import "strings"

// PrivateID is the id of the account's private folder among the server's folders.
const PrivateID = "private"

// ShownFull is what a server says of a file that does not fit under the size limit of a private folder.
const ShownFull = "your private folder is full"

// Private picks the private folder out of the server's list; ok is false when the account has none there, or the
// server is too old to say whose it is.
func Private(list []Folder) (f Folder, ok bool) {
	for _, f := range list {
		if f.Private && f.ID == PrivateID && f.Owner != "" {
			return f, true
		}
	}
	return Folder{}, false
}

// Adopt gives an owner to private folders set up before they had one.
func (c *Config) Adopt(owner string) (changed bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	list := append([]Pair(nil), c.Pairs...)
	for i := range list {
		if list[i].Folder == PrivateID && list[i].Owner == "" {
			list[i].Owner, changed = owner, true
		}
	}
	c.Pairs = list
	return changed
}

// Declined says whether this account's private folder is to be left alone here.
func (c *Config) Declined(owner string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.NoPrivate[c.Server+" "+owner]
}

// Decline remembers that choice, or takes it back.
func (c *Config) Decline(owner string, no bool) error {
	return c.Update(func() {
		m := map[string]bool{}
		for k, v := range c.NoPrivate {
			m[k] = v
		}
		if no {
			m[c.Server+" "+owner] = true
		} else {
			delete(m, c.Server+" "+owner)
		}
		c.NoPrivate = m
	})
}

func full(skipped string) bool { return strings.HasSuffix(skipped, ShownFull) }

// OtherSkipped is what was skipped for any reason but a full private folder.
func OtherSkipped(r Result) (out []string) {
	for _, s := range r.Skipped {
		if !full(s) {
			out = append(out, s)
		}
	}
	return out
}

// Full counts the files a pass could not send because the private folder is full.
func Full(r Result) (n int) {
	for _, s := range r.Skipped {
		if full(s) {
			n++
		}
	}
	return n
}
