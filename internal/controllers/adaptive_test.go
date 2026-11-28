package controllers

import (
	"context"
	"fmt"
	"math/rand/v2"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// manyVersions returns n versions of one key; only the first is current.
func manyVersions(key string, n int) []fakeObj {
	objs := make([]fakeObj, n)
	for i := range objs {
		objs[i] = fakeObj{key: key, version: fmt.Sprintf("v%06d", i), size: 7, noncurrent: i > 0}
	}
	return objs
}

// sortFakeObjs sorts by key, then version, the order fakeS3 expects.
func sortFakeObjs(objs []fakeObj) {
	sort.SliceStable(objs, func(i, j int) bool {
		if objs[i].key != objs[j].key {
			return objs[i].key < objs[j].key
		}
		return objs[i].version < objs[j].version
	})
}

// expectCounts is the ground truth for the fake's data, computed without any
// listing code. modeObjectsV2 counts only non-delete, current entries.
func expectCounts(objs []fakeObj, mode listMode) (sc map[string]StorageClassMetrics, dm float64) {
	sc = make(map[string]StorageClassMetrics)
	for _, o := range objs {
		if mode == modeObjectsV2 {
			if o.isDelete || o.noncurrent {
				continue
			}
			m := sc["STANDARD"]
			m.CurrentSize += float64(o.size)
			m.CurrentObjectNumber++
			sc["STANDARD"] = m
			continue
		}
		if o.isDelete {
			dm++
			continue
		}
		m := sc["STANDARD"]
		if o.noncurrent {
			m.NoncurrentSize += float64(o.size)
			m.NoncurrentObjectNumber++
		} else {
			m.CurrentSize += float64(o.size)
			m.CurrentObjectNumber++
		}
		sc["STANDARD"] = m
	}
	return sc, dm
}

func runAdaptive(t *testing.T, c *fakeS3, mode listMode, bounds []string, workers int) {
	t.Helper()
	sc, dm, err := listRangesAdaptive(context.Background(), newLimitedClient(c, workers), "b", bounds, workers, mode)
	require.NoError(t, err)
	wantSC, wantDM := expectCounts(c.objs, mode)
	assert.Equal(t, wantSC, sc)
	assert.Equal(t, wantDM, dm)
	assert.LessOrEqual(t, atomic.LoadInt32(&c.maxSeen), int32(workers))
}

// runCoordinator is runAdaptive that also returns the coordinator for
// state assertions.
func runCoordinator(t *testing.T, c *fakeS3, mode listMode, bounds []string, workers int) *rangeCoordinator {
	t.Helper()
	rc := newRangeCoordinator(newLimitedClient(c, workers), "b", bounds, workers, mode)
	sc, dm, err := rc.run(context.Background())
	require.NoError(t, err)
	wantSC, wantDM := expectCounts(c.objs, mode)
	assert.Equal(t, wantSC, sc)
	assert.Equal(t, wantDM, dm)
	assert.LessOrEqual(t, atomic.LoadInt32(&c.maxSeen), int32(workers))
	return rc
}

func TestListRangesAdaptive_FlatScalesBothModes(t *testing.T) {
	for _, mode := range []listMode{modeVersions, modeObjectsV2} {
		c := &fakeS3{objs: flatObjs(2000, "obj-%09d"), pageSize: 10, unversioned: mode == modeObjectsV2, pageDelay: time.Millisecond}
		runAdaptive(t, c, mode, nil, 8)
		assert.Greater(t, atomic.LoadInt32(&c.maxSeen), int32(1), mode.String())
	}
}

func TestListRangesAdaptive_ExactCountsEdgeCases(t *testing.T) {
	versionsStraddling := flatObjs(300, "k%04d")
	for i := 0; i < 40; i++ { // extra versions of k0150 straddle pages and likely split points
		versionsStraddling = append(versionsStraddling, fakeObj{key: "k0150", version: fmt.Sprintf("w%02d", i), size: 3, noncurrent: true})
	}
	sortFakeObjs(versionsStraddling)
	cases := map[string]*fakeS3{
		"skewed":            {objs: append(flatObjs(5, "a/%02d"), flatObjs(1500, "b/%05d")...), pageSize: 10},
		"straddling":        {objs: versionsStraddling, pageSize: 7},
		"inclusive":         {objs: flatObjs(500, "obj-%04d"), pageSize: 9, inclusiveMarker: true},
		"v2-broken-token":   {objs: flatObjs(500, "obj-%04d"), pageSize: 9, unversioned: true, brokenToken: true},
		"multibyte":         {objs: flatObjs(400, "ключ-%04d-日本"), pageSize: 8},
		"invalid-utf8":      {objs: flatObjs(400, "bad\xff%04d"), pageSize: 8},
		"hot-key-inclusive": {objs: manyVersions("hot", 3000), pageSize: 10, inclusiveMarker: true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			mode := modeVersions
			if c.unversioned {
				mode = modeObjectsV2
			}
			runAdaptive(t, c, mode, []string{}, 6)
		})
	}
}

