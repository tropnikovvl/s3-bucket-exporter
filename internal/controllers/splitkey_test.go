package controllers

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func checkMid(t *testing.T, low, high, mid string) {
	t.Helper()
	assert.True(t, low < mid && mid < high, "%q < %q < %q", low, mid, high)
	assert.True(t, utf8.ValidString(mid))
	assert.LessOrEqual(t, len(mid), maxKeyBytes)
	for _, r := range mid {
		assert.True(t, isSafeRune(r), "unsafe rune %U in %q", r, mid)
	}
}

func TestMidpoint_Invariants(t *testing.T) {
	digits := []rune("0123456789")
	cases := []struct {
		low, high string
		alpha     []rune
	}{
		{"a", "c", nil}, {"a", "b", nil}, {"", "z", nil},
		{"obj-000", "obj-999", digits}, {"prefix/", "prefix/sub/", nil},
		{"a", "a!", nil}, {"я", "яя", nil}, {"日", "本", nil},
		{"a\uD7FF", "a\uE001", nil}, {strings.Repeat("x", 1020), strings.Repeat("x", 1020) + "y", nil},
	}
	for _, tc := range cases {
		mid, ok := midpoint(tc.low, tc.high, tc.alpha)
		require.True(t, ok, "midpoint(%q, %q)", tc.low, tc.high)
		checkMid(t, tc.low, tc.high, mid)
	}
}

func TestMidpoint_DigitAlphabetSplitsNearMiddle(t *testing.T) {
	mid, ok := midpoint("obj-000000999", "obj-0001", []rune("0123456789"))
	require.True(t, ok)
	assert.Equal(t, "obj-00005", mid) // spec §7 worked example
}

func TestMidpoint_Rejects(t *testing.T) {
	_, ok := midpoint("a\xff", "b", nil) // invalid UTF-8
	assert.False(t, ok)
	_, ok = midpoint("a", "a ", nil) // nothing safe strictly between "a" and "a" + 0x20
	assert.False(t, ok)
	_, ok = midpoint(strings.Repeat("x", 1024), strings.Repeat("x", 1024)+"y", nil) // over the length cap
	assert.False(t, ok)
	_, ok = midpoint("b", "a", nil) // low >= high
	assert.False(t, ok)
	_, ok = midpoint("\x01a", "\x01b", nil) // unsafe rune in the shared prefix of the result
	assert.False(t, ok)
}

func TestBumpAndSucc(t *testing.T) {
	digits := []rune("0123456789")
	b, ok := bump("obj-0001", 8, digits)
	require.True(t, ok)
	assert.Equal(t, "obj-0002", b)
	b, ok = bump("obj-0009", 8, digits)
	require.True(t, ok)
	assert.Equal(t, "obj-000:", b) // past the alphabet: next safe rune
	r, ok := succ(0xD7FF, nil)
	require.True(t, ok)
	assert.Equal(t, rune(0xE000), r) // skips surrogates
	_, ok = succ(0x10FFFF, nil)
	assert.False(t, ok)
	_, ok = bump("bad\xff1", 2, nil) // invalid UTF-8 is never bumped
	assert.False(t, ok)
	_, ok = bump("x\x01y", 3, nil) // unsafe rune in the kept prefix
	assert.False(t, ok)
	_, ok = bump("abc", 0, nil)
	assert.False(t, ok)
	_, ok = bump("abc", 4, nil)
	assert.False(t, ok)
	for p := 2; p <= 8; p++ { // strictly decreasing in p, always > s
		hi, _ := bump("obj-0001", p-1, digits)
		lo, _ := bump("obj-0001", p, digits)
		assert.True(t, "obj-0001" < lo && lo < hi)
	}
}

func FuzzMidpoint(f *testing.F) {
	f.Add("a", "b")
	f.Add("obj-1", "obj-9")
	f.Fuzz(func(t *testing.T, low, high string) {
		if !utf8.ValidString(low) || !utf8.ValidString(high) || low >= high {
			t.Skip()
		}
		if mid, ok := midpoint(low, high, nil); ok {
			checkMid(t, low, high, mid)
		}
	})
}

func TestRuneSet_CapAndSafety(t *testing.T) {
	var s runeSet
	s.add("ab\x01\uFFFE")
	assert.Equal(t, []rune{'a', 'b'}, s.sorted())
	c := s.clone()
	for r := rune(0x100); r < 0x100+2*alphaCap; r++ {
		s.add(string(r))
	}
	assert.Len(t, s.sorted(), alphaCap)
	assert.Len(t, c.sorted(), 2) // clone is independent
}

func flatObjs(n int, format string) []fakeObj {
	objs := make([]fakeObj, n)
	for i := range objs {
		objs[i] = fakeObj{key: fmt.Sprintf(format, i), version: "v1", size: 10}
	}
	return objs
}

