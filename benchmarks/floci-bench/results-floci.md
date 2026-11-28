# Local floci A/B runs

These numbers come from the local floci mock (`TARGET=floci`), not real S3.
They are only good for before/after comparison on the same machine. Do not
compare them with `results-s3.md`, which holds real AWS S3 runs.

## Versioning auto-detect (ListObjectsV2 for never-versioned buckets)

Date: 2026-11-20. Base: `87b279a` (before) vs the same tree with versioning
auto-detect (after).

Bucket created without versioning:

```bash
VERSIONS=0 DELETE_MARKERS=0 LAYOUT=flat   ./benchmarks/floci-bench/run.sh
VERSIONS=0 DELETE_MARKERS=0 LAYOUT=nested ./benchmarks/floci-bench/run.sh
```

Defaults: `OBJECTS=300000`, `OBJ_SIZE=1024`, `PREFIXES=256`, `CONCURRENCY=25`, `RUNS=3`.

| Layout | Before (ListObjectVersions) median | After (ListObjectsV2) median | Change |
|---|---|---|---|
| nested | 3m4.506s | 39.352s | ~4.7x faster |
| flat | 1m1.875s | 58.166s | ~6% faster |

### Before

S3 nested

```text
Measuring S3UsageInfo (concurrency=25, runs=3)...
  run 1: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=3m9.708s  (1581 entries/s)
  run 2: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=3m4.506s  (1626 entries/s)
  run 3: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=3m3.775s  (1632 entries/s)

min=3m3.775s  median=3m4.506s  max=3m9.708s
```

S3 flat

```text
Measuring S3UsageInfo (concurrency=25, runs=3)...
  run 1: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=1m1.961s  (4842 entries/s)
  run 2: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=1m1.875s  (4848 entries/s)
  run 3: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=1m0.713s  (4941 entries/s)

min=1m0.713s  median=1m1.875s  max=1m1.961s
```

### After

S3 nested

```text
Measuring S3UsageInfo (concurrency=25, runs=3)...
  run 1: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=39.352s  (7623 entries/s)
  run 2: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=39.509s  (7593 entries/s)
  run 3: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=34.224s  (8766 entries/s)

min=34.224s  median=39.352s  max=39.509s
```

S3 flat

```text
Measuring S3UsageInfo (concurrency=25, runs=3)...
  run 1: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=57.079s  (5256 entries/s)
  run 2: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=1m3.806s  (4702 entries/s)
  run 3: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=58.166s  (5158 entries/s)

min=57.079s  median=58.166s  max=1m3.806s
```

Flat gains little because, with no `/` prefixes to split on, the bucket is
still listed by one sequential range (see the adaptive sharding spec).

## Adaptive sharding (no-regression check)

Date: 2026-11-21. Base: `c44e315` (v2.7.0, built from `git archive`) vs the adaptive-sharded-listing branch.
Fresh floci container per run (`STOP_FLOCI=true`), baseline and branch interleaved per config.

```bash
LAYOUT=flat   RUNS=3 ./benchmarks/floci-bench/run.sh
LAYOUT=nested RUNS=3 ./benchmarks/floci-bench/run.sh
LAYOUT=flat   VERSIONS=0 DELETE_MARKERS=0 RUNS=3 ./benchmarks/floci-bench/run.sh
LAYOUT=nested VERSIONS=0 DELETE_MARKERS=0 RUNS=3 ./benchmarks/floci-bench/run.sh
```

Defaults: `OBJECTS=300000`, `OBJ_SIZE=1024`, `PREFIXES=256`, `CONCURRENCY=25`.

Before fixes D1/D4 (first branch build, 3 runs per config):

| Config | v2.7.0 median | Branch median | Change |
|---|---|---|---|
| flat, versioned | 4m29.653s | 1m40.496s | -62.7% |
| nested, versioned | 4m16.698s | 1m55.261s | -55.1% |
| flat, unversioned | 49.644s | 18.323s | -63.1% |
| nested, unversioned | 30.168s | 43.586s | +44.5% |

Counts match between baseline and branch in every run.

After fixes D1 and D4 (merged code). Fresh container per run, baseline then branch:

| Config | v2.7.0 | Branch | Change |
|---|---|---|---|
| nested, unversioned, pair 1 (D1) | 29.42 s | 40.06 s | +36% |
| nested, unversioned, pair 2 (D1) | 34.27 s | 33.00 s | -3.7% |
| nested, unversioned, pair 3 (D1+D4) | 37.21 s | 35.13 s | -5.6% |
| nested, unversioned, pair 4 (D1+D4) | 33.83 s | 37.90 s | +12.0% |
| nested, unversioned, pooled D1+D4 medians (6 runs each) | 35.3 s | 36.5 s | +3.4% |
| nested, versioned (1 run each) | 4m47.3 s | 2m44.6 s | -42.7% |
| flat, unversioned (branch only) | 49.644s (above) | 18.72 s | -62% |

