package main

import (
	"fmt"
	"strings"
)

// listingCounts is what one S3UsageInfo run reports for the bench bucket.
type listingCounts struct {
	current, noncurrent, deleteMarkers, size float64
}

// expectedCounts derives the listing result of a bucket seeded by seedBucket.
// A delete marker turns its key's current version noncurrent, and every extra
// PUT leaves one more noncurrent version, so:
//
//	current    = objects - deleteMarkers
//	noncurrent = versions + deleteMarkers
//	size       = (objects + versions) * objSize
//
// selectEven marks at most one entry per object, so versions and delete
// markers cap at objects.
func expectedCounts(objects, objSize, versions, deleteMarkers int) listingCounts {
	versions = min(max(versions, 0), objects)
	deleteMarkers = min(max(deleteMarkers, 0), objects)
	return listingCounts{
		current:       float64(objects - deleteMarkers),
		noncurrent:    float64(versions + deleteMarkers),
		deleteMarkers: float64(deleteMarkers),
		size:          float64(objects+versions) * float64(objSize),
	}
}

// checkCounts returns an error naming every field where got differs from want.
func checkCounts(got, want listingCounts) error {
	var diffs []string
	add := func(name string, g, w float64) {
		if g != w {
			diffs = append(diffs, fmt.Sprintf("%s=%.0f want %.0f", name, g, w))
		}
	}
	add("objects", got.current, want.current)
	add("versions", got.noncurrent, want.noncurrent)
	add("deleteMarkers", got.deleteMarkers, want.deleteMarkers)
	add("size", got.size, want.size)
	if len(diffs) == 0 {
		return nil
	}
	return fmt.Errorf("counts do not match the seeded data: %s", strings.Join(diffs, ", "))
}
