package controllers

import (
	"context"
	"sort"
	"time"
	"unicode/utf8"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

const (
	// maxKeyBytes is the S3 key length limit; synthetic markers must not exceed it.
	maxKeyBytes = 1024
	// alphaCap bounds the number of distinct runes a runeSet keeps.
	alphaCap = 256

	minSafeRune  = 0x20
	maxRune      = 0x10FFFF
	fallbackRune = 0x10FFFD
)

// isSafeRune reports whether r may appear in a synthetic marker: an XML 1.0
// Char at or above 0x20 (no surrogates, no U+FFFE/U+FFFF).
func isSafeRune(r rune) bool {
	return r >= minSafeRune && r <= maxRune &&
		(r < 0xD800 || r > 0xDFFF) && r != 0xFFFE && r != 0xFFFF
}

// runeSet collects up to alphaCap distinct safe runes seen in keys.
type runeSet struct {
	m map[rune]struct{}
}

func (s *runeSet) add(key string) {
	if s.full() {
		return
	}
	for i := 0; i < len(key); {
		r, w := utf8.DecodeRuneInString(key[i:])
		i += w
		if r == utf8.RuneError && w == 1 {
			continue
		}
		if !isSafeRune(r) {
			continue
		}
		if _, ok := s.m[r]; ok {
			continue
		}
		if len(s.m) >= alphaCap {
			return
		}
		if s.m == nil {
			s.m = make(map[rune]struct{})
		}
		s.m[r] = struct{}{}
	}
}

func (s runeSet) full() bool { return len(s.m) >= alphaCap }

// merge adds the runes of o, up to alphaCap.
func (s *runeSet) merge(o runeSet) {
	for r := range o.m {
		if s.full() {
			return
		}
		if s.m == nil {
			s.m = make(map[rune]struct{}, len(o.m))
		}
		s.m[r] = struct{}{}
	}
}

func (s runeSet) sorted() []rune {
	out := make([]rune, 0, len(s.m))
	for r := range s.m {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func (s runeSet) clone() runeSet {
	c := runeSet{}
	if len(s.m) > 0 {
		c.m = make(map[rune]struct{}, len(s.m))
		for r := range s.m {
			c.m[r] = struct{}{}
		}
	}
	return c
}

// effectiveAlpha returns the safe runes of alpha (sorted ascending), or
// printable ASCII 0x20..0x7E when none remain.
func effectiveAlpha(alpha []rune) []rune {
	out := make([]rune, 0, len(alpha))
	for _, r := range alpha {
		if isSafeRune(r) {
			out = append(out, r)
		}
	}
	if len(out) > 0 {
		return out
	}
	out = make([]rune, 0, 0x7E-0x20+1)
	for r := rune(0x20); r <= 0x7E; r++ {
		out = append(out, r)
	}
	return out
}

// nextSafe returns the smallest safe rune >= r.
func nextSafe(r rune) (rune, bool) {
	if r < minSafeRune {
		r = minSafeRune
	}
	for ; r <= maxRune; r++ {
		if isSafeRune(r) {
			return r, true
		}
	}
	return 0, false
}

// succ returns the smallest alpha rune > r, otherwise the next safe rune > r.
func succ(r rune, alpha []rune) (rune, bool) {
	for _, a := range effectiveAlpha(alpha) {
		if a > r {
			return a, true
		}
	}
	return nextSafe(r + 1)
}

// bump returns runes(s)[:p-1] + succ(runes(s)[p-1]) for 1 <= p <= runeLen(s).
func bump(s string, p int, alpha []rune) (string, bool) {
	if !utf8.ValidString(s) {
		return "", false
	}
	rs := []rune(s)
	if p < 1 || p > len(rs) {
		return "", false
	}
	for _, kept := range rs[:p-1] {
		if !isSafeRune(kept) {
			return "", false
		}
	}
	r, ok := succ(rs[p-1], alpha)
	if !ok {
		return "", false
	}
	return capKey(string(rs[:p-1]) + string(r))
}

func capKey(m string) (string, bool) {
	if len(m) > maxKeyBytes {
		return "", false
	}
	return m, true
}

// safeMid returns a safe rune strictly between a and b, preferring the
// arithmetic midpoint and moving to the nearest safe rune otherwise.
func safeMid(a, b rune) (rune, bool) {
	lo, hi := a+1, b-1
	if lo < minSafeRune {
		lo = minSafeRune
	}
	if lo > hi {
		return 0, false
	}
	m := a + (b-a)/2
	if m < lo {
		m = lo
	}
	if m > hi {
		m = hi
	}
	for d := rune(0); m-d >= lo || m+d <= hi; d++ {
		if m-d >= lo && isSafeRune(m-d) {
			return m - d, true
		}
		if m+d <= hi && isSafeRune(m+d) {
			return m + d, true
		}
	}
	return 0, false
}

// largestSafeBelow returns the largest safe rune < h.
func largestSafeBelow(h rune) (rune, bool) {
	for r := h - 1; r >= minSafeRune; r-- {
		if isSafeRune(r) {
			return r, true
		}
	}
	return 0, false
}

func median(c []rune) rune { return c[len(c)/2] }

// midpoint returns a synthetic key m with low < m < high, valid UTF-8, at
// most maxKeyBytes long and made of safe runes only. alpha is sorted
// ascending; empty means printable ASCII.
func midpoint(low, high string, alpha []rune) (string, bool) {
	if !utf8.ValidString(low) || !utf8.ValidString(high) || low >= high {
		return "", false
	}
	return midpointRunes(low, high, effectiveAlpha(alpha))
}

func midpointRunes(low, high string, alpha []rune) (string, bool) {
	L, H := []rune(low), []rune(high)
	i := 0
	for i < len(L) && i < len(H) && L[i] == H[i] {
		i++
	}
	for _, r := range L[:i] {
		if !isSafeRune(r) {
			return "", false
		}
	}

	if i == len(L) { // low is a proper prefix of high (low < high guarantees i < len(H))
		var c []rune
		for _, r := range alpha {
			if r < H[i] {
				c = append(c, r)
			}
		}
		if len(c) > 0 {
			return capKey(low + string(median(c)))
		}
		if r, ok := largestSafeBelow(H[i]); ok {
			return capKey(low + string(r))
		}
		if len(H) > i+1 {
			return midpointRunes(low+string(H[i]), high, alpha)
		}
		return "", false
	}

	// L[i] < H[i] because low < high
	var c []rune
	for _, r := range alpha {
		if r > L[i] && r < H[i] {
			c = append(c, r)
		}
	}
	if len(c) > 0 {
		return capKey(string(L[:i]) + string(median(c)))
	}
	if r, ok := safeMid(L[i], H[i]); ok {
		return capKey(string(L[:i]) + string(r))
	}
	// L[i], H[i] adjacent in safe space: bisect the L[:i+1] subtree with a synthetic upper bound.
	prefix := string(L[:i+1])
	top, ok := succ(alpha[len(alpha)-1], alpha)
	if !ok {
		top = fallbackRune
	}
	bound := prefix + string(top)
	if bound <= low {
		bound = prefix + string(rune(fallbackRune))
	}
	if bound <= low {
		return "", false
	}
	return midpointRunes(low, bound, alpha)
}

// maxProbes is the probe budget of one findSplitPoint attempt.
const maxProbes = 8

// splitResult is the outcome of findSplitPoint. found reports whether key is
// a usable split point; probes and probeTime account for the probe calls made.
type splitResult struct {
	key       string
	found     bool
	exhausted bool // not found because the probe budget ran out
	probes    int
	probeTime time.Duration
}

// prober issues MaxKeys=2 listing calls against one bucket and tracks the
// probe budget.
type prober struct {
	client S3ClientInterface
	bucket string
	mode   listMode
	hi     string // upper bound of the probed range; "" means unbounded
	res    splitResult
}

func (p *prober) budget() int { return maxProbes - p.res.probes }

// probe lists two keys after marker. It reports a hit when some key k
// satisfies k > marker and (hi == "" or k <= hi); everything else is a miss.
func (p *prober) probe(ctx context.Context, marker string) (bool, error) {
	var keys []string
	ctx, tm := withCallTimer(ctx)
	start := time.Now()
	switch p.mode {
	case modeObjectsV2:
		out, err := p.client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{
			Bucket: aws.String(p.bucket), StartAfter: aws.String(marker), MaxKeys: aws.Int32(2),
		})
		p.res.probes++
		p.res.probeTime += tm.elapsed(start)
		if err != nil {
			return false, err
		}
		for _, o := range out.Contents {
			keys = append(keys, aws.ToString(o.Key))
		}
	default:
		out, err := p.client.ListObjectVersions(ctx, &s3.ListObjectVersionsInput{
			Bucket: aws.String(p.bucket), KeyMarker: aws.String(marker), MaxKeys: aws.Int32(2),
		})
		p.res.probes++
		p.res.probeTime += tm.elapsed(start)
		if err != nil {
			return false, err
		}
		for _, v := range out.Versions {
			keys = append(keys, aws.ToString(v.Key))
		}
		for _, d := range out.DeleteMarkers {
			keys = append(keys, aws.ToString(d.Key))
		}
	}
	for _, k := range keys {
		if k > marker && (p.hi == "" || k <= p.hi) {
			return true, nil
		}
	}
	return false, nil
}

// bounded implements spec 6.2 on (low, high) with the remaining budget.
func (p *prober) bounded(ctx context.Context, low, high string, alpha []rune) (string, bool, error) {
	for p.budget() > 0 {
		mid, ok := midpoint(low, high, alpha)
		if !ok {
			return "", false, nil
		}
		hit, err := p.probe(ctx, mid)
		if err != nil {
			return "", false, err
		}
		if hit {
			return mid, true, nil
		}
		high = mid
	}
	return "", false, nil
}

// findSplitPoint looks for a key s with lo < s and (hi == "" or s < hi) such
// that (s, hi] is non-empty, using at most maxProbes MaxKeys=2 calls (spec 6).
// Client errors are returned unchanged.
func findSplitPoint(ctx context.Context, client S3ClientInterface, bucket string, mode listMode, lo, hi string, alpha []rune) (splitResult, error) {
	p := &prober{client: client, bucket: bucket, mode: mode, hi: hi}
	key, found, err := p.threshold(ctx, lo, alpha)
	if err != nil {
		return p.res, err
	}
	p.res.key, p.res.found = key, found
	p.res.exhausted = !found && p.budget() <= 0
	return p.res, nil
}

// capHi returns m, or p.hi when the range is bounded and m is missing or
// above it. A bisection upper bound above hi only wastes probes, because
// probe hits need k <= hi.
func (p *prober) capHi(m string, ok bool) (string, bool) {
	if p.hi != "" && (!ok || m > p.hi) {
		return p.hi, true
	}
	return m, ok
}

// threshold implements spec 6.3 for both range kinds: binary search for the
// smallest bump position that hits, then refine. With hi != "" a bump marker
// >= hi is a miss without a probe, and refinement bounds are capped at hi.
// Bounded ranges use it because bisecting (lo, hi) from the top misses every
// probe when the remaining keys sit in a narrow slice just above lo.
func (p *prober) threshold(ctx context.Context, lo string, alpha []rune) (string, bool, error) {
	n := utf8.RuneCountInString(lo)
	if n == 0 {
		if p.hi != "" {
			return p.bounded(ctx, lo, p.hi, alpha)
		}
		top := string(rune(fallbackRune))
		if e := effectiveAlpha(alpha); len(e) > 0 {
			if r, ok := succ(e[len(e)-1], alpha); ok {
				top = string(r)
			}
		}
		return p.single(ctx, lo, top, alpha)
	}

	l, h := 1, n+1 // h = smallest position known to hit; n+1 = none known
	for l < h && p.budget() > 0 {
		m := (l + h) / 2
		marker, ok := bump(lo, m, alpha)
		hit := false
		if ok && (p.hi == "" || marker < p.hi) {
			var err error
			if hit, err = p.probe(ctx, marker); err != nil {
				return "", false, err
			}
		}
		if hit {
			h = m
		} else {
			l = m + 1
		}
	}

	if h > n { // no position hit (or budget ran out without a hit)
		if l <= n {
			return "", false, nil
		}
		upper, ok := p.capHi(bump(lo, n, alpha))
		if !ok {
			return "", false, nil
		}
		return p.bounded(ctx, lo, upper, alpha)
	}

	best, ok := bump(lo, h, alpha)
	if !ok {
		return "", false, nil
	}
	if h > 1 || p.hi != "" {
		upper, ok := "", false
		if h > 1 {
			upper, ok = bump(lo, h-1, alpha)
		}
		upper, ok = p.capHi(upper, ok)
		// Keys in (best, upper] start with runes(lo)[:h-1] and continue with
		// an alpha rune, so markers above prefix+alphaMax only bisect a gap
		// that holds no alpha keys and miss.
		if e := effectiveAlpha(alpha); ok && len(e) > 0 {
			if sub, sok := capKey(string([]rune(lo)[:h-1]) + string(e[len(e)-1])); sok && sub > best && sub < upper {
				upper = sub
			}
		}
		if ok {
			if k, found, err := p.bounded(ctx, best, upper, alpha); err != nil {
				return "", false, err
			} else if found {
				return k, true, nil
			}
		}
		return best, true, nil
	}
	top := string(rune(fallbackRune))
	if e := effectiveAlpha(alpha); len(e) > 0 {
		if r, ok := succ(e[len(e)-1], alpha); ok {
			top = string(r)
		}
	}
	if k, found, err := p.single(ctx, best, top, alpha); err != nil {
		return "", false, err
	} else if found {
		return k, true, nil
	}
	return best, true, nil
}

// single makes one probe at midpoint(low, high) if budget remains.
func (p *prober) single(ctx context.Context, low, high string, alpha []rune) (string, bool, error) {
	if p.budget() <= 0 {
		return "", false, nil
	}
	mid, ok := midpoint(low, high, alpha)
	if !ok {
		return "", false, nil
	}
	hit, err := p.probe(ctx, mid)
	if err != nil || !hit {
		return "", false, err
	}
	return mid, true, nil
}