Flat unversioned after the lazy-worker change (2026-11-21, 1 run each, fresh container): 28.6 s,
then an A/B of lazy vs eager worker start at 27.2 s vs 27.6 s. Both A/B runs committed 3 splits
(peak 4 active ranges) before the guard tripped. The task 7 investigation run committed 4 splits
(peak 5) in 21.0 s. The split count before the trip probably sets flat timing on floci; lazy
worker start does not change it.

Nested unversioned with D1+D4 is +3.4% pooled. The spread between baseline containers alone is 33.8-37.2 s, so the result is within noise. Counts match in every run.

D1: the first build left a tail of steal attempts. Idle workers started
8-probe attempts on ranges in their last page. Nothing cancelled an attempt
when its target finished, so nested unversioned ended 7.8-11.9 s after its
last page, with 113-121 extra probes. Each attempt now runs under its own
context, cancelled when the target finishes, the coordinator is done, or the
guard trips. The tail is now 0.17 s and probes dropped to 24-26. D4: bounded
splits bisected top-down from `hi`. On zero-padded keys (`p00009/000299750`
below `hi = p00010/`) the midpoints `p0000p` ... `p000092` all fell above the
remaining keys, so every attempt missed 8 times. The bounded search now uses
the threshold search capped at `hi` and finds that split in 5 probes. On floci
nested unversioned D4 commits no splits, because targets finish before a
probe returns (~1.5 s per probe at 22 in flight).

### Baseline (v2.7.0)

S3 flat, versioned

```text
Measuring S3UsageInfo (concurrency=25, runs=3)...
  run 1: objects=290000  versions=40000  deleteMarkers=10000  size=322.27 MiB  duration=4m41.678s  (1207 entries/s)
  run 2: objects=290000  versions=40000  deleteMarkers=10000  size=322.27 MiB  duration=4m27.735s  (1270 entries/s)
  run 3: objects=290000  versions=40000  deleteMarkers=10000  size=322.27 MiB  duration=4m29.653s  (1261 entries/s)

min=4m27.735s  median=4m29.653s  max=4m41.678s
```

S3 nested, versioned

```text
Measuring S3UsageInfo (concurrency=25, runs=3)...
  run 1: objects=290000  versions=40000  deleteMarkers=10000  size=322.27 MiB  duration=4m12.045s  (1349 entries/s)
  run 2: objects=290000  versions=40000  deleteMarkers=10000  size=322.27 MiB  duration=4m16.698s  (1325 entries/s)
  run 3: objects=290000  versions=40000  deleteMarkers=10000  size=322.27 MiB  duration=4m56.544s  (1147 entries/s)

min=4m12.045s  median=4m16.698s  max=4m56.544s
```

S3 flat, unversioned

```text
Measuring S3UsageInfo (concurrency=25, runs=3)...
  run 1: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=49.694s  (6037 entries/s)
  run 2: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=49.644s  (6043 entries/s)
  run 3: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=48.986s  (6124 entries/s)

min=48.986s  median=49.644s  max=49.694s
```

S3 nested, unversioned

```text
Measuring S3UsageInfo (concurrency=25, runs=3)...
  run 1: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=32.715s  (9170 entries/s)
  run 2: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=29.906s  (10031 entries/s)
  run 3: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=30.168s  (9944 entries/s)

min=29.906s  median=30.168s  max=32.715s
```

### Branch

S3 flat, versioned

```text
Measuring S3UsageInfo (concurrency=25, runs=3)...
  run 1: objects=290000  versions=40000  deleteMarkers=10000  size=322.27 MiB  duration=1m41.325s  (3356 entries/s)
  run 2: objects=290000  versions=40000  deleteMarkers=10000  size=322.27 MiB  duration=1m40.496s  (3383 entries/s)
  run 3: objects=290000  versions=40000  deleteMarkers=10000  size=322.27 MiB  duration=1m37.314s  (3494 entries/s)

min=1m37.314s  median=1m40.496s  max=1m41.325s
```

S3 nested, versioned

```text
Measuring S3UsageInfo (concurrency=25, runs=3)...
  run 1: objects=290000  versions=40000  deleteMarkers=10000  size=322.27 MiB  duration=2m14.491s  (2528 entries/s)
  run 2: objects=290000  versions=40000  deleteMarkers=10000  size=322.27 MiB  duration=1m55.261s  (2950 entries/s)
  run 3: objects=290000  versions=40000  deleteMarkers=10000  size=322.27 MiB  duration=1m15.872s  (4481 entries/s)

min=1m15.872s  median=1m55.261s  max=2m14.491s
```

S3 flat, unversioned

```text
Measuring S3UsageInfo (concurrency=25, runs=3)...
  run 1: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=15.646s  (19175 entries/s)
  run 2: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=18.323s  (16373 entries/s)
  run 3: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=19.398s  (15466 entries/s)

min=15.646s  median=18.323s  max=19.398s
```

S3 nested, unversioned

```text
Measuring S3UsageInfo (concurrency=25, runs=3)...
  run 1: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=46.551s  (6445 entries/s)
  run 2: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=43.586s  (6883 entries/s)
  run 3: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=39.179s  (7657 entries/s)

min=39.179s  median=43.586s  max=46.551s
```
