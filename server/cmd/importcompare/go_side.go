package main

import (
	"context"

	"github.com/guusli/visst/server/internal/ebimport"
)

// runGo runs the Go port in-process on the Go copy, as the job runner
// would: perform_sync, then perform_post_sync.
func (r *runner) runGo(ctx context.Context, syncID string) runResult {
	opts := ebimport.Options{Client: r.ebClient, Decryptor: r.decryptor, Jobs: r.jobs}
	result := runResult{}
	result.started = timeNow()
	if err := ebimport.PerformSync(ctx, r.golang.db, syncID, opts); err != nil {
		result.err = err.Error()
	}
	if err := ebimport.PerformPostSync(ctx, r.golang.db, syncID, opts); err != nil {
		result.postErr = err.Error()
	}
	result.ended = timeNow()
	return result
}