func TestListRangesAdaptive_HotKeyProbesBounded(t *testing.T) {
	c := &fakeS3{objs: manyVersions("hot", 3000), pageSize: 10, inclusiveMarker: true}
	runAdaptive(t, c, modeVersions, nil, 6)
	assert.LessOrEqual(t, atomic.LoadInt32(&c.probeCalls), int32(maxProbes)) // marked unsplittable after one attempt
}

func TestListRangesAdaptive_SmallBucketsSendNoProbes(t *testing.T) {
	for _, n := range []int{0, 5} { // empty and single-page
		c := &fakeS3{objs: flatObjs(n, "k%02d"), pageSize: 10}
		runAdaptive(t, c, modeVersions, nil, 8)
		assert.Equal(t, int32(0), atomic.LoadInt32(&c.probeCalls), "n=%d", n)
	}
}

func TestListRangesAdaptive_UsesInitialBounds(t *testing.T) {
	c := &fakeS3{objs: hierData(), pageSize: 1}
	runAdaptive(t, c, modeVersions, []string{"demo/", "x/"}, 4)
}

func TestListRangesAdaptive_CancellationNoLeak(t *testing.T) {
	base := runtime.NumGoroutine()
	for _, d := range []struct{ page, probe time.Duration }{{50 * time.Millisecond, 0}, {time.Millisecond, 200 * time.Millisecond}} {
		c := &fakeS3{objs: flatObjs(5000, "obj-%06d"), pageSize: 10, pageDelay: d.page, probeDelay: d.probe}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		_, _, err := listRangesAdaptive(ctx, newLimitedClient(c, 8), "b", nil, 8, modeVersions)
		cancel()
		assert.ErrorIs(t, err, context.DeadlineExceeded)
	}
	// +1: testify's Eventually evaluates the condition in its own goroutine.
	assert.Eventually(t, func() bool { return runtime.NumGoroutine() <= base+1 }, time.Second, 10*time.Millisecond)
}

func TestListRangesAdaptive_S3ErrorPropagates(t *testing.T) {
	c := &fakeS3{objs: flatObjs(500, "obj-%04d"), pageSize: 10, failAfter: 5}
	_, _, err := listRangesAdaptive(context.Background(), c, "b", nil, 4, modeVersions)
	assert.ErrorIs(t, err, errFakeS3)
}

func TestListRangesAdaptive_ProbeErrorsAreNonFatal(t *testing.T) {
	for _, mode := range []listMode{modeVersions, modeObjectsV2} {
		c := &fakeS3{objs: flatObjs(2000, "obj-%09d"), pageSize: 10, unversioned: mode == modeObjectsV2,
			pageDelay: time.Millisecond, failProbes: true}
		rc := runCoordinator(t, c, mode, nil, 8) // exact counts, nil error
		assert.GreaterOrEqual(t, atomic.LoadInt32(&c.probeCalls), int32(1), mode.String())
		rc.mu.Lock()
		assert.True(t, rc.probeFailed, mode.String())
		assert.False(t, rc.steal, mode.String())
		assert.Equal(t, 0, rc.splits, mode.String())
		rc.mu.Unlock()
	}
}

