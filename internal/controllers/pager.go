package controllers

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	log "github.com/sirupsen/logrus"
)

// entry is one listed object, object version or delete marker.
type entry struct {
	key          string
	size         int64
	storageClass string
	current      bool
	deleteMarker bool
}

// pager lists a bucket forward from a lower bound, one API page per call.
// It does no hi filtering and may return keys <= lo on backends whose markers
// are inclusive; range filtering stays with the caller. After next reports
// truncated == false, callers must not call it again.
type pager interface {
	next(ctx context.Context) (entries []entry, truncated bool, err error)
}

// newPager returns a pager that starts after lo ("" starts at the first key)
// using the API selected by mode.
func newPager(client S3ClientInterface, bucket, lo string, mode listMode) pager {
	if mode == modeObjectsV2 {
		p := &objectsV2Pager{client: client, bucket: bucket, floor: lo}
		if lo != "" {
			p.startAfter = aws.String(lo)
		}
		return p
	}
	p := &versionsPager{client: client, bucket: bucket}
	if lo != "" {
		p.keyMarker = aws.String(lo)
	}
	return p
}

// versionsPager pages ListObjectVersions, carrying both KeyMarker and
// VersionIdMarker so versions of a key that straddle a page boundary are kept.
type versionsPager struct {
	client                   S3ClientInterface
	bucket                   string
	keyMarker, versionMarker *string
}

func (p *versionsPager) next(ctx context.Context) ([]entry, bool, error) {
	page, err := p.client.ListObjectVersions(ctx, &s3.ListObjectVersionsInput{
		Bucket:          aws.String(p.bucket),
		KeyMarker:       p.keyMarker,
		VersionIdMarker: p.versionMarker,
	})
	if err != nil {
		logListError(p.bucket, "object versions", err)
		return nil, false, err
	}

	es := make([]entry, 0, len(page.Versions)+len(page.DeleteMarkers))
	for _, v := range page.Versions {
		es = append(es, entry{
			key:          aws.ToString(v.Key),
			size:         aws.ToInt64(v.Size),
			storageClass: string(v.StorageClass),
			current:      aws.ToBool(v.IsLatest),
		})
	}
	for _, dm := range page.DeleteMarkers {
		es = append(es, entry{key: aws.ToString(dm.Key), deleteMarker: true})
	}
	slices.SortStableFunc(es, func(a, b entry) int { return cmp.Compare(a.key, b.key) })

	truncated := aws.ToBool(page.IsTruncated)
	if truncated {
		p.keyMarker = page.NextKeyMarker
		p.versionMarker = page.NextVersionIdMarker
	}
	return es, truncated, nil
}

// objectsV2Pager pages ListObjectsV2. StartAfter carries the lower bound on the
// first request, ContinuationToken on the rest.
type objectsV2Pager struct {
	client            S3ClientInterface
	bucket            string
	startAfter, token *string
	// floor is the exclusive lower bound enforced after a tokenless resume
	// (StartAfter may be inclusive): lo, or the last key already returned.
	floor   string
	resumed bool
}

func (p *objectsV2Pager) next(ctx context.Context) ([]entry, bool, error) {
	page, err := p.client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{
		Bucket:            aws.String(p.bucket),
		StartAfter:        p.startAfter,
		ContinuationToken: p.token,
	})
	if err != nil {
		logListError(p.bucket, "objects", err)
		return nil, false, err
	}

	es := make([]entry, 0, len(page.Contents))
	lastKey := ""
	for _, obj := range page.Contents {
		lastKey = aws.ToString(obj.Key)
		es = append(es, entry{
			key:          lastKey,
			size:         aws.ToInt64(obj.Size),
			storageClass: string(obj.StorageClass),
			current:      true,
		})
	}

	if p.resumed && lastKey <= p.floor {
		return nil, false, fmt.Errorf("bucket %s: ListObjectsV2 made no progress after resuming at %q", p.bucket, p.floor)
	}
	if p.resumed {
		// An inclusive StartAfter repeats the last key already returned; drop
		// keys at or below the floor so the caller never counts them twice.
		es = slices.DeleteFunc(es, func(e entry) bool { return e.key <= p.floor })
	}
	p.resumed = false
	if !aws.ToBool(page.IsTruncated) {
		return es, false, nil
	}
	if aws.ToString(page.NextContinuationToken) == "" {
		// Some backends omit the token on truncated pages: resume after the
		// last key seen, or fail rather than report a partial count.
		if lastKey == "" {
			return nil, false, fmt.Errorf("bucket %s: truncated ListObjectsV2 page with no continuation token and no keys", p.bucket)
		}
		log.Debugf("Bucket %s: truncated ListObjectsV2 page without a continuation token, resuming after %q", p.bucket, lastKey)
		p.startAfter, p.token = aws.String(lastKey), nil
		p.floor, p.resumed = lastKey, true
		return es, true, nil
	}
	p.startAfter = nil
	p.token = page.NextContinuationToken
	return es, true, nil
}
