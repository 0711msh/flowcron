package executor

import (
	"context"
	"encoding/json"
)

type Input struct {
	Payload json.RawMessage
}

type Result struct {
	Summary string
	Output  json.RawMessage
}

type Executor interface {
	Execute(ctx context.Context, input Input) (*Result, error)
}