func TestListRangesAdaptive_LazyWorkersNoSplittableWork(t *testing.T) {
	// 4 initial ranges of 5 keys; each finishes on its first 10-key page, so
	// no range is ever splittable and no extra worker starts.
	c := &fakeS3{objs: flatObjs(20, "k%02d"), pageSize: 10, pageDelay: time.Millisecond}
	rc := runCoordinator(t, c, modeVersions, []string{"k04", "k09", "k14"}, 16)
	rc.mu.Lock()
	defer rc.mu.Unlock()
	assert.Equal(t, 4, rc.spawned)
	assert.LessOrEqual(t, atomic.LoadInt32(&c.maxSeen), int32(4))
	assert.Equal(t, int32(0), atomic.LoadInt32(&c.probeCalls))
}

func TestListRangesAdaptive_LazyWorkersGrowWithSplits(t *testing.T) {
	c := &fakeS3{objs: flatObjs(2000, "obj-%09d"), pageSize: 10, pageDelay: time.Millisecond}
	rc := runCoordinator(t, c, modeVersions, nil, 8)
	rc.mu.Lock()
	defer rc.mu.Unlock()
	assert.Greater(t, rc.splits, 0)
	assert.Greater(t, rc.spawned, 1, "a flat bucket starts with 1 worker")
	assert.LessOrEqual(t, rc.spawned, 8)
}

func TestCostGuard(t *testing.T) {
	var g costGuard
	for i := 0; i < 3; i++ {
		g.observePage(100 * time.Millisecond)
		g.observeProbes(1, 10*time.Millisecond)
	}
	assert.False(t, g.tripped())
	for i := 0; i < 10; i++ {
		g.observeProbes(1, 90*time.Millisecond)
	}
	assert.True(t, g.tripped())
	var fresh costGuard
	fresh.observeProbes(1, time.Second)
	assert.False(t, fresh.tripped(), "needs guardMinSamples of each")

	// AWS ListObjectsV2: a probe costs 0.54-0.62 of a page (results-s3.md) and
	// stealing still pays off there, so 0.7 must not trip the guard.
	var aws costGuard
	for i := 0; i < 10; i++ {
		aws.observePage(100 * time.Millisecond)
		aws.observeProbes(1, 70*time.Millisecond)
	}
	assert.False(t, aws.tripped(), "probe at 0.7 of a page keeps stealing on")
}

func TestCostGuard_EWMA(t *testing.T) {
	var g costGuard
	g.observePage(100 * time.Millisecond)
	assert.Equal(t, 100*time.Millisecond, g.pageEWMA, "first sample seeds")
	g.observePage(200 * time.Millisecond)
	assert.Equal(t, 125*time.Millisecond, g.pageEWMA)
	g.observeProbes(4, 40*time.Millisecond)
	assert.Equal(t, 10*time.Millisecond, g.probeEWMA, "per-probe sample")
	g.observeProbes(0, time.Second)
	assert.Equal(t, 1, g.probes, "zero probes ignored")
}

func TestListRangesAdaptive_GuardStopsStealingOnExpensiveProbes(t *testing.T) {
	cheap := &fakeS3{objs: flatObjs(3000, "obj-%06d"), pageSize: 10, pageDelay: 2 * time.Millisecond}
	runAdaptive(t, cheap, modeVersions, nil, 8)
	// probe at 2x a page: far above guardRatio (0.8) even when -race slows page handling
	dear := &fakeS3{objs: flatObjs(3000, "obj-%06d"), pageSize: 10, pageDelay: 2 * time.Millisecond, probeDelay: 4 * time.Millisecond}
	rc := runCoordinator(t, dear, modeVersions, nil, 8) // counts stay exact when the guard trips
	rc.mu.Lock()
	assert.True(t, rc.guard.tripped(), "probe/page EWMA ratio above guardRatio")
	assert.False(t, rc.steal)
	assert.False(t, rc.probeFailed)
	rc.mu.Unlock()
	assert.Less(t, atomic.LoadInt32(&dear.probeCalls), atomic.LoadInt32(&cheap.probeCalls))
	assert.LessOrEqual(t, atomic.LoadInt32(&dear.probeCalls), int32(8*maxProbes), "stealing stops soon after the guard trips")
}

