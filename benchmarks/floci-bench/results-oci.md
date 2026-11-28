# OCI Object Storage runs

Real OCI Object Storage via its Amazon S3 Compatibility API (`TARGET=s3`),
run from a laptop over the internet. Not comparable with
`results-s3.md` (real AWS S3) or `results-floci.md` (local mock).

## Adaptive sharding vs v2.7.0

Date: 2026-11-21. Same buckets as below, both versions measured the same day
from the same laptop, one after the other: branch 16:24-16:56, v2.7.0 17:02-17:35.
Each configuration seeds 300,000 objects, measures 3 runs and deletes the objects.

```bash
TARGET=s3 ENDPOINT=https://<namespace>.compat.objectstorage.<region>.oraclecloud.com \
REGION=<region> ACCESS_KEY=<customer secret key id> SECRET_KEY=<secret> \
VERSIONS=0 DELETE_MARKERS=0 RUNS=3 BUCKET=<bucket> LAYOUT=<nested|flat> \
[LATENCY=true LATENCY_REPS=5] ./benchmarks/floci-bench/run.sh
```

The branch runs added `LATENCY=true LATENCY_REPS=5`. v2.7.0 has no latency mode.

| Layout | Bucket | Listing API | v2.7.0 median | Branch median | Change |
|---|---|---|---|---|---|
| nested | `s3-exp-wo` | ListObjectsV2 | 24.253s | 11.016s | -54.6% |
| nested | `s3-exp-ver` | ListObjectVersions | 31.676s | 13.748s | -56.6% |
| flat | `s3-exp-wo` | ListObjectsV2 | 23.267s | 12.182s | -47.7% |
| flat | `s3-exp-ver` | ListObjectVersions | 31.029s | 11.828s | -61.9% |

Counts matched the seeded data in all 24 runs (300,000 objects, no versions,
no delete markers).

- Flat buckets have no `/` prefixes, so v2.7.0 lists them as one sequential
  range. The branch splits them at run time with `MaxKeys=2` probes.
- Nested buckets start from the same 25 discovered ranges in both versions.
  The branch also lets idle workers take over the tail of the longest ranges.
- The v2.7.0 numbers are close to the 2026-11-20 runs below (20.9-27.2s),
  so the gain comes from the code, not from a faster link.

Probe cost on OCI (branch latency mode, 5 reps, median): a full page of 1,000
entries takes 66-107 ms, a `MaxKeys=2` probe 38-43 ms, so a probe costs
36-62% of a page. 25 pages listed in parallel finish 5.2-14.1x faster than
listed one after another. Both APIs accept the non-ASCII marker `obj-я`.

### nested: s3-exp-wo (ListObjectsV2)

v2.7.0:

```text
Measuring S3UsageInfo (concurrency=25, runs=3)...
  run 1: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=24.497s  (12246 entries/s)
  run 2: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=24.253s  (12370 entries/s)
  run 3: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=24.235s  (12379 entries/s)

min=24.235s  median=24.253s  max=24.497s
```

Branch:

```text
Measuring S3UsageInfo (concurrency=25, runs=3)...
  run 1: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=11.016s  (27232 entries/s)
  run 2: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=10.735s  (27947 entries/s)
  run 3: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=13.645s  (21985 entries/s)

min=10.735s  median=11.016s  max=13.645s
```

### nested: s3-exp-ver (ListObjectVersions)

v2.7.0:

```text
Measuring S3UsageInfo (concurrency=25, runs=3)...
  run 1: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=30.687s  (9776 entries/s)
  run 2: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=32.987s  (9095 entries/s)
  run 3: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=31.676s  (9471 entries/s)

min=30.687s  median=31.676s  max=32.987s
```

Branch:

```text
Measuring S3UsageInfo (concurrency=25, runs=3)...
  run 1: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=7.482s  (40094 entries/s)
  run 2: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=14.205s  (21119 entries/s)
  run 3: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=13.748s  (21821 entries/s)

min=7.482s  median=13.748s  max=14.205s
```

### flat: s3-exp-wo (ListObjectsV2)

v2.7.0:

