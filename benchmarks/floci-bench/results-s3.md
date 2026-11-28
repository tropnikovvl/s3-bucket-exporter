# AWS S3 runs

These runs use real AWS S3 (`TARGET=s3`). They are not comparable with
`results-oci.md` (OCI Object Storage) or `results-floci.md` (local mock).

```bash
TARGET=s3 BUCKET=<empty bucket> REGION=<region> ./benchmarks/floci-bench/run.sh
TARGET=s3 BUCKET=<empty bucket> REGION=<region> LAYOUT=flat ./benchmarks/floci-bench/run.sh
```

Defaults: `OBJECTS=300000`, `OBJ_SIZE=1024`, `LAYOUT=nested`, `PREFIXES=256`,
`CONCURRENCY=25`, `RUNS=3`. Credentials come from env, a profile or IAM, unless
`ACCESS_KEY` is set. The bucket must be empty and is cleaned up afterwards.

## Adaptive sharding vs v2.7.0

Date: 2026-11-27. Region `eu-north-1`, run from a laptop over the internet.
Each bucket was seeded once by the branch run, which then measured it with
`VERIFY=true` (counts checked against the seed) and `LATENCY=true`. v2.7.0
then measured the same objects with `DO_SEED=false`. Neither run cleaned up.

```bash
# branch: seed, verify, latency
TARGET=s3 REGION=eu-north-1 BUCKET=<empty bucket> LAYOUT=<nested|flat> \
VERSIONS=<0|30000> DELETE_MARKERS=<0|10000> RUNS=3 CLEANUP=false \
VERIFY=true LATENCY=true LATENCY_REPS=5 ./benchmarks/floci-bench/run.sh
# v2.7.0 tree (git archive c44e315): same bucket, no seed
TARGET=s3 REGION=eu-north-1 BUCKET=<same bucket> LAYOUT=<nested|flat> \
RUNS=3 CLEANUP=false DO_SEED=false ./benchmarks/floci-bench/run.sh
```

Buckets without versioning were seeded with `VERSIONS=0 DELETE_MARKERS=0`, so
the bench never calls `PutBucketVersioning` on them. They hold 300,000 current
objects and are listed with `ListObjectsV2`. Versioned buckets use the defaults:
290,000 current objects, 40,000 noncurrent versions and 10,000 delete markers.

| Layout | Bucket | Listing API | v2.7.0 median | Branch median | Change |
|---|---|---|---|---|---|
| nested | `s3-exp-wo-ver` | ListObjectsV2 | 2.578s | 2.646s | +2.6% |
| nested | `s3-exp-ver` | ListObjectVersions | 4.08s | 4.397s | +7.8% |
| flat | `s3-exp-wo-ver` | ListObjectsV2 | 40.949s | 21.174s | -48.3% |
| flat | `s3-exp-ver-2` | ListObjectVersions | 1m17.58s | 6.348s | -91.8% |

- Nested buckets start from the same 25 discovered ranges in both versions.
  The differences (+2.6%, +7.8%) lie inside the run-to-run spread (up to 1 s).
- Flat buckets have no `/` prefixes. v2.7.0 lists them as one sequential range;
  the branch splits them at run time with `MaxKeys=2` probes.
- Spec acceptance for the default (versioned) data: flat median 6.348s
  (limit 20s), nested median 4.397s (limit 8.6s).
- Flat `ListObjectsV2` stayed at 21.2s with a 13.6-22.7s spread at
  `guardRatio = 0.5`; see "Flat ListObjectsV2: the probe-cost guard trips"
  and "Re-measure with `guardRatio = 0.8`" (4.468s) below.

Probe cost on AWS (branch latency mode on `s3-exp-wo-ver` nested, 5 reps,
median): a `ListObjectVersions` page of 1,000 entries takes 207-226 ms and a
`MaxKeys=2` probe 70-74 ms (32-35%). A `ListObjectsV2` page takes 152-154 ms and
a probe 61-64 ms (40-42%). 25 pages in parallel finish 8.0-9.5x faster than in
sequence. Both APIs accept the non-ASCII marker `obj-я`.

### nested: s3-exp-wo-ver (ListObjectsV2)

v2.7.0:

```text
Measuring S3UsageInfo (concurrency=25, runs=3)...
  run 1: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=2.774s  (108145 entries/s)
  run 2: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=2.578s  (116352 entries/s)
  run 3: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=2.443s  (122786 entries/s)

min=2.443s  median=2.578s  max=2.774s
```

