package controllers

import (
	"context"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"
	"golang.org/x/sync/errgroup"
)

const (
	guardRatio      = 0.8  // stealing stops when probeEWMA > guardRatio * pageEWMA
	guardMinSamples = 3    // pages and probes needed before the guard may trip
	maxBudgetOuts   = 3    // budget-exhausted attempts before a range is unsplittable
	ewmaWeight      = 0.25 // weight of each new latency sample
)

// costGuard compares probe latency with page latency (spec 8).
type costGuard struct {
	pageEWMA, probeEWMA time.Duration
	pages, probes       int
}

func ewma(cur, sample time.Duration, n int) time.Duration {
	if n == 0 {
		return sample
	}
	return cur + time.Duration(float64(sample-cur)*ewmaWeight)
}

func (g *costGuard) observePage(d time.Duration) {
	g.pageEWMA = ewma(g.pageEWMA, d, g.pages)
	g.pages++
}

// observeProbes folds the per-probe mean of n probes taking total.
func (g *costGuard) observeProbes(n int, total time.Duration) {
	if n <= 0 {
		return
	}
	g.probeEWMA = ewma(g.probeEWMA, total/time.Duration(n), g.probes)
	g.probes++
}

func (g *costGuard) tripped() bool {
	return g.pages >= guardMinSamples && g.probes >= guardMinSamples &&
		float64(g.probeEWMA) > guardRatio*float64(g.pageEWMA)
}

// keyRange is an initial (lo, hi] range from coalesceBoundaries; hi == "" is unbounded.
type keyRange struct{ lo, hi string }

// activeRange is one range being listed by its owner worker (spec 3). Every
// field is guarded by rangeCoordinator.mu.
type activeRange struct {
	lo           string
	hi           string  // may only shrink, never grow
	curKey       string  // largest key counted so far (all of its earlier entries counted)
	pages        int     // completed pages; splittable once pages >= 1
	pagesAtSplit int     // pages when last split (target-selection heuristic)
	splitting    bool    // a stealer is probing this range
	cancelSplit  func()  // cancels the in-flight steal attempt; set while splitting
	unsplittable bool    // probing found no split point in (curKey, hi)
	budgetOuts   int     // attempts that ran out of probe budget without a hit
	budgetOutKey string  // curKey at the last such attempt; retry once curKey passes it
	finished     bool    // the owner counted its last key
	alpha        runeSet // runes seen in this range's keys, inherited by children
}

// rangeCoordinator hands initial ranges to workers and lets idle workers
// split active ranges (spec 3, 4).
type rangeCoordinator struct {
	client S3ClientInterface
	bucket string
	mode   listMode

	mu     sync.Mutex
	cond   *sync.Cond
	queue  []keyRange
	active []*activeRange
	done   bool // queue and active empty, fatal error, or ctx cancelled

	steal       bool // false once the probe-cost guard trips or a probe fails
	probeFailed bool // a probe error turned stealing off
	guard       costGuard

	// Lazy workers (spec 4): one per initial range, more while a splittable
	// range exists and no worker is idle, never more than maxWorkers.
	g          *errgroup.Group
	gctx       context.Context
	tallies    []workerTally // one slot per possible worker
	maxWorkers int
	spawned    int // workers started so far
	idle       int // started workers that own no range
	stealing   int // idle workers inside stealRange

	// Debug summary counters.
	initial, splits, stale, unsplittable, probeCalls, peakActive int
}

// workerTally is one worker's private counts, merged after all workers stop.
type workerTally struct {
	storageClasses map[string]StorageClassMetrics
	deleteMarkers  float64
}

// listRangesAdaptive lists bucket with up to workers goroutines. Initial
// ranges come from bounds (nil or empty means one range ("", "")); idle
// workers split active ranges at keys found by findSplitPoint. Every object,
// version and delete marker is counted exactly once.
func listRangesAdaptive(ctx context.Context, client S3ClientInterface, bucket string, bounds []string, workers int, mode listMode) (map[string]StorageClassMetrics, float64, error) {
	return newRangeCoordinator(client, bucket, bounds, workers, mode).run(ctx)
}

