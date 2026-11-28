package controllers

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	log "github.com/sirupsen/logrus"
	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/semaphore"
)

const (
	bucketDelimiter  = "/"
	discoverMaxDepth = 8
)

// listMode selects the S3 API used to list a bucket.
type listMode int

const (
	// modeVersions lists every version and delete marker (ListObjectVersions).
	modeVersions listMode = iota
	// modeObjectsV2 lists current objects only (ListObjectsV2); used for
	// buckets that have never had versioning enabled.
	modeObjectsV2
)

func (m listMode) String() string {
	if m == modeObjectsV2 {
		return "ListObjectsV2"
	}
	return "ListObjectVersions"
}

// limitedClient bounds concurrent S3 listing calls to a shared budget,
// implementing the single global concurrency budget (Model A).
type limitedClient struct {
	S3ClientInterface
	sem *semaphore.Weighted
}

func newLimitedClient(c S3ClientInterface, maxConcurrency int) S3ClientInterface {
	return &limitedClient{S3ClientInterface: c, sem: semaphore.NewWeighted(int64(maxConcurrency))}
}

func (l *limitedClient) ListObjectVersions(ctx context.Context, in *s3.ListObjectVersionsInput, optFns ...func(*s3.Options)) (*s3.ListObjectVersionsOutput, error) {
	if err := l.sem.Acquire(ctx, 1); err != nil {
		return nil, err
	}
	defer l.sem.Release(1)
	defer recordCall(ctx, time.Now()) // starts after Acquire: queue wait is excluded
	return l.S3ClientInterface.ListObjectVersions(ctx, in, optFns...)
}

func (l *limitedClient) ListObjectsV2(ctx context.Context, in *s3.ListObjectsV2Input, optFns ...func(*s3.Options)) (*s3.ListObjectsV2Output, error) {
	if err := l.sem.Acquire(ctx, 1); err != nil {
		return nil, err
	}
	defer l.sem.Release(1)
	defer recordCall(ctx, time.Now()) // starts after Acquire: queue wait is excluded
	return l.S3ClientInterface.ListObjectsV2(ctx, in, optFns...)
}

func (l *limitedClient) GetBucketVersioning(ctx context.Context, in *s3.GetBucketVersioningInput, optFns ...func(*s3.Options)) (*s3.GetBucketVersioningOutput, error) {
	if err := l.sem.Acquire(ctx, 1); err != nil {
		return nil, err
	}
	defer l.sem.Release(1)
	return l.S3ClientInterface.GetBucketVersioning(ctx, in, optFns...)
}

// callTimer collects the time spent inside S3 calls made with its context,
// measured after limitedClient acquires the budget. The cost guard uses it so
// that time queued behind other buckets does not count as page or probe
// latency.
type callTimer struct {
	d   time.Duration
	set bool // a limitedClient call recorded into d
}

type callTimerKey struct{}

// withCallTimer returns a context whose limitedClient calls record into the
// returned timer. A context and its timer serve one goroutine at a time.
func withCallTimer(ctx context.Context) (context.Context, *callTimer) {
	t := &callTimer{}
	return context.WithValue(ctx, callTimerKey{}, t), t
}

// elapsed returns the recorded call time, or the wall time since start when
// no limitedClient recorded one (an unwrapped client).
func (t *callTimer) elapsed(start time.Time) time.Duration {
	if t.set {
		return t.d
	}
	return time.Since(start)
}

func recordCall(ctx context.Context, start time.Time) {
	if t, ok := ctx.Value(callTimerKey{}).(*callTimer); ok {
		t.d += time.Since(start)
		t.set = true
	}
}

// listRange lists the half-open range (lo, hi] of a bucket to completion with
// the API selected by mode. lo == "" starts at the first key; hi == "" lists to
// the end. It returns per-storage-class metrics and the delete-marker count.
func listRange(ctx context.Context, client S3ClientInterface, bucket, lo, hi string, mode listMode) (map[string]StorageClassMetrics, float64, error) {
	storageClasses := make(map[string]StorageClassMetrics)
	var deleteMarkers float64
	p := newPager(client, bucket, lo, mode)
	for {
		es, truncated, err := p.next(ctx)
		if err != nil {
			return nil, 0, err
		}
		crossed := false
		for _, e := range es {
			skip, stop := rangeCheck(e.key, lo, hi)
			if stop {
				crossed = true
				break
			}
			if skip {
				continue
			}
			if e.deleteMarker {
				deleteMarkers++
				continue
			}
			addObject(storageClasses, e.storageClass, e.size, e.current)
		}
		if crossed || !truncated {
			return storageClasses, deleteMarkers, nil
		}
	}
}