Branch:

```text
Seed complete: 300000 objects + 0 versions + 0 delete markers in 5m53.4s

Measuring S3UsageInfo (concurrency=25, runs=3)...
  run 1: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=2.35s  (127637 entries/s)
  run 2: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=2.727s  (110030 entries/s)
  run 3: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=2.646s  (113384 entries/s)
  counts verified against the seeded data

min=2.35s  median=2.646s  max=2.727s
```

### nested: s3-exp-ver (ListObjectVersions)

v2.7.0:

```text
Measuring S3UsageInfo (concurrency=25, runs=3)...
  run 1: objects=290000  versions=40000  deleteMarkers=10000  size=322.27 MiB  duration=4.586s  (74142 entries/s)
  run 2: objects=290000  versions=40000  deleteMarkers=10000  size=322.27 MiB  duration=3.561s  (95468 entries/s)
  run 3: objects=290000  versions=40000  deleteMarkers=10000  size=322.27 MiB  duration=4.08s  (83342 entries/s)

min=3.561s  median=4.08s  max=4.586s
```

Branch:

```text
Seed complete: 300000 objects + 30000 versions + 10000 delete markers in 6m50.268s

Measuring S3UsageInfo (concurrency=25, runs=3)...
SDK 2026/11/27 23:04:12 WARN failed to discard remaining HTTP response body, this may affect connection reuse: context canceled
  run 1: objects=290000  versions=40000  deleteMarkers=10000  size=322.27 MiB  duration=4.513s  (75343 entries/s)
  run 2: objects=290000  versions=40000  deleteMarkers=10000  size=322.27 MiB  duration=3.793s  (89628 entries/s)
  run 3: objects=290000  versions=40000  deleteMarkers=10000  size=322.27 MiB  duration=4.397s  (77327 entries/s)
  counts verified against the seeded data

min=3.793s  median=4.397s  max=4.513s
```

### flat: s3-exp-wo-ver (ListObjectsV2)

v2.7.0:

```text
Measuring S3UsageInfo (concurrency=25, runs=3)...
  run 1: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=41.663s  (7201 entries/s)
  run 2: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=39.348s  (7624 entries/s)
  run 3: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=40.949s  (7326 entries/s)

min=39.348s  median=40.949s  max=41.663s
```

Branch:

```text
Seed complete: 300000 objects + 0 versions + 0 delete markers in 6m0.404s

Measuring S3UsageInfo (concurrency=25, runs=3)...
  run 1: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=13.606s  (22050 entries/s)
  run 2: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=21.174s  (14168 entries/s)
  run 3: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=22.659s  (13240 entries/s)
  counts verified against the seeded data

min=13.606s  median=21.174s  max=22.659s
```

### flat: s3-exp-ver-2 (ListObjectVersions)

v2.7.0:

```text
Measuring S3UsageInfo (concurrency=25, runs=3)...
  run 1: objects=290000  versions=40000  deleteMarkers=10000  size=322.27 MiB  duration=1m19.621s  (4270 entries/s)
  run 2: objects=290000  versions=40000  deleteMarkers=10000  size=322.27 MiB  duration=1m17.58s  (4383 entries/s)
  run 3: objects=290000  versions=40000  deleteMarkers=10000  size=322.27 MiB  duration=1m15.084s  (4528 entries/s)

min=1m15.084s  median=1m17.58s  max=1m19.621s
```

Branch:

```text
Seed complete: 300000 objects + 30000 versions + 10000 delete markers in 6m44.271s

Measuring S3UsageInfo (concurrency=25, runs=3)...
  run 1: objects=290000  versions=40000  deleteMarkers=10000  size=322.27 MiB  duration=6.343s  (53598 entries/s)
  run 2: objects=290000  versions=40000  deleteMarkers=10000  size=322.27 MiB  duration=6.349s  (53549 entries/s)
  run 3: objects=290000  versions=40000  deleteMarkers=10000  size=322.27 MiB  duration=6.348s  (53560 entries/s)
  counts verified against the seeded data

min=6.343s  median=6.348s  max=6.349s
```

### Flat ListObjectsV2: the probe-cost guard trips

