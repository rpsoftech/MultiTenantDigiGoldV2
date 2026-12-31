package archive_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/changelog/archive"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/s3test"
)

func TestS3CheckIndia(t *testing.T) {
	for _, o := range []archive.S3Options{
		{Region: "ap-south-1"},
		{Region: "ap-south-2", Endpoint: "https://s3.ap-south-2.amazonaws.com"},
		{Region: "asia-south1", Endpoint: "https://storage.googleapis.com"},
		{Region: "blr1", Endpoint: "https://blr1.digitaloceanspaces.com"},
	} {
		if err := o.CheckIndia(); err != nil {
			t.Errorf("%+v refused: %v", o, err)
		}
	}
	for name, o := range map[string]archive.S3Options{
		"no region":             {},
		"singapore":             {Region: "ap-southeast-1"},
		"auto":                  {Region: "auto", Endpoint: "https://objects.example.com"},
		"global aws host":       {Region: "ap-south-1", Endpoint: "https://s3.amazonaws.com"},
		"aws host elsewhere":    {Region: "ap-south-1", Endpoint: "https://s3.us-east-1.amazonaws.com"},
		"plain http":            {Region: "ap-south-1", Endpoint: "http://objects.example.com"},
		"endpoint with a path":  {Region: "ap-south-1", Endpoint: "https://objects.example.com/bucket"},
		"credentials in a url ": {Region: "ap-south-1", Endpoint: "https://key:secret@objects.example.com"},
		"a fragment":            {Region: "ap-south-1", Endpoint: "https://objects.example.com#x"},
		"an empty fragment":     {Region: "ap-south-1", Endpoint: "https://objects.example.com#"},
	} {
		if err := o.CheckIndia(); err == nil {
			t.Errorf("%s accepted", name)
		} else if strings.Contains(err.Error(), "secret@") {
			t.Errorf("%s echoes the credentials: %v", name, err)
		}
	}
}

func TestS3NeedsEverySetting(t *testing.T) {
	full := archive.S3Options{Region: "ap-south-1", Bucket: "b", AccessKeyID: "k", SecretAccessKey: "s"}
	if _, err := archive.NewS3(full); err != nil {
		t.Fatal(err)
	}
	for name, strip := range map[string]func(*archive.S3Options){
		"region": func(o *archive.S3Options) { o.Region = "" },
		"bucket": func(o *archive.S3Options) { o.Bucket = "" },
		"key id": func(o *archive.S3Options) { o.AccessKeyID = "" },
		"secret": func(o *archive.S3Options) { o.SecretAccessKey = "" },
	} {
		o := full
		strip(&o)
		if _, err := archive.NewS3(o); err == nil {
			t.Errorf("built without the %s", name)
		}
	}
}

// Stores differ in how they say that an object is not there. A missing bucket must still be an error.
func TestS3ReadsEveryMissingObjectAsNotFound(t *testing.T) {
	for _, c := range []struct {
		code    string
		missing bool
	}{{"NoSuchKey", true}, {"NotFound", true}, {"", true}, {"NoSuchBucket", false}} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/xml")
			// A HEAD answer has no body, this header is how the client library learns the code there.
			if r.Method == http.MethodHead && c.code != "" {
				w.Header().Set("x-minio-error-code", c.code)
			}
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("<Error><Code>" + c.code + "</Code></Error>"))
		}))
		s, err := archive.NewS3(archive.S3Options{Endpoint: srv.URL, Region: "ap-south-1", Bucket: "bucket", AccessKeyID: "k", SecretAccessKey: "s"})
		if err != nil {
			t.Fatal(err)
		}
		ctx := context.Background()
		_, getErr := s.Get(ctx, "a/b")
		if errors.Is(getErr, archive.ErrNotFound) != c.missing || getErr == nil {
			t.Errorf("get, code %q: %v", c.code, getErr)
		}
		ok, existsErr := s.Exists(ctx, "a/b")
		if ok || (existsErr == nil) != c.missing {
			t.Errorf("exists, code %q: %v %v", c.code, ok, existsErr)
		}
		srv.Close()
	}
}

// A server that refuses everything and repeats the credentials in its message, the worst case for the log.
func TestS3ErrorsNeverCarryTheCredentials(t *testing.T) {
	const id, secret = "AKIDVERYSECRETID", "very-secret-access-key-value"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("<Error><Code>AccessDenied</Code><Message>denied for " + id + " " + secret + "</Message></Error>"))
	}))
	defer srv.Close()
	s, err := archive.NewS3(archive.S3Options{Endpoint: srv.URL, Region: "ap-south-1", Bucket: "bucket", AccessKeyID: id, SecretAccessKey: secret})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	_, getErr := s.Get(ctx, "a/b")
	ok, existsErr := s.Exists(ctx, "a/b")
	keys, listErr := s.List(ctx, "a/")
	for op, err := range map[string]error{
		"put": s.Put(ctx, "a/b", []byte("x")), "get": getErr, "exists": existsErr, "list": listErr, "delete": s.Delete(ctx, "a/b"),
	} {
		switch {
		case err == nil:
			t.Errorf("%s: a refused request is not an error", op)
		case errors.Is(err, archive.ErrNotFound):
			t.Errorf("%s: a refused request reads as a missing object", op)
		case strings.Contains(err.Error(), id), strings.Contains(err.Error(), secret):
			t.Errorf("%s: credentials in the error: %v", op, err)
		}
	}
	if ok || keys != nil {
		t.Fatalf("a refused request returned data: %v %v", ok, keys)
	}
}

