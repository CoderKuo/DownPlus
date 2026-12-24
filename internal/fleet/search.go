package fleet

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"downplus/internal/control/protocol"
)

const maxMatches = 50

var errSearch = errors.New("fleet.search")

// A task ID is only unique within its node. Report failures separately from
// empty matches and never return arbitrary text from a remote error.
type SearchGroup struct {
	NodeID  string `json:"nodeId"`
	Matches []Task `json:"matches"`
	Count   int    `json:"count"`
	Error   string `json:"error,omitempty"`
}

func displayName(name string) bool {
	return len(name) <= 1024 && safeText(name) && strings.TrimSpace(name) != "" &&
		name != "." && name != ".." && !strings.ContainsAny(name, `:/\?`) && !tokenPattern.MatchString(name)
}

// Search uses the same authenticated task projection as the individual node
// view. A daemon's completed task names are its downloaded file index. No
// directory traversal, file reads, or transmission of search terms is needed.
func (f *Fleet) Search(ctx context.Context, ids []string, query, kind string) ([]SearchGroup, error) {
	query = strings.TrimSpace(query)
	if !safeText(query) || utf8.RuneCountInString(query) > 256 || len(ids) == 0 || len(ids) > maxNodes || kind != "tasks" && kind != "files" {
		return nil, errSearch
	}
	query = strings.ToLower(query)
	groups := make([]SearchGroup, len(ids))
	sessions := make(map[string]*session, len(ids))
	for i, id := range ids {
		if _, duplicate := sessions[id]; duplicate || !protocol.ValidID(id) || tokenPattern.MatchString(id) {
			return nil, errSearch
		}
		s, err := f.session(id)
		if err == ErrClosed {
			return nil, err
		}
		sessions[id] = s
		groups[i] = SearchGroup{NodeID: id, Matches: []Task{}}
		if err != nil {
			groups[i].Error = err.Error()
		}
	}

	// Bound concurrent snapshot memory as well as the whole search time when
	// many nodes are offline. Each worker owns a different result slot.
	budget, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()
	jobs := make(chan *SearchGroup, len(ids))
	for i := range groups {
		if groups[i].Error == "" {
			jobs <- &groups[i]
		}
	}
	close(jobs)
	var workers sync.WaitGroup
	for range min(4, len(ids)) {
		workers.Go(func() {
			for group := range jobs {
				if budget.Err() != nil {
					group.Error = "fleet.timeout"
					continue
				}
				tasks, err := sessions[group.NodeID].tasks(budget)
				if err != nil {
					group.Error = err.Error()
					continue
				}
				for _, t := range tasks {
					if kind == "files" && (t.Status != "completed" || t.Downloaded != t.Total) {
						continue
					}
					if strings.Contains(strings.ToLower(t.Name), query) {
						group.Count++
						if len(group.Matches) < maxMatches {
							group.Matches = append(group.Matches, t)
						}
					}
				}
			}
		})
	}
	workers.Wait()

	// An early responder may have disconnected or changed its token while
	// waiting on another device. Discard its matches even after a successful GET.
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sessions == nil || ctx.Err() != nil {
		return nil, ErrClosed
	}
	for i, id := range ids {
		if sessions[id] != f.sessions[id] {
			groups[i] = SearchGroup{NodeID: id, Matches: []Task{}, Error: errLocked.Error()}
		}
	}
	return groups, nil
}
