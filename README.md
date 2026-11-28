# S3 bucket Exporter

S3-bucket-exporter collects information about size and object list about all the buckets accessible by user.
Works with AWS and any S3 compatible endpoints (Minio, Ceph, Localstack, etc).

## Key Features

- **Multiple Auth Methods**: Access keys, IAM role, Web Identity (IRSA), EC2 instance profile — auto-detected
- **Credential Caching**: Credentials are cached and refreshed proactively before expiry
- **Parallel Collection**: Bucket metrics are collected concurrently
- **Partial Failure Visibility**: `s3_failed_bucket_count` metric shows how many buckets failed without hiding partial results
- **Flexible Configuration**: Supports both environment variables and command-line flags
- **Per Storage Class**: Metrics broken down by storage class (STANDARD, GLACIER, etc.)
- **Versioning Auto-Detect**: Buckets that never had versioning enabled are listed via the faster `ListObjectsV2`; versioned and suspended buckets via `ListObjectVersions`
- **S3-Compatible**: Works with AWS and any S3-compatible endpoint (MinIO, Ceph, Localstack, etc.)

## Metrics

Endpoint-level metrics:
  - `s3_endpoint_up` — 1 if all buckets were listed successfully, 0 otherwise
  - `s3_bucket_count` — total number of monitored buckets
  - `s3_failed_bucket_count` — number of buckets that failed to list
  - `s3_total_size{versionStatus="current|noncurrent"}` — total size across all buckets, by storage class and version status
  - `s3_total_object_number{versionStatus="current|noncurrent"}` — total object count across all buckets, by storage class and version status
  - `s3_total_delete_markers` — total delete marker count across all buckets
  - `s3_list_total_duration_seconds` — total time spent listing all buckets
  - `s3_auth_attempts_total{method="keys|iam",status="success|error"}` — authentication attempts by method and status

Bucket-level metrics:
  - `s3_bucket_size{versionStatus="current|noncurrent"}` — size per bucket, storage class, and version status
  - `s3_bucket_object_number{versionStatus="current|noncurrent"}` — object count per bucket, storage class, and version status
  - `s3_bucket_delete_markers` — delete marker count per bucket
  - `s3_list_duration_seconds` — time spent listing objects in a bucket

## Getting Started

### Basic Usage

Run from command-line:

```sh
./s3-bucket-exporter [flags]
```

### Example with Minimal Parameters

```sh
./s3-bucket-exporter -s3_endpoint=http://127.0.0.1:9000 -s3_access_key=minioadmin -s3_secret_key=minioadmin
```

### Docker Example

```sh
docker run -p 9655:9655 -d \
  -e S3_ENDPOINT=http://127.0.0.1:9000 \
  -e S3_ACCESS_KEY=minioadmin \
  -e S3_SECRET_KEY=minioadmin \
  -e S3_BUCKET_NAMES=my-bucket-name \
  ghcr.io/tropnikovvl/s3-bucket-exporter:latest
```

### AWS Example

```sh
./s3-bucket-exporter \
  -s3_access_key ABCD12345678 \
  -s3_secret_key mySecretKey \
  -s3_bucket_names=my-bucket-name \
  -s3_region=us-east-1
```

> Note: For AWS, all buckets must be in the same region to avoid "BucketRegionError" errors or manually limit the list of buckets. An example of IAM policy can be found [here](./deployments/aws/iam-policy.json)

> Note: `s3:GetBucketVersioning` is used to detect each bucket's versioning status. If it is denied, the exporter falls back to `ListObjectVersions` for that bucket. Listing needs `s3:ListBucket` (never-versioned buckets, `ListObjectsV2`) and `s3:ListBucketVersions` (versioned buckets); the example policy's `s3:List*` covers both.

### Helm Example

```sh
helm install s3-bucket-exporter \
  --namespace s3-bucket-exporter \
  --create-namespace oci://ghcr.io/tropnikovvl/chart/s3-bucket-exporter \
  --version 2.5.0
```

## Configuration

The exporter supports both command-line arguments and environment variables (arguments take precedence).

### Main Configuration Options