func TestS3AgainstAServer(t *testing.T) {
	o, _ := s3test.Bucket(t)
	s, err := archive.NewS3(o)
	if err != nil {
		t.Fatal(err)
	}
	storeContract(t, s)
}

func storeContract(t *testing.T, s archive.Store) {
	t.Helper()
	ctx := context.Background()
	const key = "backups/hourly/2026/12/21/10.dump.enc"
	body := bytes.Repeat([]byte{0, 1, 2, 0xff}, 1<<16)
	if ok, err := s.Exists(ctx, key); err != nil || ok {
		t.Fatalf("exists before put: %v %v", ok, err)
	}
	if _, err := s.Get(ctx, key); !errors.Is(err, archive.ErrNotFound) {
		t.Fatalf("get before put: %v", err)
	}
	if err := s.Delete(ctx, key); !errors.Is(err, archive.ErrNotFound) {
		t.Fatalf("delete before put: %v", err)
	}
	for _, b := range [][]byte{[]byte("first"), body} {
		if err := s.Put(ctx, key, b); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := s.Get(ctx, key); err != nil || !bytes.Equal(got, body) {
		t.Fatalf("get: %d bytes %v", len(got), err)
	}
	for _, k := range []string{"backups/hourly/2026/12/21/09.dump.enc", "backups/monthly/2026/12.dump.enc"} {
		if err := s.Put(ctx, k, []byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.List(ctx, "backups/hourly/")
	if err != nil || !slices.Equal(got, []string{"backups/hourly/2026/12/21/09.dump.enc", key}) {
		t.Fatalf("list: %v %v", got, err)
	}
	if err := s.Delete(ctx, key); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.Exists(ctx, key); err != nil || ok {
		t.Fatalf("exists after delete: %v %v", ok, err)
	}
	for _, bad := range []string{"../x", "/abs", "A"} {
		if err := s.Put(ctx, bad, []byte("x")); err == nil {
			t.Errorf("put accepted %q", bad)
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if keys, err := s.List(cancelled, "backups/"); !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled list must fail, not return a part: %v %v", keys, err)
	}
}

// The policy of docs/backups.md must be enough for every operation, and must not allow removing an old version.
// TEST_S3_LIMITED_ACCESS_KEY_ID names a second, unprivileged user of the test server.
func TestS3DocumentedPolicyIsEnough(t *testing.T) {
	o, root := s3test.Bucket(t)
	id, secret := os.Getenv("TEST_S3_LIMITED_ACCESS_KEY_ID"), os.Getenv("TEST_S3_LIMITED_SECRET_ACCESS_KEY")
	if id == "" {
		if os.Getenv("REQUIRE_TEST_S3") != "" {
			t.Fatal("TEST_S3_LIMITED_ACCESS_KEY_ID is not set")
		}
		t.Skip("TEST_S3_LIMITED_ACCESS_KEY_ID is not set")
	}
	ctx := context.Background()
	limited := o
	limited.AccessKeyID, limited.SecretAccessKey = id, secret
	s, err := archive.NewS3(limited)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.List(ctx, "backups/"); err == nil {
		t.Fatal("the limited user has access before any policy, so this test proves nothing")
	}
	if err := root.EnableVersioning(ctx, o.Bucket); err != nil {
		t.Fatal(err)
	}
	if err := root.SetBucketPolicy(ctx, o.Bucket, documentedPolicy(t, id, o.Bucket)); err != nil {
		t.Fatal(err)
	}
	storeContract(t, s)
	// The deleted object of the contract is still there as an old version, and this key cannot remove it.
	old := ""
	for v := range root.ListObjects(ctx, o.Bucket, minio.ListObjectsOptions{Prefix: "backups/", Recursive: true, WithVersions: true}) {
		if v.Err != nil {
			t.Fatal(v.Err)
		}
		if !v.IsDeleteMarker && v.Key == "backups/hourly/2026/12/21/10.dump.enc" {
			old = v.VersionID
		}
	}
	if old == "" {
		t.Fatal("a delete removed every version of a versioned bucket")
	}
	lc := rawClient(t, limited)
	err = lc.RemoveObject(ctx, o.Bucket, "backups/hourly/2026/12/21/10.dump.enc", minio.RemoveObjectOptions{VersionID: old})
	if err == nil {
		t.Fatal("the documented key removed an old version")
	}
}

// documentedPolicy reads the policy out of docs/backups.md, so the text and the test cannot drift apart.
func documentedPolicy(t *testing.T, principal, bucket string) string {
	t.Helper()
	doc, err := os.ReadFile("../../../../../docs/backups.md")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(strings.ReplaceAll(string(doc), "\r\n", "\n"), "```json\n")
	raw, _, ok2 := strings.Cut(rest, "\n```")
	if !ok || !ok2 {
		t.Fatal("docs/backups.md has no json policy block")
	}
	var p struct {
		Version   string
		Statement []map[string]any
	}
	if err := json.Unmarshal([]byte(strings.ReplaceAll(raw, "BUCKET", bucket)), &p); err != nil {
		t.Fatalf("policy in docs/backups.md: %v", err)
	}
	// An identity policy has no principal; the bucket policy used here needs one.
	for _, st := range p.Statement {
		st["Principal"] = map[string]any{"AWS": []string{principal}}
	}
	out, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func rawClient(t *testing.T, o archive.S3Options) *minio.Client {
	t.Helper()
	u, err := url.Parse(o.Endpoint)
	if err != nil {
		t.Fatal(err)
	}
	c, err := minio.New(u.Host, &minio.Options{
		Creds:  credentials.NewStaticV4(o.AccessKeyID, o.SecretAccessKey, ""),
		Secure: u.Scheme == "https", Region: o.Region,
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}