func newRangeCoordinator(client S3ClientInterface, bucket string, bounds []string, workers int, mode listMode) *rangeCoordinator {
	if workers < 1 {
		workers = 1
	}
	c := &rangeCoordinator{client: client, bucket: bucket, mode: mode, steal: true, maxWorkers: workers}
	c.initial = len(bounds) + 1
	c.cond = sync.NewCond(&c.mu)
	los := append([]string{""}, bounds...)
	his := append(append([]string{}, bounds...), "")
	for i := range los {
		c.queue = append(c.queue, keyRange{lo: los[i], hi: his[i]})
	}
	return c
}

// run lists every range and returns the merged counts.
func (c *rangeCoordinator) run(ctx context.Context) (map[string]StorageClassMetrics, float64, error) {
	g, gctx := errgroup.WithContext(ctx)
	stop := context.AfterFunc(gctx, func() {
		c.mu.Lock()
		c.done = true
		c.cond.Broadcast()
		c.mu.Unlock()
	})

	c.mu.Lock()
	c.g, c.gctx = g, gctx
	c.tallies = make([]workerTally, c.maxWorkers)
	for i := 0; i < min(len(c.queue), c.maxWorkers); i++ {
		c.spawn()
	}
	c.mu.Unlock()
	err := g.Wait()
	stop() // the callback must not outlive this function
	if err != nil {
		return nil, 0, err
	}

	merged := make(map[string]StorageClassMetrics)
	var deleteMarkers float64
	for _, r := range c.tallies {
		deleteMarkers += r.deleteMarkers
		mergeStorageClasses(merged, r.storageClasses)
	}
	c.mu.Lock()
	state := "on"
	switch {
	case c.probeFailed:
		state = "probe_error"
	case !c.steal:
		state = "tripped"
	}
	log.Debugf("bucket=%s adaptive listing: initial_ranges=%d splits=%d stale_splits=%d unsplittable=%d probes=%d guard=%s peak_active=%d workers=%d",
		c.bucket, c.initial, c.splits, c.stale, c.unsplittable, c.probeCalls, state, c.peakActive, c.spawned)
	c.mu.Unlock()
	return merged, deleteMarkers, nil
}

// spawn starts one idle worker. The caller is run or a running worker, so
// the errgroup counter is above zero and g.Go may run during g.Wait.
// Caller holds mu.
func (c *rangeCoordinator) spawn() {
	t := &c.tallies[c.spawned]
	t.storageClasses = make(map[string]StorageClassMetrics)
	c.spawned++
	c.idle++
	c.g.Go(func() error { return c.worker(c.gctx, t) })
}

// maybeSpawn starts workers while splittable ranges outnumber idle workers
// that are not probing, up to maxWorkers. It runs after each non-final page
// and after each committed split, so a flat bucket gains its first stealer
// after page 1 and one more worker per split. Caller holds mu.
func (c *rangeCoordinator) maybeSpawn() {
	if c.g == nil || c.done || !c.steal {
		return
	}
	free := c.idle - c.stealing
	for n := c.splittable(); c.spawned < c.maxWorkers && n > free; free++ {
		c.spawn()
	}
}

// noteActive records the peak active-range count. Caller holds mu.
func (c *rangeCoordinator) noteActive() {
	if len(c.active) > c.peakActive {
		c.peakActive = len(c.active)
	}
}

// checkGuard trips the guard once. Caller holds mu.
func (c *rangeCoordinator) checkGuard() {
	if !c.steal || !c.guard.tripped() {
		return
	}
	c.steal = false
	c.cancelAttempts()
	log.Debugf("bucket=%s stealing disabled: probe=%v page=%v", c.bucket, c.guard.probeEWMA, c.guard.pageEWMA)
	c.cond.Broadcast()
}

// fail marks the coordinator done after a fatal error. Caller holds mu.
func (c *rangeCoordinator) fail() {
	c.done = true
	c.cancelAttempts()
	c.cond.Broadcast()
}

// cancelAttempts cancels every in-flight steal attempt. A splitting target is
// always in active: a target leaves active only when it finishes, and
// finishing cancels its attempt. Caller holds mu.
func (c *rangeCoordinator) cancelAttempts() {
	for _, r := range c.active {
		if r.cancelSplit != nil {
			r.cancelSplit()
		}
	}
}

