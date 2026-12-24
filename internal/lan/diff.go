package lan

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"downplus/internal/lan/batch"
)

type Preview struct {
	Folder    string            `json:"folder"`
	Conflicts []string          `json:"conflicts"`
	Unchanged []string          `json:"unchanged"`
	Names     map[string]string `json:"names"`
}

func validSync(m batch.Manifest) bool {
	if m.Validate() != nil {
		return false
	}
	root, _, _ := strings.Cut(m.Entries[0].Path, "/")
	explicit := false
	for _, e := range m.Entries {
		if e.Path == root {
			explicit = e.Directory
		} else if !strings.HasPrefix(e.Path, root+"/") {
			return false
		}
	}
	return explicit
}

var errSyncPlan = errors.New("lan: invalid sync plan")

func (s *Store) preview(ctx context.Context, pin, dir, kind string, m batch.Manifest) (Preview, error) {
	p := Preview{Folder: filepath.Base(dir), Conflicts: []string{}, Unchanged: []string{}, Names: map[string]string{}}
	if err := ctx.Err(); err != nil {
		return p, err
	}
	switch kind {
	case "files", "library":
	case "sync":
		if !validSync(m) {
			return p, errSyncPlan
		}
	default:
		return p, errSyncPlan
	}
	// Check the selected parent even when every relative path is missing.
	ids, err := batch.ConflictsContext(ctx, dir, m)
	if err != nil {
		return p, errors.New("lan: cannot inspect destination")
	}
	blocked := make(map[string]bool, len(ids))
	for _, id := range ids {
		blocked[id] = true
	}
	if kind == "sync" {
		versions, err := s.syncVersions(ctx, pin, dir)
		if err != nil {
			return p, err
		}
		for _, e := range m.Entries {
			same, err := sameVersion(ctx, dir, e, e.Path)
			if err != nil {
				return p, err
			}
			// A recorded copy is only a hint. Recheck its content, even if
			// its size and timestamp have not changed since publication.
			if !same && !e.Directory {
				if name := versions[versionKey(e)]; name != "" && name != path.Base(e.Path) {
					if path.Base(name) != name {
						return p, errSyncPlan
					}
					same, err = sameVersion(ctx, dir, e, path.Dir(e.Path)+"/"+name)
					if err != nil {
						return p, err
					}
				}
			}
			if same {
				p.Unchanged = append(p.Unchanged, e.ID)
				delete(blocked, e.ID)
			}
		}
	}
	for _, id := range ids {
		if blocked[id] {
			p.Conflicts = append(p.Conflicts, id)
		}
	}
	return p, suggestCopies(ctx, dir, m, blocked, p.Names)
}

func sameVersion(ctx context.Context, dir string, e batch.Entry, relative string) (bool, error) {
	local, err := batch.Inspect(ctx, dir, relative)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return local.Directory == e.Directory && local.Size == e.Size && strings.EqualFold(local.SHA256, e.SHA256), nil
}

// Check suggestions together so the receiver's portable name rules apply to
// aliases on disk, implicit parents and other entries in this same offer.
func suggestCopies(ctx context.Context, dir string, m batch.Manifest, blocked map[string]bool, names map[string]string) error {
	if len(blocked) == 0 {
		return ctx.Err()
	}
	plan := batch.Manifest{ID: m.ID, Entries: slices.Clone(m.Entries)}
	for n := 2; n <= 6; n++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		pending := false
		for i, e := range m.Entries {
			if e.Directory || !blocked[e.ID] || names[e.ID] != "" {
				continue
			}
			pending = true
			base := path.Base(e.Path)
			ext := path.Ext(base)
			if ext == base {
				ext = "" // dotfile
			}
			label := " (" + strconv.Itoa(n) + ")"
			if n >= 5 {
				label = " (" + syncHash(e.Path + label)[:10] + ")"
			}
			candidate := e
			candidate.Path = strings.TrimSuffix(e.Path, ext) + label + ext
			if (batch.Manifest{ID: m.ID, Entries: []batch.Entry{candidate}}).Validate() != nil {
				// A same-length ASCII replacement also fits at the path limit.
				short := syncHash(candidate.Path)[:min(16, len(base))]
				candidate.Path = path.Join(path.Dir(e.Path), short)
			}
			plan.Entries[i] = candidate
		}
		if !pending {
			break
		}
		if plan.Validate() != nil {
			continue
		}
		ids, err := batch.ConflictsContext(ctx, dir, plan)
		if err != nil {
			return errors.New("lan: cannot check copy names")
		}
		for _, e := range plan.Entries {
			if !e.Directory && blocked[e.ID] && !slices.Contains(ids, e.ID) {
				names[e.ID] = path.Base(e.Path)
			}
		}
	}
	return ctx.Err()
}

// No native paths or peer identifiers are retained. Scope versions to the
// chosen parent and peer, and key them by relative path + content, not offer ID.
const syncSchema = `CREATE TABLE IF NOT EXISTS sync_versions (
	scope TEXT NOT NULL, version TEXT NOT NULL,
	name TEXT NOT NULL CHECK(length(name) BETWEEN 1 AND 255),
	PRIMARY KEY(scope,version)
) STRICT`

func syncHash(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func syncScope(pin, dir string) string {
	return syncHash(pin + "\x00" + filepath.Clean(dir))
}

func versionKey(e batch.Entry) string {
	return syncHash(e.Path + "\x00" + strings.ToLower(e.SHA256))
}

func (s *Store) syncVersions(ctx context.Context, pin, dir string) (map[string]string, error) {
	if _, err := s.db.ExecContext(ctx, syncSchema); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT version,name FROM sync_versions WHERE scope=?`, syncScope(pin, dir))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	versions := make(map[string]string)
	for rows.Next() {
		var key, name string
		if err := rows.Scan(&key, &name); err != nil {
			return nil, err
		}
		versions[key] = name
	}
	return versions, rows.Err()
}

// Called only after publication. A partial selection must not discard the
// baselines of other files, including those absent from the latest offer.
func (s *Store) baseline(pin, dir string, m batch.Manifest, choices []batch.Choice) error {
	if !validSync(m) || len(choices) > len(m.Entries) {
		return errSyncPlan
	}
	entries := make(map[string]batch.Entry, len(m.Entries))
	for _, e := range m.Entries {
		entries[e.ID] = e
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(syncSchema); err != nil {
		return err
	}
	scope := syncScope(pin, dir)
	for _, c := range choices {
		e, ok := entries[c.ID]
		if !ok || e.Directory && c.Name != "" {
			return errSyncPlan
		}
		delete(entries, c.ID)
		if e.Directory {
			continue
		}
		name := path.Base(e.Path)
		if c.Name != "" {
			if path.Base(c.Name) != c.Name {
				return errSyncPlan
			}
			target := e
			target.Path = path.Dir(e.Path) + "/" + c.Name
			if (batch.Manifest{ID: m.ID, Entries: []batch.Entry{target}}).Validate() != nil {
				return errSyncPlan
			}
			name = c.Name
		}
		if _, err := tx.Exec(`INSERT OR REPLACE INTO sync_versions(scope,version,name) VALUES(?,?,?)`, scope, versionKey(e), name); err != nil {
			return err
		}
	}
	// Bound the entire profile, not just each individual peer or folder.
	if _, err := tx.Exec(`DELETE FROM sync_versions WHERE rowid <=
		(SELECT rowid FROM sync_versions ORDER BY rowid DESC LIMIT 1 OFFSET 4096)`); err != nil {
		return err
	}
	return tx.Commit()
}
