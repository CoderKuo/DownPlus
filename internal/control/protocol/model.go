// Package protocol defines the narrow wire format shared by the CLI and daemon.
// Do not embed task.Input or task.Task: adding local capabilities to the core
// must never expose them (or their credentials) to a remote client.
package protocol

import "regexp"

const (
	DefaultListen = "127.0.0.1:17890"
	DefaultServer = "http://" + DefaultListen
	MaxBatch      = 100
	MaxBody       = 256 << 10
	MaxURL        = 16 << 10
)

var ValidID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`).MatchString

type Input struct {
	URL            string `json:"url"`
	Name           string `json:"name,omitempty"`
	ExpectedSHA256 string `json:"expectedSHA256,omitempty"`
	ExpectedSHA512 string `json:"expectedSHA512,omitempty"`
	Policy         string `json:"policy,omitempty"`
	SpeedLimit     int64  `json:"speedLimit,omitempty"`
	MaxConnections int    `json:"maxConnections,omitempty"`
	StartPaused    bool   `json:"startPaused,omitempty"`
	Priority       int    `json:"priority,omitempty"`
	StartAt        int64  `json:"startAt,omitempty"`
}

type Create struct {
	Tasks []Input `json:"tasks"`
}
type Created struct {
	IDs []string `json:"ids"`
}

type Action struct {
	Action         string `json:"action"`
	ID             string `json:"id,omitempty"`
	SpeedLimit     *int64 `json:"speedLimit,omitempty"`
	MaxConnections *int   `json:"maxConnections,omitempty"`
	Priority       *int   `json:"priority,omitempty"`
	Policy         string `json:"policy,omitempty"`
	URL            string `json:"url,omitempty"`
}

type Task struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	CreatedAt      int64  `json:"createdAt"`
	Priority       int    `json:"priority"`
	StartAt        int64  `json:"startAt"`
	Revision       int64  `json:"revision"`
	Status         string `json:"status"`
	Downloaded     int64  `json:"downloaded"`
	Total          int64  `json:"total"`
	Speed          int64  `json:"speed"`
	SpeedLimit     int64  `json:"speedLimit"`
	Connections    int    `json:"connections"`
	MaxConnections int    `json:"maxConnections"`
	Policy         string `json:"policy"`
	SHA256         string `json:"sha256,omitempty"`
	SHA512         string `json:"sha512,omitempty"`
	Issue          string `json:"issue,omitempty"`
}

// State is either a snapshot, or the changed and removed records for one sequence.
type State struct {
	Snapshot         bool     `json:"snapshot"`
	Sequence         int64    `json:"sequence"`
	GlobalSpeedLimit int64    `json:"globalSpeedLimit"`
	Tasks            []Task   `json:"tasks"`
	Removed          []string `json:"removed,omitempty"`
}