```text
Measuring S3UsageInfo (concurrency=25, runs=3)...
  run 1: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=22.924s  (13087 entries/s)
  run 2: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=24.55s  (12220 entries/s)
  run 3: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=23.267s  (12894 entries/s)

min=22.924s  median=23.267s  max=24.55s
```

Branch:

```text
Measuring S3UsageInfo (concurrency=25, runs=3)...
  run 1: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=12.182s  (24626 entries/s)
  run 2: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=12.42s  (24154 entries/s)
  run 3: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=11.879s  (25255 entries/s)

min=11.879s  median=12.182s  max=12.42s
```

### flat: s3-exp-ver (ListObjectVersions)

v2.7.0:

```text
Measuring S3UsageInfo (concurrency=25, runs=3)...
  run 1: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=31.029s  (9668 entries/s)
  run 2: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=30.418s  (9863 entries/s)
  run 3: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=31.371s  (9563 entries/s)

min=30.418s  median=31.029s  max=31.371s
```

Branch:

```text
Measuring S3UsageInfo (concurrency=25, runs=3)...
  run 1: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=6.183s  (48520 entries/s)
  run 2: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=11.883s  (25247 entries/s)
  run 3: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=11.828s  (25364 entries/s)

min=6.183s  median=11.828s  max=11.883s
```

### Latency: s3-exp-wo, nested (branch)

```text
Latency (reps=5, objects=300000, layout=nested)

ListObjectVersions
  pos    MaxKeys    median       entries
  0.00   unset      96ms         1000
  0.00   2          39ms         2
  0.50   unset      96ms         1000
  0.50   2          40ms         2
  0.99   unset      98ms         1000
  0.99   2          43ms         2
  25 pages: serial=2.946s  parallel=423ms  ratio=7.0x

ListObjectsV2
  pos    MaxKeys    median       entries
  0.00   unset      93ms         1000
  0.00   2          41ms         2
  0.50   unset      97ms         1000
  0.50   2          38ms         2
  0.99   unset      72ms         1000
  0.99   2          39ms         2
  25 pages: serial=2.055s  parallel=256ms  ratio=8.0x

Non-ASCII marker probe (MaxKeys=2):
  ListObjectVersions   ok
  ListObjectsV2        ok
```

### Latency: s3-exp-ver, flat (branch)

```text
Latency (reps=5, objects=300000, layout=flat)

ListObjectVersions
  pos    MaxKeys    median       entries
  0.00   unset      99ms         1000
  0.00   2          38ms         2
  0.50   unset      89ms         1000
  0.50   2          39ms         2
  0.99   unset      107ms        1000
  0.99   2          39ms         2
  25 pages: serial=2.512s  parallel=484ms  ratio=5.2x

ListObjectsV2
  pos    MaxKeys    median       entries
  0.00   unset      68ms         1000
  0.00   2          40ms         2
  0.50   unset      68ms         1000
  0.50   2          40ms         2
  0.99   unset      66ms         1000
  0.99   2          38ms         2
  25 pages: serial=1.883s  parallel=134ms  ratio=14.1x

Non-ASCII marker probe (MaxKeys=2):
  ListObjectVersions   ok
  ListObjectsV2        ok
```

## Versioning auto-detect: ListObjectsV2 vs ListObjectVersions

Date: 2026-11-20. Same data in both buckets, so the runs compare the two
listing APIs directly:

- `s3-exp-wo` is a bucket that never had versioning enabled. `GetBucketVersioning` returns an empty `<VersioningConfiguration/>`, so the exporter lists it with `ListObjectsV2`.
- `s3-exp-ver` is a bucket with versioning enabled. `GetBucketVersioning` returns `<Status>Enabled</Status>`, so the exporter lists it with `ListObjectVersions`.

```bash
TARGET=s3 ENDPOINT=https://<namespace>.compat.objectstorage.<region>.oraclecloud.com \
REGION=<region> ACCESS_KEY=<customer secret key id> SECRET_KEY=<secret> \
VERSIONS=0 DELETE_MARKERS=0 BUCKET=<bucket> [LAYOUT=flat] ./benchmarks/floci-bench/run.sh
```

Defaults: `OBJECTS=300000`, `OBJ_SIZE=1024`, `LAYOUT=nested`, `PREFIXES=256`,
`CONCURRENCY=25`, `RUNS=3`. Each bucket was empty before its run.