func TestFindSplitPoint(t *testing.T) {
	digits := []rune("0123456789-obj")
	for _, mode := range []listMode{modeVersions, modeObjectsV2} {
		t.Run(mode.String(), func(t *testing.T) {
			mk := func(objs []fakeObj, incl bool) *fakeS3 {
				return &fakeS3{objs: objs, pageSize: 1000, unversioned: mode == modeObjectsV2, inclusiveMarker: incl}
			}

			c := mk(flatObjs(1000, "obj-%09d"), false) // bounded, dense digits
			r, err := findSplitPoint(context.Background(), c, "b", mode, "obj-000000099", "obj-000000999", digits)
			require.NoError(t, err)
			require.True(t, r.found)
			assert.True(t, "obj-000000099" < r.key && r.key < "obj-000000999")
			assert.LessOrEqual(t, r.probes, 2)

			c = mk(flatObjs(1000, "tenant-01/logs/2026-11-19/event-%06d"), false) // unbounded, long prefix
			r, err = findSplitPoint(context.Background(), c, "b", mode, "tenant-01/logs/2026-11-19/event-000005", "", digits)
			require.NoError(t, err)
			require.True(t, r.found)
			assert.Greater(t, r.key, "tenant-01/logs/2026-11-19/event-000005")
			assert.LessOrEqual(t, r.probes, maxProbes)
			assert.Equal(t, int32(r.probes), c.probeCalls)

			c = mk(flatObjs(10, "k%02d"), false) // empty tail: nothing above lo
			r, err = findSplitPoint(context.Background(), c, "b", mode, "k09", "", nil)
			require.NoError(t, err)
			assert.False(t, r.found)
			assert.LessOrEqual(t, r.probes, maxProbes)
		})
	}
}

func TestFindSplitPoint_SingleKeyManyVersionsInclusive(t *testing.T) {
	objs := make([]fakeObj, 50)
	for i := range objs {
		objs[i] = fakeObj{key: "same-key", version: fmt.Sprintf("v%02d", i), size: 1}
	}
	c := &fakeS3{objs: objs, pageSize: 1000, inclusiveMarker: true}
	r, err := findSplitPoint(context.Background(), c, "b", modeVersions, "same-key", "", nil)
	require.NoError(t, err)
	assert.False(t, r.found)
}

func TestFindSplitPoint_PropagatesContextError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c := &fakeS3{objs: flatObjs(10, "k%02d"), pageSize: 1000, probeDelay: time.Second}
	_, err := findSplitPoint(ctx, c, "b", modeVersions, "k01", "k09", nil)
	assert.ErrorIs(t, err, context.Canceled)
}

func TestFindSplitPoint_ProbeTime(t *testing.T) {
	c := &fakeS3{objs: flatObjs(100, "k%03d"), pageSize: 1000, probeDelay: 20 * time.Millisecond}
	r, err := findSplitPoint(context.Background(), c, "b", modeVersions, "k010", "k090", nil)
	require.NoError(t, err)
	require.True(t, r.found)
	assert.GreaterOrEqual(t, r.probeTime, time.Duration(r.probes)*20*time.Millisecond)
}

func TestFindSplitPoint_BoundedNoKeysAboveMid(t *testing.T) {
	// Keys cluster just above lo; first midpoints miss, later ones hit or budget ends.
	objs := []fakeObj{{key: "a000", version: "v", size: 1}, {key: "a001", version: "v", size: 1}, {key: "a002", version: "v", size: 1}}
	c := &fakeS3{objs: objs, pageSize: 1000}
	r, err := findSplitPoint(context.Background(), c, "b", modeVersions, "a000", "a002", []rune("a0123"))
	require.NoError(t, err)
	if r.found {
		assert.True(t, "a000" < r.key && r.key < "a002")
	}
	assert.LessOrEqual(t, r.probes, maxProbes)
}

func TestFindSplitPoint_UnboundedKeysFarAbove(t *testing.T) {
	objs := []fakeObj{{key: "a", version: "v", size: 1}, {key: "zzz", version: "v", size: 1}, {key: "zzzz", version: "v", size: 1}}
	c := &fakeS3{objs: objs, pageSize: 1000, unversioned: false}
	r, err := findSplitPoint(context.Background(), c, "b", modeVersions, "a", "", []rune("az"))
	require.NoError(t, err)
	require.True(t, r.found)
	assert.Greater(t, r.key, "a")
	assert.Less(t, r.key, "zzzz")
	// (key, inf) must be non-empty
	assert.Less(t, r.key, "zzzz")
}

func TestFindSplitPoint_BoundedNarrowSliceZeroPadded(t *testing.T) {
	// Nested layout near the end of a range: the remaining keys sit in a
	// narrow slice just above lo, far below hi.
	var objs []fakeObj
	for i := 299700; i <= 299999; i++ {
		objs = append(objs, fakeObj{key: fmt.Sprintf("p00009/%09d", i), version: "v1", size: 10})
	}
	for i := 0; i < 300; i++ {
		objs = append(objs, fakeObj{key: fmt.Sprintf("p00010/%09d", i), version: "v1", size: 10})
	}
	const lo, hi = "p00009/000299750", "p00010/" // alpha below is sorted, as runeSet.sorted returns it
	for _, mode := range []listMode{modeVersions, modeObjectsV2} {
		c := &fakeS3{objs: objs, pageSize: 1000, unversioned: mode == modeObjectsV2}
		r, err := findSplitPoint(context.Background(), c, "b", mode, lo, hi, []rune("/0123456789p"))
		require.NoError(t, err)
		require.True(t, r.found, "%v: probes=%d", mode, r.probes)
		assert.True(t, lo < r.key && r.key < hi, "%q", r.key)
		nonEmpty := false
		for _, o := range objs {
			if o.key > r.key && o.key <= hi {
				nonEmpty = true
			}
		}
		assert.True(t, nonEmpty, "(%q, %q] must hold a key", r.key, hi)
		assert.LessOrEqual(t, r.probes, 5)
	}
}