Same bucket (`s3-exp-wo-ver`, flat, 300,000 objects), re-measured the same
evening with the coordinator's debug summary on (`DO_SEED=false`, 3 runs each).
The second row changes only `guardRatio` in a scratch copy of the branch.

| `guardRatio` | median | splits | probes | peak active ranges | guard |
|---|---|---|---|---|---|
| 0.5 (branch) | 18.843s (14.744-19.719s) | 3 | 20-21 | 4 | tripped at probe 70-73 ms vs page 119-128 ms |
| 0.8 (experiment) | 4.5s (4.451-5.005s) | 56-59 | 303-317 | 25 | stayed on |

A `ListObjectsV2` probe costs 0.54-0.62 of a page on AWS, above the 0.5 limit,
so stealing stops after 3 splits and the bucket lists in 4 ranges. A
`ListObjectVersions` probe costs about 0.33 of a page, so the versioned flat
bucket never trips the guard and lists in 6.3s. With 0.8 the extra probes add
about 300 LIST requests per scrape of this bucket.

### Re-measure with `guardRatio = 0.8`

Date: 2026-11-28, about 40 minutes after the runs above, on the same seeded
buckets (`DO_SEED=false`, 3 runs each). The branch now ships `guardRatio = 0.8`.

| Layout | Bucket | Listing API | v2.7.0 median | Branch, 0.5 | Branch, 0.8 | 0.8 vs v2.7.0 |
|---|---|---|---|---|---|---|
| flat | `s3-exp-wo-ver` | ListObjectsV2 | 40.949s | 21.174s | 4.468s | -89.1% |
| flat | `s3-exp-ver-2` | ListObjectVersions | 1m17.58s | 6.348s | 6.362s | -91.8% |
| nested | `s3-exp-ver` | ListObjectVersions | 4.08s | 4.397s | 3.977s | -2.5% |

Counts matched the seeded data in all 9 runs.

flat: s3-exp-wo-ver, branch 0.8:

```text
Measuring S3UsageInfo (concurrency=25, runs=3)...
  run 1: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=5.043s  (59493 entries/s)
  run 2: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=4.401s  (68166 entries/s)
SDK 2026/11/28 00:00:11 WARN failed to discard remaining HTTP response body, this may affect connection reuse: context canceled
SDK 2026/11/28 00:00:12 WARN failed to discard remaining HTTP response body, this may affect connection reuse: context canceled
  run 3: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=4.468s  (67147 entries/s)

min=4.401s  median=4.468s  max=5.043s
```

flat: s3-exp-ver-2, branch 0.8:

```text
Measuring S3UsageInfo (concurrency=25, runs=3)...
  run 1: objects=290000  versions=40000  deleteMarkers=10000  size=322.27 MiB  duration=7.127s  (47704 entries/s)
  run 2: objects=290000  versions=40000  deleteMarkers=10000  size=322.27 MiB  duration=6.362s  (53444 entries/s)
SDK 2026/11/28 00:00:31 WARN failed to discard remaining HTTP response body, this may affect connection reuse: context canceled
SDK 2026/11/28 00:00:31 WARN failed to discard remaining HTTP response body, this may affect connection reuse: context canceled
  run 3: objects=290000  versions=40000  deleteMarkers=10000  size=322.27 MiB  duration=6.214s  (54716 entries/s)

min=6.214s  median=6.362s  max=7.127s
```

nested: s3-exp-ver, branch 0.8:

```text
Measuring S3UsageInfo (concurrency=25, runs=3)...
  run 1: objects=290000  versions=40000  deleteMarkers=10000  size=322.27 MiB  duration=4.642s  (73252 entries/s)
  run 2: objects=290000  versions=40000  deleteMarkers=10000  size=322.27 MiB  duration=3.939s  (86307 entries/s)
  run 3: objects=290000  versions=40000  deleteMarkers=10000  size=322.27 MiB  duration=3.977s  (85495 entries/s)

min=3.939s  median=3.977s  max=4.642s
```

### Latency: s3-exp-wo-ver, nested (branch)