func TestS3UsageInfo_FlatBucketAdaptiveBothModes(t *testing.T) {
	for _, unversioned := range []bool{false, true} {
		c := &fakeS3{objs: flatObjs(600, "flat-%05d"), pageSize: 10, unversioned: unversioned, pageDelay: time.Millisecond}
		summary, err := S3UsageInfo(context.Background(), "us-east-1", c, "bucket", 4)
		require.NoError(t, err)
		assert.Equal(t, float64(600), summary.StorageClasses["STANDARD"].CurrentObjectNumber)
		assert.Equal(t, float64(6000), summary.StorageClasses["STANDARD"].CurrentSize)
		assert.Greater(t, atomic.LoadInt32(&c.maxSeen), int32(1), "flat bucket is listed in parallel")
	}
}

func TestS3UsageInfo_ManyBucketsShareBudget(t *testing.T) {
	c := &fakeS3{objs: flatObjs(400, "obj-%05d"), pageSize: 10, pageDelay: time.Millisecond}
	summary, err := S3UsageInfo(context.Background(), "us-east-1", c, "b1,b2,b3,b4,b5", 3)
	require.NoError(t, err)
	assert.Equal(t, float64(5*400), summary.StorageClasses["STANDARD"].CurrentObjectNumber)
	assert.LessOrEqual(t, atomic.LoadInt32(&c.maxSeen), int32(3))
}

// randomBucket returns 0-800 sorted entries in one of four key shapes. An
// unversioned bucket gets one current version per key and no delete markers.
func randomBucket(rng *rand.Rand, unversioned bool) []fakeObj {
	n := rng.IntN(801)
	var objs []fakeObj
	for i := 0; i < n; i++ {
		var key string
		switch rng.IntN(4) {
		case 0:
			key = fmt.Sprintf("%06d", rng.IntN(100000))
		case 1:
			key = fmt.Sprintf("p%02d/d%02d/%05d", rng.IntN(20), rng.IntN(5), rng.IntN(1000))
		case 2:
			key = fmt.Sprintf("hot/%05d", rng.IntN(2000))
		default:
			key = fmt.Sprintf("日本/ключ-%04d-é", rng.IntN(500))
		}
		objs = append(objs, fakeObj{key: key, version: "v000", size: int64(1 + rng.IntN(50))})
	}
	// Dedupe keys so each has exactly one current version.
	sortFakeObjs(objs)
	uniq := objs[:0]
	for i, o := range objs {
		if i == 0 || o.key != objs[i-1].key {
			uniq = append(uniq, o)
		}
	}
	objs = uniq
	if !unversioned {
		var extra []fakeObj
		for _, o := range objs {
			for v := 1; v <= rng.IntN(4); v++ {
				extra = append(extra, fakeObj{key: o.key, version: fmt.Sprintf("v%03d", v), size: o.size, noncurrent: true, isDelete: rng.IntN(5) == 0})
			}
		}
		objs = append(objs, extra...)
	}
	sortFakeObjs(objs)
	return objs
}

func TestAdaptive_StressMatchesGroundTruth(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	for i := 0; i < 60; i++ {
		unversioned := rng.IntN(3) == 0
		c := &fakeS3{objs: randomBucket(rng, unversioned), pageSize: 1 + rng.IntN(12),
			inclusiveMarker: rng.IntN(2) == 0, unversioned: unversioned}
		mode := modeVersions
		if unversioned {
			mode = modeObjectsV2
		}
		runAdaptive(t, c, mode, randomBounds(rng, c.objs), 1+rng.IntN(32))
	}
}

