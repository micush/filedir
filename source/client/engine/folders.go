package engine

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"sort"
)

// Subfolders lists every folder inside a folder of the server, as paths in it, for a person to pick one of.  A name
// typed by hand that is not there would sync nothing and say nothing.
func (c *Client) Subfolders(ctx context.Context, folder string) ([]string, error) {
	var got struct {
		Dirs []string `json:"dirs"`
	}
	err := c.call(ctx, "GET", "/api/sync/dirs?"+url.Values{"folder": {folder}}.Encode(), nil, &got)
	var e *apiError
	if !errors.As(err, &e) || e.Code != http.StatusNotFound {
		return got.Dirs, err
	}
	// a server from before there was a list of folders: they are picked out of everything it holds
	there := map[string]bool{}
	cursor := ""
	for {
		p, err := c.changes(ctx, folder, "", cursor)
		if err != nil {
			return nil, err
		}
		for _, e := range p.Entries {
			if e.Dir {
				there[e.Name] = !e.Deleted
			}
		}
		if !p.More || p.Cursor == cursor {
			break
		}
		cursor = p.Cursor
	}
	out := []string{}
	for name, is := range there {
		if is {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out, nil
}
