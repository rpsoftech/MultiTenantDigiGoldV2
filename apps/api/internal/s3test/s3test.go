// Package s3test gives a test its own bucket on a local S3 compatible server.
package s3test

import (
	"context"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/changelog/archive"
)

// Region is the region the test server signs for.
const Region = "us-east-1"

// Bucket creates an empty bucket with the root key of the server named by TEST_S3_ENDPOINT, TEST_S3_ACCESS_KEY_ID
// and TEST_S3_SECRET_ACCESS_KEY, and returns how to reach it and a client with the same key for the test's own setup.
// Without TEST_S3_ENDPOINT the test is skipped, unless REQUIRE_TEST_S3 is set, which makes it fail.
func Bucket(t testing.TB) (archive.S3Options, *minio.Client) {
	t.Helper()
	endpoint := os.Getenv("TEST_S3_ENDPOINT")
	if endpoint == "" {
		if os.Getenv("REQUIRE_TEST_S3") != "" {
			t.Fatal("TEST_S3_ENDPOINT is not set")
		}
		t.Skip("TEST_S3_ENDPOINT is not set")
	}
	o := archive.S3Options{
		Endpoint: endpoint, Region: Region, Bucket: "t-" + strings.ReplaceAll(uuid.NewString(), "-", ""),
		AccessKeyID: os.Getenv("TEST_S3_ACCESS_KEY_ID"), SecretAccessKey: os.Getenv("TEST_S3_SECRET_ACCESS_KEY"),
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	c, err := minio.New(u.Host, &minio.Options{
		Creds:  credentials.NewStaticV4(o.AccessKeyID, o.SecretAccessKey, ""),
		Secure: u.Scheme == "https", Region: Region,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := c.MakeBucket(ctx, o.Bucket, minio.MakeBucketOptions{Region: Region}); err != nil {
		t.Fatalf("make bucket: %v", err)
	}
	return o, c
}