// worker runs the spec 4 loop until the coordinator is done.
func (c *rangeCoordinator) worker(ctx context.Context, t *workerTally) error {
	c.mu.Lock()
	for {
		if c.done || ctx.Err() != nil {
			c.mu.Unlock()
			// A cancelled scrape must not look like a complete count.
			return ctx.Err()
		}
		if len(c.queue) > 0 {
			kr := c.queue[0]
			c.queue = c.queue[1:]
			r := &activeRange{lo: kr.lo, hi: kr.hi}
			c.active = append(c.active, r)
			c.noteActive()
			c.idle--
			c.mu.Unlock()
			if err := c.processRange(ctx, r, t); err != nil {
				return err
			}
			c.mu.Lock()
			c.idle++
			continue
		}
		if !c.steal {
			c.mu.Unlock()
			return nil
		}
		if target := c.pickTarget(); target != nil {
			child, err := c.stealRange(ctx, target) // unlocks and relocks mu
			if err != nil {
				c.mu.Unlock()
				return err
			}
			if child != nil { // stealRange counted this worker as busy
				c.mu.Unlock()
				if err := c.processRange(ctx, child, t); err != nil {
					return err
				}
				c.mu.Lock()
				c.idle++
			}
			continue
		}
		c.cond.Wait()
	}
}

// canSplit reports whether r is a valid split target now. Caller holds mu.
func (r *activeRange) canSplit() bool {
	return !r.finished && !r.splitting && !r.unsplittable && r.pages >= 1 && r.curKey != "" &&
		(r.hi == "" || r.curKey < r.hi) &&
		(r.budgetOuts == 0 || r.curKey > r.budgetOutKey)
}

// splittable counts valid split targets. Caller holds mu.
func (c *rangeCoordinator) splittable() int {
	n := 0
	for _, r := range c.active {
		if r.canSplit() {
			n++
		}
	}
	return n
}

// pickTarget returns the best split target, or nil. Caller holds mu.
// Unbounded ranges come first, then the most pages since the last split.
func (c *rangeCoordinator) pickTarget() *activeRange {
	var best *activeRange
	for _, r := range c.active {
		if !r.canSplit() {
			continue
		}
		if best == nil {
			best = r
			continue
		}
		if (r.hi == "") != (best.hi == "") {
			if r.hi == "" {
				best = r
			}
			continue
		}
		if r.pages-r.pagesAtSplit > best.pages-best.pagesAtSplit {
			best = r
		}
	}
	return best
}

