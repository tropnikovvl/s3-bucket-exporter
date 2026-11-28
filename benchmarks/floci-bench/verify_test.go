package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExpectedCounts(t *testing.T) {
	// Defaults: 300k objects, 30k extra versions, 10k delete markers, 1 KiB.
	// floci/AWS runs print objects=290000 versions=40000 deleteMarkers=10000 size=322.27 MiB.
	got := expectedCounts(300000, 1024, 30000, 10000)
	assert.Equal(t, listingCounts{current: 290000, noncurrent: 40000, deleteMarkers: 10000, size: 330000 * 1024}, got)

	// Unversioned seed: every object is current.
	got = expectedCounts(300000, 1024, 0, 0)
	assert.Equal(t, listingCounts{current: 300000, size: 300000 * 1024}, got)

	// selectEven picks at most one entry per object, so counts cap at -objects.
	got = expectedCounts(10, 1, 50, 50)
	assert.Equal(t, listingCounts{current: 0, noncurrent: 20, deleteMarkers: 10, size: 20}, got)
}

func TestCheckCounts(t *testing.T) {
	want := listingCounts{current: 290000, noncurrent: 40000, deleteMarkers: 10000, size: 330000 * 1024}
	require.NoError(t, checkCounts(want, want))

	got := want
	got.current--
	err := checkCounts(got, want)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "objects=289999 want 290000")

	got = want
	got.size += 1024
	assert.ErrorContains(t, checkCounts(got, want), "size=")
}