// randomBounds returns 0-6 sorted, distinct initial bounds: existing keys,
// key prefixes and keys with a suffix, so bounds fall on, between and
// inside keys. Half of the calls return nil.
func randomBounds(rng *rand.Rand, objs []fakeObj) []string {
	if len(objs) == 0 || rng.IntN(2) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for i := rng.IntN(7); i > 0; i-- {
		k := objs[rng.IntN(len(objs))].key
		switch rng.IntN(3) {
		case 1:
			k = k[:1+rng.IntN(len(k))] // may cut a multi-byte rune
		case 2:
			k += "~"
		}
		if !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

func TestListRangesAdaptive_MoreThan1000Prefixes(t *testing.T) {
	// 1,500 top-level prefixes of 10 objects. A delimiter listing returns one
	// 1,000-entry page, so discovery sees only p0000/..p0999/ and the last
	// range holds the 5,000 objects under p1000/..p1499/. Stealing splits it.
	var objs []fakeObj
	for p := 0; p < 1500; p++ {
		objs = append(objs, flatObjs(10, fmt.Sprintf("p%04d/%%02d", p))...)
	}
	for _, mode := range []listMode{modeVersions, modeObjectsV2} {
		// The last range is 5 pages, so a steal must commit within 5 page
		// times. A ListObjectsV2 probe is a full scan of the fake (~2.5 ms under
		// -race locally, several times more on CI), and one split takes several
		// probes. 50 ms pages leave room for that and keep probes far below
		// the guard ratio.
		c := &fakeS3{objs: objs, pageSize: 1000, unversioned: mode == modeObjectsV2, pageDelay: 50 * time.Millisecond}
		lc := newLimitedClient(c, 8)
		raw, err := discoverBoundaries(context.Background(), lc, "b", 8, discoverMaxDepth, mode)
		require.NoError(t, err, mode.String())
		require.Len(t, raw, 1000, mode.String())
		bounds := coalesceBoundaries(raw, 8)
		require.Less(t, bounds[len(bounds)-1], "p1000/", mode.String())

		rc := runCoordinator(t, c, mode, bounds, 8)
		assert.Greater(t, rc.splits, 0, mode.String())
	}
}

func TestListRangesAdaptive_CancelledBeforeStart(t *testing.T) {
	base := runtime.NumGoroutine()
	for _, mode := range []listMode{modeVersions, modeObjectsV2} {
		c := &fakeS3{objs: flatObjs(500, "obj-%04d"), pageSize: 10, unversioned: mode == modeObjectsV2}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, _, err := listRangesAdaptive(ctx, newLimitedClient(c, 8), "b", []string{"obj-0100", "obj-0300"}, 8, mode)
		assert.ErrorIs(t, err, context.Canceled, mode.String())
		assert.Equal(t, int32(0), atomic.LoadInt32(&c.listCalls), "%s: no listing call after cancel", mode)
	}
	// +1: testify's Eventually evaluates the condition in its own goroutine.
	assert.Eventually(t, func() bool { return runtime.NumGoroutine() <= base+1 }, time.Second, 10*time.Millisecond)
}

func TestListRangesAdaptive_StealAttemptCancelledWhenTargetFinishes(t *testing.T) {
	// 5 pages at 1 ms each; one probe takes 200 ms. A steal attempt starts
	// after page 1 and must stop when the only range finishes.
	c := &fakeS3{objs: flatObjs(50, "obj-%04d"), pageSize: 10, unversioned: true, pageDelay: time.Millisecond, probeDelay: 200 * time.Millisecond}
	start := time.Now()
	runAdaptive(t, c, modeObjectsV2, nil, 4)
	assert.Less(t, time.Since(start), 1500*time.Millisecond, "a full attempt is 8 x 200 ms")
	assert.LessOrEqual(t, atomic.LoadInt32(&c.probeCalls), int32(4))
}

func TestListRangesAdaptive_GuardTripCancelsInflightAttempts(t *testing.T) {
	c := &fakeS3{objs: flatObjs(50, "obj-%04d"), pageSize: 10, probeDelay: 10 * time.Second}
	rc := &rangeCoordinator{client: c, bucket: "b", mode: modeVersions, steal: true}
	rc.cond = sync.NewCond(&rc.mu)
	target := &activeRange{curKey: "obj-0009", pages: 1}
	rc.active = []*activeRange{target}

	type result struct {
		child *activeRange
		err   error
	}
	got := make(chan result, 1)
	go func() {
		rc.mu.Lock()
		child, err := rc.stealRange(context.Background(), target)
		rc.mu.Unlock()
		got <- result{child, err}
	}()
	require.Eventually(t, func() bool { return atomic.LoadInt32(&c.probeCalls) >= 1 }, time.Second, time.Millisecond)

	rc.mu.Lock()
	for i := 0; i < guardMinSamples; i++ {
		rc.guard.observePage(time.Millisecond)
		rc.guard.observeProbes(1, time.Second)
	}
	rc.checkGuard()
	rc.mu.Unlock()

	select {
	case r := <-got:
		require.NoError(t, r.err)
		assert.Nil(t, r.child)
	case <-time.After(2 * time.Second):
		t.Fatal("guard trip did not cancel the in-flight attempt")
	}
	rc.mu.Lock()
	defer rc.mu.Unlock()
	assert.Equal(t, 1, rc.stale)
	assert.False(t, target.splitting)
	assert.False(t, target.unsplittable)
}

func TestLimitedClient_CallTimerExcludesQueueWait(t *testing.T) {
	c := &fakeS3{objs: flatObjs(5, "k%02d"), pageSize: 10, pageDelay: 20 * time.Millisecond}
	lc := newLimitedClient(c, 1).(*limitedClient)
	require.NoError(t, lc.sem.Acquire(context.Background(), 1)) // another bucket holds the budget

	ctx, tm := withCallTimer(context.Background())
	start := time.Now()
	done := make(chan error, 1)
	go func() {
		_, err := lc.ListObjectVersions(ctx, &s3.ListObjectVersionsInput{Bucket: aws.String("b")})
		done <- err
	}()
	time.Sleep(150 * time.Millisecond)
	lc.sem.Release(1)
	require.NoError(t, <-done)

	assert.GreaterOrEqual(t, time.Since(start), 150*time.Millisecond)
	assert.GreaterOrEqual(t, tm.elapsed(start), 20*time.Millisecond)
	assert.Less(t, tm.elapsed(start), 120*time.Millisecond, "queue wait must not count as call time")
}

func TestListRangesAdaptive_GuardIgnoresSharedBudgetWait(t *testing.T) {
	// Probes cost a quarter of a page. Six flat buckets share a budget of 8,
	// so calls queue behind each other; the guard must not trip on that wait.
	c := &fakeS3{objs: flatObjs(1500, "obj-%06d"), pageSize: 10, pageDelay: 8 * time.Millisecond, probeDelay: 2 * time.Millisecond}
	lc := newLimitedClient(c, 8)
	var rcs []*rangeCoordinator
	for i := 0; i < 6; i++ {
		rcs = append(rcs, newRangeCoordinator(lc, fmt.Sprintf("b%d", i), nil, 8, modeVersions))
	}
	want, wantDM := expectCounts(c.objs, modeVersions)
	var wg sync.WaitGroup
	for _, rc := range rcs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sc, dm, err := rc.run(context.Background())
			assert.NoError(t, err)
			assert.Equal(t, want, sc)
			assert.Equal(t, wantDM, dm)
		}()
	}
	wg.Wait()
	for _, rc := range rcs {
		assert.True(t, rc.steal, "bucket %s: guard tripped (probe=%v page=%v)", rc.bucket, rc.guard.probeEWMA, rc.guard.pageEWMA)
		assert.Greater(t, rc.splits, 0, rc.bucket)
	}
}