```text
Latency (reps=5, objects=300000, layout=nested)

ListObjectVersions
  pos    MaxKeys    median       entries
  0.00   unset      207ms        1000
  0.00   2          74ms         2
  0.50   unset      226ms        1000
  0.50   2          70ms         2
  0.99   unset      221ms        1000
  0.99   2          73ms         2
  25 pages: serial=5.502s  parallel=581ms  ratio=9.5x

ListObjectsV2
  pos    MaxKeys    median       entries
  0.00   unset      154ms        1000
  0.00   2          64ms         2
  0.50   unset      152ms        1000
  0.50   2          61ms         2
  0.99   unset      154ms        1000
  0.99   2          62ms         2
  25 pages: serial=3.704s  parallel=460ms  ratio=8.0x

Non-ASCII marker probe (MaxKeys=2):
  ListObjectVersions   ok
  ListObjectsV2        ok
```

## Summary

| Version | Layout | min | median | max | entries/s (median) |
|---|---|---|---|---|---|
| 2.6.0 | nested | 7.691s | 8.192s | 8.267s | ~41,500 |
| 2.6.0 | flat | 1m47.52s | 1m54.179s | 1m54.778s | ~2,980 |
| 2.5.0 | nested | 1m26.995s | 1m29.271s | 1m33.961s | ~3,360 |
| 2.5.0 | flat | 1m31.306s | 1m32.31s | 1m35.856s | ~3,250 |

The two versions ran on different data, so compare their throughput rather
than their durations:

- 2.6.0 lists 340,000 entries: 290,000 current objects, 40,000 noncurrent versions and 10,000 delete markers.
- 2.5.0 lists 300,000 objects with no versions.

## 2.6.0

Sharded listing along `/` prefixes. Data: 290,000 current objects, 40,000
noncurrent versions and 10,000 delete markers, 340,000 entries in all.

| Layout | min | median | max | entries/s (median) |
|---|---|---|---|---|
| nested | 7.691s | 8.192s | 8.267s | ~41,500 |
| flat | 1m47.52s | 1m54.179s | 1m54.778s | ~2,980 |

### nested

```text
Measuring S3UsageInfo (concurrency=25, runs=3)...
  run 1: objects=290000  versions=40000  deleteMarkers=10000  size=322.27 MiB  duration=8.192s  (41503 entries/s)
  run 2: objects=290000  versions=40000  deleteMarkers=10000  size=322.27 MiB  duration=7.691s  (44206 entries/s)
  run 3: objects=290000  versions=40000  deleteMarkers=10000  size=322.27 MiB  duration=8.267s  (41127 entries/s)

min=7.691s  median=8.192s  max=8.267s
```

### flat

```text
Measuring S3UsageInfo (concurrency=25, runs=3)...
  run 1: objects=290000  versions=40000  deleteMarkers=10000  size=322.27 MiB  duration=1m47.52s  (3162 entries/s)
  run 2: objects=290000  versions=40000  deleteMarkers=10000  size=322.27 MiB  duration=1m54.179s  (2978 entries/s)
  run 3: objects=290000  versions=40000  deleteMarkers=10000  size=322.27 MiB  duration=1m54.778s  (2962 entries/s)

min=1m47.52s  median=1m54.179s  max=1m54.778s
```

## 2.5.0

Sequential listing, one range per bucket. Data: 300,000 objects, with no
versions and no delete markers.

| Layout | min | median | max | objects/s (median) |
|---|---|---|---|---|
| nested | 1m26.995s | 1m29.271s | 1m33.961s | ~3,360 |
| flat | 1m31.306s | 1m32.31s | 1m35.856s | ~3,250 |

### nested

```text
Measuring S3UsageInfo (concurrency=25, runs=3)...
  run 1: objects=300000  size=292.97 MiB  deleteMarkers=0  duration=1m29.271s  (3361 obj/s)
  run 2: objects=300000  size=292.97 MiB  deleteMarkers=0  duration=1m26.995s  (3448 obj/s)
  run 3: objects=300000  size=292.97 MiB  deleteMarkers=0  duration=1m33.961s  (3193 obj/s)

min=1m26.995s  median=1m29.271s  max=1m33.961s
```

### flat

```text
Measuring S3UsageInfo (concurrency=25, runs=3)...
  run 1: objects=300000  size=292.97 MiB  deleteMarkers=0  duration=1m31.306s  (3286 obj/s)
  run 2: objects=300000  size=292.97 MiB  deleteMarkers=0  duration=1m35.856s  (3130 obj/s)
  run 3: objects=300000  size=292.97 MiB  deleteMarkers=0  duration=1m32.31s  (3250 obj/s)

min=1m31.306s  median=1m32.31s  max=1m35.856s
```
