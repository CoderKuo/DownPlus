package lan

import (
	"slices"
	"strings"

	"downplus/internal/lan/batch"
)

const pageSize = 32

type LibraryPage struct {
	Root    string        `json:"root"`
	Entries []batch.Entry `json:"entries"`
	More    bool          `json:"more"`
}

// The root is a session-local immutable selection, not a filesystem endpoint.
// A caller can only list a page or select one opaque file ID within this view.
func (c *Connection) ShareLibrary(dir string) error {
	e := c.e
	if dir == "" {
		e.mu.Lock()
		if e.current != c {
			e.mu.Unlock()
			return errExchange
		}
		if c.library != nil {
			c.library.Close()
			c.library = nil
		}
		var ids []string
		for _, j := range e.jobs {
			if j.Kind == "library" && !j.Incoming && j.Fingerprint == c.pin {
				ids = append(ids, j.ID)
				e.end(j, "cancelled")
			}
		}
		e.mu.Unlock()
		for _, id := range ids {
			_ = c.call(packet("cancelled", id))
		}
		return nil
	}
	if err := c.begin("library", false); err != nil {
		return err
	}
	defer c.finish()
	src, err := batch.Select(c.ctx, []string{dir})
	if err != nil {
		return errExchange
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if !c.allowed("library", false) || c.library != nil || !validSync(src.Manifest()) {
		src.Close()
		return errExchange
	}
	c.library = src
	return nil
}

func (c *Connection) serveLibrary(r wireRequest) (wireRequest, error) {
	e := c.e
	e.mu.Lock()
	defer e.mu.Unlock()
	if !c.allowed("library", false) || c.library == nil || c.library.CheckContext(c.ctx) != nil {
		return wireRequest{}, errExchange
	}
	list := c.library.Manifest().Entries
	switch r.Op {
	case "list":
		var page int
		if !parse(r, &page) || page < 0 || page >= (1000+pageSize-1)/pageSize {
			return wireRequest{}, errExchange
		}
		start := page*pageSize + 1
		if start > len(list) || start == len(list) && page > 0 {
			return wireRequest{}, errExchange
		}
		end := min(start+pageSize, len(list))
		return packet("list", LibraryPage{list[0].Path, list[start:end], end < len(list)}), nil
	case "pull":
		var id string
		if !parse(r, &id) || len(e.jobs) >= maxItems {
			return wireRequest{}, errExchange
		}
		src, err := c.library.Subset([]string{id})
		if err != nil {
			return wireRequest{}, errExchange
		}
		o := offer{Kind: "library", Manifest: src.Manifest()}
		if !validFileOffer(o) {
			src.Close()
			return wireRequest{}, errExchange
		}
		j := c.fileJob(o, false)
		j.src = src
		if err := e.add(j); err != nil {
			src.Close()
			return wireRequest{}, errExchange
		}
		return packet("pull", o), nil
	}
	return wireRequest{}, errExchange
}

func (c *Connection) Browse(page int) (LibraryPage, error) {
	if page < 0 || page >= (1000+pageSize-1)/pageSize || c.begin("library", true) != nil {
		return LibraryPage{}, errExchange
	}
	defer c.finish()
	r, err := c.w.Call(c.ctx, packet("list", page))
	var listing LibraryPage
	if err != nil || r.Op != "list" || !parse(r, &listing) || len(listing.Entries) > pageSize || strings.Contains(listing.Root, "/") {
		return LibraryPage{}, errExchange
	}
	root := batch.Entry{ID: "root", Path: listing.Root, Directory: true}
	if (batch.Manifest{ID: "view", Entries: append([]batch.Entry{root}, listing.Entries...)}).Validate() != nil {
		return LibraryPage{}, errExchange
	}
	for _, it := range listing.Entries {
		if !strings.HasPrefix(it.Path, listing.Root+"/") {
			return LibraryPage{}, errExchange
		}
	}
	c.e.mu.Lock()
	defer c.e.mu.Unlock()
	if !c.allowed("library", true) {
		return LibraryPage{}, errExchange
	}
	clear(c.pages)
	for _, it := range listing.Entries {
		if !it.Directory {
			c.pages[it.ID] = it
		}
	}
	c.pageRoot = listing.Root
	listing.Entries = slices.Clone(listing.Entries)
	return listing, nil
}

func (c *Connection) Pull(id string) error {
	if err := c.begin("library", true); err != nil {
		return err
	}
	defer c.finish()
	c.e.mu.Lock()
	entry, found := c.pages[id]
	c.e.mu.Unlock()
	if !found || entry.Directory {
		return errExchange
	}
	r, err := c.w.Call(c.ctx, packet("pull", id))
	var o offer
	if err != nil || r.Op != "pull" || !parse(r, &o) || !validFileOffer(o) || o.Kind != "library" || o.Manifest.Entries[0] != entry {
		return errExchange
	}
	if err := c.receiveOffer(o, true); err != nil {
		_ = c.call(packet("rejected", o.Manifest.ID))
		return errExchange
	}
	return nil
}
