package files

import (
	"context"
	"log"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"obsignet/internal/content"
	"obsignet/internal/placement"
)

type pass struct {
	files    *Files
	seen     seen
	chunks   []content.Chunk
	wanted   wanted
	versions [][]content.Chunk

	mu              sync.Mutex
	started         int64
	moved, archived int
	batch           []putAnew
	tried           tries
}

type move struct {
	at        int
	chunk     content.Chunk
	kind      Movement
	toArchive bool
	convert   bool
	scheme    content.Scheme
	targets   []string
	from      []int
	uses      map[string]int64
}

func (files *Files) newPass(seen seen) *pass {
	pass := &pass{files: files, seen: seen, versions: files.storedVersions()}
	pass.chunks, pass.wanted = files.chunksAndSchemes()
	return pass
}

func (pass *pass) run(ctx context.Context) (Report, error) {
	var lanes sync.WaitGroup
	for _, lane := range pass.lanes() {
		lanes.Go(func() { pass.work(ctx, lane) })
	}
	lanes.Wait()
	pass.mu.Lock()
	defer pass.mu.Unlock()
	pass.flush(context.WithoutCancel(ctx))
	if ctx.Err() != nil {
		return Report{}, ctx.Err()
	}
	report := pass.files.count(pass.seen)
	report.Moved, report.Archived, report.Stuck = pass.moved, pass.archived, pass.tried.stuck()
	return report, nil
}

func (pass *pass) lanes() [][]int {
	byAccounts := map[string][]int{}
	for i, chunk := range pass.chunks {
		from := strings.Join(slices.Sorted(maps.Keys(pass.reads(chunk))), "\n")
		if chunk.Size < placement.SmallFile {
			from = "small\n" + from
		}
		byAccounts[from] = append(byAccounts[from], i)
	}
	return slices.Collect(maps.Values(byAccounts))
}

func (pass *pass) reads(chunk content.Chunk) map[string]int64 {
	reads := map[string]int64{}
	size := chunk.Size
	if chunk.Placed() && chunk.Scheme.Data > 0 {
		size = chunk.PieceSize()
	}
	for _, place := range chunk.Locations() {
		if pass.seen.lost(place) {
			continue
		}
		reads[place.Account] += size
		if chunk.Placed() && chunk.Scheme.Copies > 0 {
			break
		}
	}
	return reads
}

func (pass *pass) work(ctx context.Context, lane []int) {
	var moves sync.WaitGroup
	defer moves.Wait()
	for _, at := range lane {
		if ctx.Err() != nil {
			return
		}
		move, ok := pass.plan(at)
		if !ok {
			continue
		}
		leave, err := pass.files.Pace.enter(ctx, move.uses, func(ctx context.Context) (func(), error) {
			return pass.files.Memory.hold(ctx, move.chunk.Size, content.MoveMemory(move.chunk, move.scheme))
		})
		if err != nil {
			return
		}
		moves.Go(func() { leave(pass.carry(ctx, move)) })
	}
}

func (pass *pass) plan(at int) (move, bool) {
	pass.mu.Lock()
	defer pass.mu.Unlock()
	files, chunk := pass.files, pass.chunks[at]
	archive, target := pass.wanted.archive[chunk.ID] != "", pass.wanted.targets[chunk.ID]
	toArchive := archive && !files.archived(chunk)
	convert := files.converts(chunk, pass.wanted)
	batched := old(chunk) || toArchive || convert
	if batched && pass.started >= moveBatch {
		return move{}, false
	}
	kind, _, _ := files.movement(chunk, toArchive, pass.wanted)
	var scheme content.Scheme
	var targets []string
	var from []int
	var ok bool
	if convert {
		scheme, targets, from, ok = files.convertLayout(chunk, pass.wanted.folders[chunk.ID])
	}
	if !ok {
		scheme, targets, from, ok = files.placeAnew(chunk, pass.wanted.folders[chunk.ID], target, archive, pass.wanted.left[chunk.ID], pass.seen)
	}
	if !ok {
		pass.tried.note(kind, false, func() string { return files.whyUnmoved(chunk, target, kind, toArchive) }, nil)
		return move{}, false
	}
	if batched {
		pass.started += chunk.Size
	}
	size := chunk.Size
	if scheme.Data > 0 {
		size = (content.Chunk{Size: chunk.Size, Scheme: &scheme}).PieceSize()
	}
	uses := pass.reads(chunk)
	for i, account := range targets {
		if from[i] < 0 {
			uses[account] += size
			files.Placement.Use(account, size)
		}
	}
	return move{at: at, chunk: chunk, kind: kind, toArchive: toArchive, convert: convert, scheme: scheme, targets: targets, from: from, uses: uses}, true
}

func (pass *pass) carry(ctx context.Context, move move) bool {
	files := pass.files
	if move.kind != "" && files.Moving != nil {
		defer files.Moving(move.kind)()
	}
	began := time.Now()
	done, err := files.repairChunk(ctx, move)
	if err != nil {
		log.Printf("Repair: Chunk %s: %v", move.chunk.ID, err)
	}
	pass.finish(ctx, move, done, err, time.Since(began))
	return done != nil
}

func (pass *pass) finish(ctx context.Context, move move, done *putAnew, err error, took time.Duration) {
	pass.mu.Lock()
	defer pass.mu.Unlock()
	pass.tried.note(move.kind, done != nil, nil, err)
	if done == nil {
		return
	}
	files := pass.files
	if move.kind != "" && files.Moved != nil {
		bytes := done.bytes
		if move.kind == Convert {
			bytes = move.chunk.Size
		}
		files.Moved(move.kind, bytes, took)
	}
	if move.toArchive {
		pass.archived++
	}
	for _, place := range done.stored {
		pass.seen.stored[place] = true
	}
	if pass.batch = append(pass.batch, *done); len(pass.batch) >= replaceBatch {
		pass.flush(ctx)
	}
	pass.chunks[move.at] = *done.change.Chunk
	if files.Left != nil {
		files.Left(files.countLeft(pass.chunks, pass.wanted, pass.versions))
	}
}

func (pass *pass) flush(ctx context.Context) {
	if len(pass.batch) == 0 {
		return
	}
	pass.moved += pass.files.recordReplaced(ctx, pass.batch)
	pass.batch = nil
	if pass.files.Counted != nil {
		pass.files.Counted(pass.files.count(pass.seen))
	}
}
