package engine

import (
	"context"
	"time"

	"downplus/internal/limiter"
	"downplus/internal/task"
)

type Capabilities struct{ Resume, Verification, Segmented, SpeedLimit, Upload, FileSelect bool }

type PreparedTask struct {
	Task                   task.Task
	Blocks                 []task.Block
	FullCheck              bool
	AllowUncertain         bool
	GlobalLimit, TaskLimit *limiter.Bucket
	Control                *TransferControl
}

// A non-nil Checkpoint is reported only after Sync, with the blocks it commits.
// Live progress must not be written over a durable checkpoint.
type Progress struct {
	Status                   task.Status
	Route                    task.Route
	Downloaded, Total, Speed int64
	UploadSpeed, Uploaded    int64
	BT                       *task.TorrentInfo
	Connections              int
	Segmented                bool
	Checkpoint               *task.Checkpoint
	Blocks                   []task.Block
	SHA256, SHA512           string
}

type Reporter func(Progress) error

type Engine interface {
	Name() string
	Capabilities() Capabilities
	Prepare(context.Context, task.Task) (PreparedTask, error)
	Run(context.Context, PreparedTask, Reporter) error
}

type Problem struct {
	Issue                      string
	Message                    string
	RetryAfter                 time.Duration
	MismatchStart, MismatchLen int64
}

func (p *Problem) Error() string                { return p.Message }
func ProblemFor(issue, message string) *Problem { return &Problem{Issue: issue, Message: message} }