// stealRange probes target for a split point outside mu and commits the split if
// it is still valid against target's current curKey and hi. Caller holds mu;
// mu is held again on return. It returns the new child range (already in
// active), or nil when nothing was split.
//
// The probes run under a child context of ctx. It is cancelled when target
// finishes, when the coordinator becomes done, or when the guard trips. A
// cancelled attempt counts as a stale split and commits nothing. A probe
// error with ctx alive turns stealing off for the scrape; owners keep
// listing, so counts stay exact.
func (c *rangeCoordinator) stealRange(ctx context.Context, target *activeRange) (*activeRange, error) {
	actx, cancel := context.WithCancel(ctx)
	defer cancel()
	target.splitting = true
	target.cancelSplit = cancel
	c.stealing++
	probeLo, probeHi := target.curKey, target.hi
	alpha := target.alpha.sorted()
	c.mu.Unlock()

	res, err := findSplitPoint(actx, c.client, c.bucket, c.mode, probeLo, probeHi, alpha)

	c.mu.Lock()
	c.stealing--
	target.splitting = false
	target.cancelSplit = nil
	c.probeCalls += res.probes
	if err != nil {
		if ctx.Err() == nil && actx.Err() != nil {
			// Cancelled by the coordinator, not by the scrape. The SDK may
			// wrap the context error, so the contexts decide. The partial
			// probe would skew probeEWMA, so the attempt is not observed.
			c.stale++
			c.cond.Broadcast()
			return nil, nil
		}
		if ctx.Err() == nil {
			// Probes are optional. Page errors stay fatal in processRange.
			if !c.probeFailed {
				log.Warnf("bucket=%s disabling adaptive splitting after probe error: %v", c.bucket, err)
			}
			c.probeFailed = true
			c.steal = false
			c.cancelAttempts()
			c.cond.Broadcast()
			return nil, nil
		}
		// The scrape is cancelled. The owner's next page fails on the same
		// context and logs it, so the probe error is not logged again.
		c.fail()
		return nil, err
	}
	c.guard.observeProbes(res.probes, res.probeTime)
	c.checkGuard() // a split already paid for still commits below
	switch {
	case res.found && !target.finished && res.key > target.curKey && (target.hi == "" || res.key < target.hi):
		child := &activeRange{lo: res.key, hi: target.hi, alpha: target.alpha.clone()}
		target.hi = res.key
		target.pagesAtSplit = target.pages
		c.active = append(c.active, child)
		c.noteActive()
		c.splits++
		c.idle-- // the caller owns child
		c.maybeSpawn()
		c.cond.Broadcast()
		return child, nil
	case !res.found && !target.finished && target.hi == probeHi && res.exhausted && target.budgetOuts < maxBudgetOuts-1:
		// The budget ran out before the search ended, so (curKey, hi) may
		// still hold a split point (e.g. keys with a long common prefix).
		// Retry after the owner moves curKey past probeLo.
		target.budgetOuts++
		target.budgetOutKey = probeLo
		c.stale++
	case !res.found && !target.finished && target.hi == probeHi:
		target.unsplittable = true
		c.unsplittable++
	default:
		c.stale++
	}
	// Stale or unsplittable: wake waiters so they can pick another target.
	c.cond.Broadcast()
	return nil, nil
}

// processRange lists r until it crosses its (possibly shrinking) hi or the
// listing ends (spec 5). Pages are fetched outside mu; reading r.hi, counting
// the page and advancing r.curKey happen in one critical section, which keeps
// counting exact while stealers shrink r.hi.
func (c *rangeCoordinator) processRange(ctx context.Context, r *activeRange, t *workerTally) error {
	p := newPager(c.client, c.bucket, r.lo, c.mode) // r.lo never changes
	alphaFull := false                              // r.alpha was full at the last merge
	for {
		tctx, tm := withCallTimer(ctx)
		start := time.Now()
		es, truncated, err := p.next(tctx) // the pager logs its own errors
		took := tm.elapsed(start)
		if err != nil {
			c.mu.Lock()
			c.fail()
			c.mu.Unlock()
			return err
		}

		// The rune scan runs outside mu. It may include keys past r.hi;
		// alpha only steers probe markers, so counts are not affected.
		var seen runeSet
		if !alphaFull {
			for _, e := range es {
				seen.add(e.key)
				if seen.full() {
					break
				}
			}
		}

		c.mu.Lock()
		r.alpha.merge(seen)
		alphaFull = r.alpha.full()
		c.guard.observePage(took)
		c.checkGuard()
		curHi := r.hi
		crossed := false
		maxKey := ""
		for _, e := range es {
			skip, stop := rangeCheck(e.key, r.lo, curHi)
			if stop {
				crossed = true
				break
			}
			if skip {
				continue
			}
			if e.deleteMarker {
				t.deleteMarkers++ // only ListObjectVersions returns delete markers
			} else {
				addObject(t.storageClasses, e.storageClass, e.size, e.current)
			}
			maxKey = e.key
		}
		if maxKey > r.curKey {
			r.curKey = maxKey
		}
		r.pages++
		if crossed || !truncated {
			r.finished = true
			if r.cancelSplit != nil {
				r.cancelSplit() // a split of a finished range would go stale
			}
			c.removeActive(r)
			if len(c.queue) == 0 && len(c.active) == 0 {
				c.done = true
			}
			c.cond.Broadcast()
			c.mu.Unlock()
			return nil
		}
		c.maybeSpawn()
		c.cond.Broadcast()
		c.mu.Unlock()
	}
}

// removeActive drops r from active. Caller holds mu.
func (c *rangeCoordinator) removeActive(r *activeRange) {
	for i, a := range c.active {
		if a == r {
			c.active = append(c.active[:i], c.active[i+1:]...)
			return
		}
	}
}
