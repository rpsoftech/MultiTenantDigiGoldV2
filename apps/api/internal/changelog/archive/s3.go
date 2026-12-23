package archive

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// S3Options names a bucket of an S3 compatible object store and the key that may use it.
type S3Options struct {
	// Endpoint is https://host[:port] (http only for a test server). Empty means the AWS endpoint of Region.
	Endpoint        string
	Region          string
	Bucket          string
	AccessKeyID     string
	SecretAccessKey string
}

// S3 keeps objects in one bucket under the same keys as the other stores. It needs only GetObject, PutObject and
// DeleteObject on the objects and ListBucket on the bucket; it never creates the bucket and never deletes a version.
type S3 struct {
	client  *minio.Client
	bucket  string
	secrets []string // removed from every error text
}

// indianRegions are the region names, as providers spell them, of data centres in India: AWS (Mumbai, Hyderabad),
// Google Cloud Storage (Mumbai, Delhi), Oracle Cloud (Mumbai, Hyderabad) and DigitalOcean (Bangalore).
var indianRegions = []string{
	"ap-south-1", "ap-south-2",
	"asia-south1", "asia-south2",
	"ap-mumbai-1", "ap-hyderabad-1",
	"blr1",
}

// CheckIndia refuses a bucket that is not declared to be in India or is not reached over https. It trusts the region
// name: an endpoint of another company can claim any region, which only the operator can check.
func (o S3Options) CheckIndia() error {
	region := strings.ToLower(o.Region)
	known := false
	for _, r := range indianRegions {
		known = known || r == region
	}
	if !known {
		return fmt.Errorf("region %q is not in India, use one of %s", o.Region, strings.Join(indianRegions, ", "))
	}
	u, err := o.endpoint()
	if err != nil {
		return err
	}
	if u.Scheme != "https" {
		return errors.New("the endpoint must be https")
	}
	// An AWS host names its region, so a host of another region (or the global one) is a mistake worth stopping.
	host := strings.ToLower(u.Hostname())
	if strings.HasSuffix(host, ".amazonaws.com") && !strings.Contains(host, region) {
		return fmt.Errorf("the endpoint %s is not the one of region %s", host, region)
	}
	return nil
}

func (o S3Options) endpoint() (*url.URL, error) {
	raw := o.Endpoint
	if raw == "" {
		raw = "https://s3." + strings.ToLower(o.Region) + ".amazonaws.com"
	}
	u, err := url.Parse(raw)
	// The value is not echoed: a URL can carry a password.
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || strings.Contains(raw, "#") {
		return nil, errors.New("the endpoint must be https://host[:port], without path or credentials")
	}
	return u, nil
}

// NewS3 builds the store. It does not call the server: a wrong key or bucket shows at the first operation.
func NewS3(o S3Options) (*S3, error) {
	if o.Region == "" || o.Bucket == "" || o.AccessKeyID == "" || o.SecretAccessKey == "" {
		return nil, errors.New("archive: the s3 store needs a region, a bucket, an access key id and a secret access key")
	}
	u, err := o.endpoint()
	if err != nil {
		return nil, fmt.Errorf("archive: %w", err)
	}
	c, err := minio.New(u.Host, &minio.Options{
		Creds:      credentials.NewStaticV4(o.AccessKeyID, o.SecretAccessKey, ""),
		Secure:     u.Scheme == "https",
		Region:     o.Region,
		MaxRetries: 3,
	})
	if err != nil {
		return nil, fmt.Errorf("archive: s3 client: %w", err)
	}
	return &S3{client: c, bucket: o.Bucket, secrets: []string{o.SecretAccessKey, o.AccessKeyID}}, nil
}

// redactedError hides credentials in the text of an error and keeps the chain for errors.Is.
type redactedError struct {
	msg string
	err error
}

func (e redactedError) Error() string { return e.msg }
func (e redactedError) Unwrap() error { return e.err }

func (s *S3) fail(op string, err error) error {
	msg := "archive: s3 " + op + ": " + err.Error()
	// The status code tells a refused key from a missing bucket when the server sends no body.
	if r := minio.ToErrorResponse(err); r.Code != "" {
		msg += fmt.Sprintf(" (%s, status %d)", r.Code, r.StatusCode)
	}
	for _, v := range s.secrets {
		msg = strings.ReplaceAll(msg, v, "[redacted]")
	}
	return redactedError{msg: msg, err: err}
}

// missing reports that the object is not there. Some stores answer 404 with another code or with none. A missing
// bucket is a setup mistake, not a missing object.
func missing(err error) bool {
	r := minio.ToErrorResponse(err)
	return r.Code == "NoSuchKey" || (r.StatusCode == http.StatusNotFound && r.Code != "NoSuchBucket")
}

// Put uploads body in one request, so an object is either whole or absent. The checksum lets the server refuse bytes
// that were damaged on the way.
func (s *S3) Put(ctx context.Context, key string, body []byte) error {
	if err := ValidKey(key); err != nil {
		return err
	}
	_, err := s.client.PutObject(ctx, s.bucket, key, bytes.NewReader(body), int64(len(body)), minio.PutObjectOptions{
		ContentType:      "application/octet-stream",
		DisableMultipart: true,
		SendContentMd5:   true,
	})
	if err != nil {
		return s.fail("put "+key, err)
	}
	return nil
}

func (s *S3) Get(ctx context.Context, key string) ([]byte, error) {
	if err := ValidKey(key); err != nil {
		return nil, err
	}
	obj, err := s.client.GetObject(ctx, s.bucket, key, minio.GetObjectOptions{})
	if missing(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, s.fail("get "+key, err)
	}
	defer obj.Close()
	b, err := io.ReadAll(obj)
	if missing(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, s.fail("get "+key, err)
	}
	return b, nil
}

func (s *S3) Exists(ctx context.Context, key string) (bool, error) {
	if err := ValidKey(key); err != nil {
		return false, err
	}
	_, err := s.client.StatObject(ctx, s.bucket, key, minio.StatObjectOptions{})
	if missing(err) {
		return false, nil
	}
	if err != nil {
		return false, s.fail("check "+key, err)
	}
	return true, nil
}

// List returns every matching key or an error, never a part of the list.
func (s *S3) List(ctx context.Context, prefix string) ([]string, error) {
	if err := validPrefix(prefix); err != nil {
		return nil, err
	}
	listCtx, cancel := context.WithCancel(ctx)
	defer cancel() // stops the lister when we return early
	var keys []string
	for o := range s.client.ListObjects(listCtx, s.bucket, minio.ListObjectsOptions{Prefix: prefix, Recursive: true}) {
		if o.Err != nil {
			return nil, s.fail("list "+prefix, o.Err)
		}
		if ValidKey(o.Key) == nil {
			keys = append(keys, o.Key)
		}
	}
	// The channel also closes when the context ends.
	if err := ctx.Err(); err != nil {
		return nil, s.fail("list "+prefix, err)
	}
	sort.Strings(keys)
	return keys, nil
}

// Delete removes the current object. A versioned bucket keeps the old version behind a delete marker.
func (s *S3) Delete(ctx context.Context, key string) error {
	// S3 reports success for a key that holds nothing, so ask first.
	ok, err := s.Exists(ctx, key)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotFound
	}
	if err := s.client.RemoveObject(ctx, s.bucket, key, minio.RemoveObjectOptions{}); err != nil {
		return s.fail("delete "+key, err)
	}
	return nil
}