// rangeCheck places key relative to the half-open range (lo, hi]: stop when
// the key is past hi, skip when it is at or below lo. The lower bound is
// enforced here because AWS treats KeyMarker/StartAfter as exclusive, but some
// S3-compatible backends return the marker key itself, which would
// double-count a boundary key across adjacent ranges.
func rangeCheck(key, lo, hi string) (skip, stop bool) {
	if hi != "" && key > hi {
		return false, true
	}
	return lo != "" && key <= lo, false
}

// addObject counts one object (or object version) of size bytes under its
// storage class; an empty class is reported as STANDARD.
func addObject(storageClasses map[string]StorageClassMetrics, storageClass string, size int64, current bool) {
	if storageClass == "" {
		storageClass = "STANDARD"
	}
	m := storageClasses[storageClass]
	if current {
		m.CurrentSize += float64(size)
		m.CurrentObjectNumber++
	} else {
		m.NoncurrentSize += float64(size)
		m.NoncurrentObjectNumber++
	}
	storageClasses[storageClass] = m
}

// mergeStorageClasses adds every metric in src into dst.
func mergeStorageClasses(dst, src map[string]StorageClassMetrics) {
	for sc, m := range src {
		d := dst[sc]
		d.CurrentSize += m.CurrentSize
		d.CurrentObjectNumber += m.CurrentObjectNumber
		d.NoncurrentSize += m.NoncurrentSize
		d.NoncurrentObjectNumber += m.NoncurrentObjectNumber
		dst[sc] = d
	}
}

// logListError logs a failed listing call: a cancelled or expired scrape is a
// warning, anything else an error.
func logListError(bucket, what string, err error) {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		log.Warnf("Listing aborted for bucket %s: scrape deadline exceeded", bucket)
		return
	}
	log.Errorf("Failed to list %s for bucket %s: %v", what, bucket, err)
}

// listChildPrefixes returns the CommonPrefixes directly under prefix from one
// unpaginated delimiter listing made with the API selected by mode.
func listChildPrefixes(ctx context.Context, client S3ClientInterface, bucket, prefix string, mode listMode) ([]string, error) {
	var cps []types.CommonPrefix
	if mode == modeObjectsV2 {
		page, err := client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{
			Bucket:    aws.String(bucket),
			Prefix:    aws.String(prefix),
			Delimiter: aws.String(bucketDelimiter),
		})
		if err != nil {
			return nil, err
		}
		cps = page.CommonPrefixes
	} else {
		page, err := client.ListObjectVersions(ctx, &s3.ListObjectVersionsInput{
			Bucket:    aws.String(bucket),
			Prefix:    aws.String(prefix),
			Delimiter: aws.String(bucketDelimiter),
		})
		if err != nil {
			return nil, err
		}
		cps = page.CommonPrefixes
	}
	var out []string
	for _, cp := range cps {
		out = append(out, aws.ToString(cp.Prefix))
	}
	return out, nil
}

// discoverBoundaries walks the delimiter "directory" tree level by level,
// listing each level's prefixes in parallel (concurrency bounded by the limited
// client), collecting child prefixes as candidate split points until it has
// `target` of them or runs out (bounded by maxDepth). It counts no objects.
func discoverBoundaries(ctx context.Context, client S3ClientInterface, bucket string, target, maxDepth int, mode listMode) ([]string, error) {
	level := []string{""}
	seen := map[string]bool{}
	var boundaries []string

	for depth := 0; depth < maxDepth && len(level) > 0 && len(boundaries) < target; depth++ {
		childrenOf := make([][]string, len(level))
		g, gctx := errgroup.WithContext(ctx)
		for i, prefix := range level {
			g.Go(func() error {
				// One (unpaginated) page per prefix: cheap, and only the first ~1000
				// child prefixes are sampled. This affects shard balance for very wide
				// levels, never coverage — ranges always tile the keyspace completely.
				ch, err := listChildPrefixes(gctx, client, bucket, prefix, mode)
				if err != nil {
					return err
				}
				childrenOf[i] = ch
				return nil
			})
		}
		if err := g.Wait(); err != nil {
			return nil, err
		}

		var next []string
		for _, ch := range childrenOf {
			for _, c := range ch {
				if seen[c] {
					continue
				}
				seen[c] = true
				boundaries = append(boundaries, c)
				next = append(next, c)
			}
		}
		level = next
	}

	sort.Strings(boundaries)
	return boundaries, nil
}

// coalesceBoundaries reduces sorted candidates to at most shards-1 evenly-spaced
// split points. With fewer candidates than shards, returns them all.
func coalesceBoundaries(sorted []string, shards int) []string {
	if shards < 2 || len(sorted) == 0 {
		return nil
	}
	if len(sorted) < shards {
		return sorted
	}
	out := make([]string, 0, shards-1)
	for i := 1; i < shards; i++ {
		out = append(out, sorted[len(sorted)*i/shards])
	}
	return out
}
