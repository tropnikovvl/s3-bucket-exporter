package controllers

import (
	"context"
	"sort"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPager_VersionsMergesSortedAcrossPages(t *testing.T) {
	client := &fakeS3{objs: rangeData(), pageSize: 2}
	p := newPager(client, "bucket", "", modeVersions)
	var keys []string
	for {
		es, truncated, err := p.next(context.Background())
		require.NoError(t, err)
		for _, e := range es {
			keys = append(keys, e.key)
		}
		if !truncated {
			break
		}
	}
	assert.True(t, sort.StringsAreSorted(keys))
	assert.Len(t, keys, len(rangeData()))
}

func TestPager_ObjectsV2TokenlessResume(t *testing.T) {
	client := &fakeS3{objs: unversionedData(), pageSize: 1, unversioned: true, brokenToken: true}
	p := newPager(client, "bucket", "", modeObjectsV2)
	n := 0
	for {
		es, truncated, err := p.next(context.Background())
		require.NoError(t, err)
		n += len(es)
		if !truncated {
			break
		}
	}
	assert.Equal(t, 4, n)
}