| Environment Variable | Argument | Description | Default | Example |
|---------------------|----------|-------------|---------|---------|
| S3_BUCKET_NAMES | -s3_bucket_names | Comma-separated list of buckets to monitor (empty = all buckets) | | my-bucket,other-bucket |
| S3_ENDPOINT | -s3_endpoint | S3 endpoint URL | s3.us-east-1.amazonaws.com | http://127.0.0.1:9000 |
| S3_ACCESS_KEY | -s3_access_key | AWS access key ID | | AKIAXXXXXXXX |
| S3_SECRET_KEY | -s3_secret_key | AWS secret access key | | xxxxxxxxxxxxx |
| S3_REGION | -s3_region | AWS region | us-east-1 | eu-west-1 |
| S3_FORCE_PATH_STYLE | -s3_force_path_style | Use path-style addressing | false | true |
| S3_SKIP_TLS_VERIFY | -s3_skip_tls_verify | Skip TLS certificate verification | false | true |
| LISTEN_PORT | -listen_port | Port to listen on | :9655 | :9123 |
| LOG_LEVEL | -log_level | Logging level | info | debug |
| LOG_FORMAT | -log_format | Log format | text | json |
| SCRAPE_INTERVAL | -scrape_interval | Metrics update interval | 5m | 30s |
| S3_MAX_CONCURRENCY | -s3_max_concurrency | Maximum number of concurrent S3 LIST operations | 25 | 50 |

> Warning: For security reasons, avoid passing credentials via command line arguments

### Listing performance

Large buckets are listed in parallel: the exporter discovers a bucket's key
structure via the `/` delimiter and lists key ranges concurrently. The total
number of in-flight S3 LIST operations across all buckets and ranges is bounded
by `S3_MAX_CONCURRENCY`.

Flat and skewed buckets are split adaptively at run time: idle workers find a
split key inside a range that is still being listed. This sends extra
`MaxKeys=2` LIST requests, billed as LIST requests on AWS. On backends where
such a probe costs about as much as a full page, the exporter turns adaptive
splitting off for that scrape.

## Authentication

The exporter automatically detects the authentication method based on the provided configuration. Credentials are cached and refreshed proactively before their actual expiry (the cache TTL is derived from the credentials' actual expiry).

### Supported Authentication Methods

| Method | When used | Cache TTL |
|--------|-----------|-----------|
| **Access Keys** | `S3_ACCESS_KEY` and `S3_SECRET_KEY` are both set | Never expires |
| **Default credential chain** | No static keys provided | Until credential expiry |

The default chain is `LoadDefaultConfig` from the AWS SDK. The exporter adds
nothing to it. The chain covers:

- **IRSA** — `AWS_WEB_IDENTITY_TOKEN_FILE` with `AWS_ROLE_ARN`. The EKS pod
  identity webhook injects both variables. IRSA therefore works by default,
  with no configuration in the exporter.
- **EKS Pod Identity** — the container credentials provider
  (`AWS_CONTAINER_CREDENTIALS_FULL_URI` with
  `AWS_CONTAINER_AUTHORIZATION_TOKEN_FILE`). The EKS Pod Identity Agent injects
  both variables.
- **Assume role from a profile** — a profile in `~/.aws/config` with `role_arn`
  and either `source_profile` or `credential_source`.
- **Web identity from a profile** — a profile with `web_identity_token_file`.
- **ECS task role** — the container credentials provider, as for EKS Pod
  Identity.
- **EC2 instance metadata (IMDS)**.

> Note: the SDK does not use `AWS_ROLE_ARN` alone, without
> `AWS_WEB_IDENTITY_TOKEN_FILE`. A role on top of IMDS or IRSA credentials needs
> a `~/.aws/config` profile. The distroless image does not contain that file,
> so the deployment must mount it into the container.

### Security Features

- **TLS Verification**: Optional TLS certificate verification (`S3_SKIP_TLS_VERIFY`)
- **Credential Protection**: Credentials are never logged or exposed in metrics

## Prometheus Configuration

Example scrape config:
```yaml
scrape_configs:
  - job_name: 's3bucket'
    static_configs:
      - targets: ['localhost:9655']
```

## Grafana Dashboard

A sample Grafana dashboard is available at [grafana/templates/grafana-s3bucket-dashboard.json](grafana/templates/grafana-s3bucket-dashboard.json):

![](grafana/static/grafana-s3bucket-dashboard.png)

## Troubleshooting

### Common Issues

1. **Authentication Failures**:
   - Verify credentials are correct
   - Check IAM role permissions
   - Ensure proper region is specified

2. **Connection Issues**:
   - Verify endpoint URL is correct
   - Check network connectivity
   - Validate TLS certificates if using HTTPS

3. **Performance Issues**:
   - Increase scrape interval for large bucket counts
   - Use specific bucket names instead of scanning all buckets
   - Ensure proper instance sizing

## Development

### Building from Source

```sh
make build
```

### Running Tests

```sh
make test
```

```sh
make e2e-test
```

### Contributing

Contributions are welcome! Please follow the contribution guidelines in CONTRIBUTING.md
