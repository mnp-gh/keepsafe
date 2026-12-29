// Package progress lets a long job, such as rebuilding the Index after
// Unlock, say how far it has got (#315). The caller puts a Report in the
// context; the job calls Step as it goes, and nothing happens without one.
package progress

import "context"

// Report is told the step a job is on and, where it can count, how much of
// it is done out of total; total is 0 when it can't.
type Report func(step string, done, total int)

type key struct{}

// With returns ctx carrying report.
func With(ctx context.Context, report Report) context.Context {
	return context.WithValue(ctx, key{}, report)
}

// Step tells ctx's Report, if any, where the job is.
func Step(ctx context.Context, step string, done, total int) {
	if report, ok := ctx.Value(key{}).(Report); ok {
		report(step, done, total)
	}
}
