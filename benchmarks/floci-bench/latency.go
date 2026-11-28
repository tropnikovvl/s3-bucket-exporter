package main

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"golang.org/x/sync/errgroup"
)

const (
	latencyPages   = 25
	latencyProbeMK = 2
	nonASCIIMarker = "obj-я"
)

// latencyMarker returns the listing marker at position pos (0..1) of the seeded
// key range. Position 0 means "list from the start" (empty marker).
func latencyMarker(pos float64, objects, prefixes int, layout string) string {
	if pos == 0 {
		return ""
	}
	return keyFor(int(pos*float64(objects)), objects, prefixes, layout)
}

// listCall issues one listing request and returns the number of entries it returned.
type listCall func(ctx context.Context, marker string, maxKeys int32) (int, error)

func versionsCall(client *s3.Client, bucket string) listCall {
	return func(ctx context.Context, marker string, maxKeys int32) (int, error) {
		in := &s3.ListObjectVersionsInput{Bucket: aws.String(bucket)}
		if marker != "" {
			in.KeyMarker = aws.String(marker)
		}
		if maxKeys > 0 {
			in.MaxKeys = aws.Int32(maxKeys)
		}
		out, err := client.ListObjectVersions(ctx, in)
		if err != nil {
			return 0, err
		}
		return len(out.Versions) + len(out.DeleteMarkers), nil
	}
}

func v2Call(client *s3.Client, bucket string) listCall {
	return func(ctx context.Context, marker string, maxKeys int32) (int, error) {
		in := &s3.ListObjectsV2Input{Bucket: aws.String(bucket)}
		if marker != "" {
			in.StartAfter = aws.String(marker)
		}
		if maxKeys > 0 {
			in.MaxKeys = aws.Int32(maxKeys)
		}
		out, err := client.ListObjectsV2(ctx, in)
		if err != nil {
			return 0, err
		}
		return len(out.Contents), nil
	}
}

func medianDuration(d []time.Duration) time.Duration {
	if len(d) == 0 {
		return 0
	}
	s := append([]time.Duration(nil), d...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	return s[len(s)/2]
}

// measureLatency times a full page against a MaxKeys=2 probe at three marker
// positions for both listing APIs, then 25 pages serial vs parallel, then a
// non-ASCII marker probe.
func measureLatency(ctx context.Context, client *s3.Client, bucket string, objects, prefixes int, layout string, reps int) error {
	if reps < 1 {
		reps = 1
	}
	apis := []struct {
		name string
		call listCall
	}{
		{"ListObjectVersions", versionsCall(client, bucket)},
		{"ListObjectsV2", v2Call(client, bucket)},
	}

	fmt.Printf("Latency (reps=%d, objects=%d, layout=%s)\n", reps, objects, layout)
	for _, api := range apis {
		fmt.Printf("\n%s\n", api.name)
		fmt.Printf("  %-6s %-10s %-12s %s\n", "pos", "MaxKeys", "median", "entries")
		for _, pos := range []float64{0, 0.5, 0.99} {
			marker := latencyMarker(pos, objects, prefixes, layout)
			for _, mk := range []int32{0, latencyProbeMK} {
				durs := make([]time.Duration, 0, reps)
				entries := 0
				for r := 0; r < reps; r++ {
					start := time.Now()
					n, err := api.call(ctx, marker, mk)
					if err != nil {
						return fmt.Errorf("%s pos=%.2f maxkeys=%d: %w", api.name, pos, mk, err)
					}
					durs = append(durs, time.Since(start))
					entries = n
				}
				mkLabel := "unset"
				if mk > 0 {
					mkLabel = fmt.Sprint(mk)
				}
				fmt.Printf("  %-6.2f %-10s %-12s %d\n", pos, mkLabel, medianDuration(durs).Round(time.Millisecond), entries)
			}
		}

		markers := make([]string, latencyPages)
		for i := range markers {
			markers[i] = latencyMarker(float64(i)/latencyPages, objects, prefixes, layout)
		}
		serialStart := time.Now()
		for _, m := range markers {
			if _, err := api.call(ctx, m, 0); err != nil {
				return fmt.Errorf("%s serial pages: %w", api.name, err)
			}
		}
		serial := time.Since(serialStart)

		parStart := time.Now()
		g, gctx := errgroup.WithContext(ctx)
		for _, m := range markers {
			g.Go(func() error {
				_, err := api.call(gctx, m, 0)
				return err
			})
		}
		if err := g.Wait(); err != nil {
			return fmt.Errorf("%s parallel pages: %w", api.name, err)
		}
		parallel := time.Since(parStart)
		ratio := 0.0
		if parallel > 0 {
			ratio = serial.Seconds() / parallel.Seconds()
		}
		fmt.Printf("  %d pages: serial=%s  parallel=%s  ratio=%.1fx\n",
			latencyPages, serial.Round(time.Millisecond), parallel.Round(time.Millisecond), ratio)
	}

	fmt.Println("\nNon-ASCII marker probe (MaxKeys=2):")
	for _, api := range apis {
		res := "ok"
		if _, err := api.call(ctx, nonASCIIMarker, latencyProbeMK); err != nil {
			res = "error: " + err.Error()
		}
		fmt.Printf("  %-20s %s\n", api.name, res)
	}
	fmt.Println()
	return nil
}