`VERSIONS` and `DELETE_MARKERS` stay at 0 because otherwise the bench calls
`PutBucketVersioning`, which OCI's S3 API does not document. The versioned
bucket therefore holds no noncurrent versions, only current ones.

| Layout | Bucket | Listing API | min | median | max | entries/s (median) |
|---|---|---|---|---|---|---|
| nested | `s3-exp-wo` | ListObjectsV2 | 20.096s | 20.93s | 21.444s | ~14,300 |
| nested | `s3-exp-ver` | ListObjectVersions | 25.656s | 25.778s | 26.405s | ~11,600 |
| flat | `s3-exp-wo` | ListObjectsV2 | 20.133s | 20.285s | 20.442s | ~14,800 |
| flat | `s3-exp-ver` | ListObjectVersions | 26.884s | 27.166s | 27.772s | ~11,000 |

ListObjectsV2 is faster on both layouts:

- nested: about 19% less time (1.23x the throughput);
- flat: about 25% less time (1.34x the throughput).

Seeding took 4m39s–4m47s for every run, so the network and the backend were
comparable across runs.

Flat, which lists as one sequential range, is about as fast as nested, which
lists as 25 parallel ranges. Parallel listing therefore gains nothing here: the
limit is the link or OCI's request rate, not the exporter's concurrency.

### nested: s3-exp-wo (ListObjectsV2)

```text
Seed complete: 300000 objects + 0 versions + 0 delete markers in 4m39.778s
Measuring S3UsageInfo (concurrency=25, runs=3)...
  run 1: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=20.93s  (14333 entries/s)
  run 2: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=21.444s  (13990 entries/s)
  run 3: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=20.096s  (14928 entries/s)

min=20.096s  median=20.93s  max=21.444s
```

### nested: s3-exp-ver (ListObjectVersions)

```text
Seed complete: 300000 objects + 0 versions + 0 delete markers in 4m39.323s
Measuring S3UsageInfo (concurrency=25, runs=3)...
  run 1: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=26.405s  (11362 entries/s)
  run 2: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=25.656s  (11693 entries/s)
  run 3: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=25.778s  (11638 entries/s)

min=25.656s  median=25.778s  max=26.405s
```

### flat: s3-exp-wo (ListObjectsV2)

```text
Seed complete: 300000 objects + 0 versions + 0 delete markers in 4m41.29s
Measuring S3UsageInfo (concurrency=25, runs=3)...
  run 1: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=20.285s  (14789 entries/s)
  run 2: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=20.133s  (14901 entries/s)
  run 3: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=20.442s  (14676 entries/s)

min=20.133s  median=20.285s  max=20.442s
Cleaned up 300000 objects
```

### flat: s3-exp-ver (ListObjectVersions)

```text
Seed complete: 300000 objects + 0 versions + 0 delete markers in 4m47.091s
Measuring S3UsageInfo (concurrency=25, runs=3)...
  run 1: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=27.772s  (10802 entries/s)
  run 2: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=26.884s  (11159 entries/s)
  run 3: objects=300000  versions=0  deleteMarkers=0  size=292.97 MiB  duration=27.166s  (11043 entries/s)

min=26.884s  median=27.166s  max=27.772s
Cleaned up 300000 objects
```

### Notes for running against OCI

- Credentials are a Customer Secret Key (access key = key id). A new key took several minutes to be accepted everywhere: until then requests alternated between success and `SignatureDoesNotMatch`.
- OCI's docs list neither `GetBucketVersioning` nor `ListObjectVersions` nor `ListObjectsV2`, but all three work on the S3 endpoint.
- OCI rate-limits bulk deletes per key:
  - Under parallel `DeleteObjects` it answers HTTP 200 but marks individual keys `429 TooManyRequests: rate-limit exceeded`, and the SDK does not retry those.
  - The bench cleanup now re-sends failed keys with backoff and fails loudly if any remain.
  - Before that fix, the nested cleanup reported "Cleaned up 300000" yet left about 205k objects behind. A first flat run measured those leftovers and was discarded. The flat numbers above come from a rerun on empty buckets.
