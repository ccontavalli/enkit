package blobcli

import (
	"context"
	"os"
	"sync"
	"time"

	"github.com/ccontavalli/enkit/lib/progress"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

type operationProgress struct {
	handler progress.Handler
	name    string
	count   int64
	updated time.Time
}

func newOperationProgress(cmd *cobra.Command, name string, disabled bool) *operationProgress {
	handler := progress.NewDiscard()
	if !disabled {
		if file, ok := cmd.ErrOrStderr().(*os.File); ok && term.IsTerminal(int(file.Fd())) {
			handler = progress.NewBar()
			handler.Step("%s: starting", name)
		}
	}
	return &operationProgress{handler: handler, name: name}
}

func (p *operationProgress) Add(delta int64) {
	p.count += delta
	if counter, ok := p.handler.(interface{ Add(int64) }); ok {
		counter.Add(delta)
	}
	now := time.Now()
	if p.updated.IsZero() || now.Sub(p.updated) >= 250*time.Millisecond {
		p.handler.Step("%s: %d objects", p.name, p.count)
		p.updated = now
	}
}

func (p *operationProgress) Done() {
	if p.count > 0 {
		p.handler.Step("%s: %d objects", p.name, p.count)
	}
	p.handler.Done()
}

func parallelMap[Input, Output any](
	ctx context.Context,
	jobs int,
	produce func(func(Input) error) error,
	transform func(Input) Output,
) (<-chan Output, <-chan error) {
	tasks := make(chan Input, jobs*2)
	results := make(chan Output, jobs*2)
	producerErr := make(chan error, 1)
	go func() {
		defer close(tasks)
		producerErr <- produce(func(task Input) error {
			select {
			case tasks <- task:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()

	var workers sync.WaitGroup
	for range jobs {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for task := range tasks {
				results <- transform(task)
			}
		}()
	}
	go func() {
		workers.Wait()
		close(results)
	}()
	return results, producerErr
}