func TestStealRange_BudgetOutRetriesAfterProgress(t *testing.T) {
	// Keys after curKey differ from it only in the last of 1,004 runes, so
	// the threshold search needs about 10 probes, more than maxProbes, and
	// every attempt runs out of budget without a hit.
	prefix := strings.Repeat("a", 1000)
	c := &fakeS3{objs: flatObjs(200, prefix+"%04d"), pageSize: 10}
	rc := &rangeCoordinator{client: c, bucket: "b", mode: modeVersions, steal: true}
	rc.cond = sync.NewCond(&rc.mu)
	target := &activeRange{curKey: prefix + "0190", pages: 1}
	target.alpha.add(prefix + "0123456789")
	rc.active = []*activeRange{target}

	rc.mu.Lock()
	defer rc.mu.Unlock()
	for i := 1; i < maxBudgetOuts; i++ {
		child, err := rc.stealRange(context.Background(), target)
		require.NoError(t, err)
		require.Nil(t, child)
		assert.False(t, target.unsplittable, "attempt %d", i)
		assert.Equal(t, i, target.budgetOuts)
		assert.False(t, target.canSplit(), "no retry before curKey moves")
		target.curKey = fmt.Sprintf("%s%04d", prefix, 190+i) // the owner listed more keys
		assert.True(t, target.canSplit(), "retry after curKey moves")
	}
	child, err := rc.stealRange(context.Background(), target)
	require.NoError(t, err)
	require.Nil(t, child)
	assert.True(t, target.unsplittable, "unsplittable after maxBudgetOuts attempts")
	assert.Equal(t, 1, rc.unsplittable)
	assert.Equal(t, maxBudgetOuts-1, rc.stale)
}
