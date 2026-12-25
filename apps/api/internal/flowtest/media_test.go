package flowtest_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/changelog/archive"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/flowtest"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/s3test"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/server"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

const mediaAdmin = "/v1/admin/media"

// pngSeed is a small picture; another seed gives other bytes.
func pngSeed(seed byte) []byte {
	m := image.NewRGBA(image.Rect(0, 0, 24, 12))
	for i := 0; i < len(m.Pix); i += 4 {
		copy(m.Pix[i:], []byte{seed, 80, 160, 255})
	}
	m.Set(0, 0, color.White)
	var b bytes.Buffer
	if err := png.Encode(&b, m); err != nil {
		panic(err)
	}
	return b.Bytes()
}

func gzipped(b []byte) []byte {
	var out bytes.Buffer
	w := gzip.NewWriter(&out)
	_, _ = w.Write(b)
	_ = w.Close()
	return out.Bytes()
}

type answer struct {
	flowtest.Resp
	raw []byte
}

// sendRaw sends body as it is, which Call cannot do.
func sendRaw(t *testing.T, e *flowtest.Env, tn testutil.Tenant, token, method, path string, body []byte, headers ...string) answer {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	req.Host = tn.Domain
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := e.App.Test(req, fiber.TestConfig{Timeout: 30 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	a := answer{Resp: flowtest.Resp{Status: resp.StatusCode, Header: resp.Header}, raw: raw}
	_ = json.Unmarshal(raw, &a.Body)
	return a
}

func upload(t *testing.T, e *flowtest.Env, s flowtest.Session, body []byte) answer {
	t.Helper()
	return sendRaw(t, e, s.Tenant, s.Token, http.MethodPost, mediaAdmin, body, "Content-Type", "image/png")
}

func listed(t *testing.T, r flowtest.Resp) []string {
	t.Helper()
	items, ok := r.Body["items"].([]any)
	if r.Status != 200 || !ok {
		t.Fatalf("list: %d %v", r.Status, r.Body)
	}
	out := []string{}
	for _, i := range items {
		out = append(out, i.(map[string]any)["uuid"].(string))
	}
	return out
}

func stored(t *testing.T, e *flowtest.Env) []string {
	t.Helper()
	keys, err := e.MediaStore.List(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	return keys
}

func mediaRows(t *testing.T, e *flowtest.Env) int {
	t.Helper()
	return e.Count(t, `SELECT count(*) FROM media_files`)
}

func TestMediaUploadThenAnyVisitorReadsIt(t *testing.T) {
	e := flowtest.New(t)
	owner := e.Staff(t, e.A, "owner@a.test", auth.RoleOwner)

	up := upload(t, e, owner, pngSeed(1))
	id := up.Str("uuid")
	if up.Status != 201 || id == "" || up.Str("url") != "/v1/media/"+id || up.Str("content_type") != "image/png" ||
		up.Int("width") != 24 || up.Int("height") != 12 {
		t.Fatalf("upload: %d %s", up.Status, up.raw)
	}
	keys := stored(t, e)
	if len(keys) != 1 || !strings.HasPrefix(keys[0], e.A.UUID+"/media/") || !strings.HasSuffix(keys[0], ".png") {
		t.Fatalf("keys: %v", keys)
	}

	got := sendRaw(t, e, e.A, "", http.MethodGet, up.Str("url"), nil)
	if got.Status != 200 {
		t.Fatalf("read: %d %s", got.Status, got.raw)
	}
	for header, want := range map[string]string{
		"Content-Type":            "image/png",
		"X-Content-Type-Options":  "nosniff",
		"Content-Security-Policy": "default-src 'none'; sandbox",
		"Content-Disposition":     "inline",
		"Cache-Control":           "public, max-age=31536000, immutable",
	} {
		if have := got.Header.Get(header); have != want {
			t.Errorf("%s = %q, want %q", header, have, want)
		}
	}
	if _, err := png.Decode(bytes.NewReader(got.raw)); err != nil || int64(len(got.raw)) != up.Int("size_bytes") {
		t.Fatalf("body: %v, %d bytes", err, len(got.raw))
	}

	// The same picture again is the stored one.
	again := upload(t, e, owner, pngSeed(1))
	if again.Status != 200 || again.Str("uuid") != id || mediaRows(t, e) != 1 || len(stored(t, e)) != 1 {
		t.Fatalf("again: %d %s", again.Status, again.raw)
	}
	if got := listed(t, e.Call(t, owner, http.MethodGet, mediaAdmin, "", nil)); len(got) != 1 || got[0] != id {
		t.Fatalf("list: %v", got)
	}
	if n := audits(t, e, "media.upload"); n != 1 {
		t.Errorf("%d audit rows", n)
	}
	if n := e.Count(t, `SELECT count(*) FROM changelog.entries WHERE table_name = 'media_files'`); n != 1 {
		t.Errorf("%d change log entries", n)
	}

	// The page config takes the address as a logo and as a picture, and shows it only after the save.
	doc := pageDoc("Shop A")
	home := doc["pages"].(map[string]any)["home"].(map[string]any)["sections"].([]any)
	home[0].(map[string]any)["props"].(map[string]any)["logoUrl"] = up.Str("url")
	home[1].(map[string]any)["props"].(map[string]any)["imageUrl"] = up.Str("url")
	public := func() string {
		raw, _ := json.Marshal(e.CallTenant(t, e.A, "", http.MethodGet, "/v1/page-config", "", nil).Body)
		return string(raw)
	}
	if strings.Contains(public(), id) {
		t.Fatal("the picture is in the page before a save")
	}
	if r := e.Call(t, owner, http.MethodPut, pageAdmin, "", map[string]any{"base_version": 0, "config": doc}); r.Status != 200 {
		t.Fatalf("save: %d %v", r.Status, r.Body)
	}
	if !strings.Contains(public(), up.Str("url")) {
		t.Fatal("the saved page has no picture")
	}
}

func TestMediaOfAnotherShopIsNotFoundAndNotListed(t *testing.T) {
	e := flowtest.New(t)
	ownerA := e.Staff(t, e.A, "owner@a.test", auth.RoleOwner)
	ownerB := e.Staff(t, e.B, "owner@b.test", auth.RoleOwner)
	a := upload(t, e, ownerA, pngSeed(1))
	if a.Status != 201 {
		t.Fatalf("upload: %d %s", a.Status, a.raw)
	}

	if r := sendRaw(t, e, e.B, "", http.MethodGet, a.Str("url"), nil); r.Status != 404 {
		t.Errorf("another shop's domain: %d %s", r.Status, r.raw)
	}
	if got := listed(t, e.Call(t, ownerB, http.MethodGet, mediaAdmin, "", nil)); len(got) != 0 {
		t.Errorf("shop B lists %v", got)
	}
	// The same picture uploaded by B is B's own row and file.
	b := upload(t, e, ownerB, pngSeed(1))
	if b.Status != 201 || b.Str("uuid") == a.Str("uuid") {
		t.Fatalf("shop B: %d %s", b.Status, b.raw)
	}
	keys := stored(t, e)
	if len(keys) != 2 {
		t.Fatalf("keys: %v", keys)
	}
	if got := listed(t, e.Call(t, ownerA, http.MethodGet, mediaAdmin, "", nil)); len(got) != 1 || got[0] != a.Str("uuid") {
		t.Errorf("shop A lists %v", got)
	}
	// B's owner is nobody on A's domain.
	if r := sendRaw(t, e, e.A, ownerB.Token, http.MethodPost, mediaAdmin, pngSeed(2)); r.Status != 401 {
		t.Errorf("B's owner on A's domain: %d %s", r.Status, r.raw)
	}
	for _, path := range []string{"/v1/media/not-a-uuid", "/v1/media/0198f000-0000-7000-8000-000000000000"} {
		if r := sendRaw(t, e, e.A, "", http.MethodGet, path, nil); r.Status != 404 {
			t.Errorf("%s: %d", path, r.Status)
		}
	}
}

func TestMediaUploadIsForTheOwnerOnly(t *testing.T) {
	e := flowtest.New(t)
	for _, who := range []struct {
		name  string
		token string
		want  int
	}{
		{"nobody", "", 401},
		{"counter staff", e.Staff(t, e.A, "c@a.test", auth.RoleCounterStaff).Token, 403},
		{"accountant", e.Staff(t, e.A, "acc@a.test", auth.RoleAccountant).Token, 403},
		{"customer", e.Customer(t, e.A, "9800000001").Token, 403},
	} {
		if r := sendRaw(t, e, e.A, who.token, http.MethodPost, mediaAdmin, pngSeed(1)); r.Status != who.want {
			t.Errorf("%s uploads: %d %s", who.name, r.Status, r.raw)
		}
		if r := sendRaw(t, e, e.A, who.token, http.MethodGet, mediaAdmin, nil); r.Status != who.want {
			t.Errorf("%s lists: %d %s", who.name, r.Status, r.raw)
		}
	}
	if mediaRows(t, e) != 0 || len(stored(t, e)) != 0 {
		t.Fatal("something was stored")
	}
}

// The type comes from the bytes: what the request calls them changes nothing.
func TestMediaRefusesWhatIsNotAnAllowedPicture(t *testing.T) {
	e := flowtest.New(t)
	owner := e.Staff(t, e.A, "owner@a.test", auth.RoleOwner)
	huge := pngSeed(1)
	// The width and height of the header, with its checksum put right.
	binary.BigEndian.PutUint32(huge[16:], 50000)
	binary.BigEndian.PutUint32(huge[20:], 50000)
	binary.BigEndian.PutUint32(huge[29:], crc32.ChecksumIEEE(huge[12:29]))

	for _, tc := range []struct {
		name, code string
		status     int
		body       []byte
		headers    []string
	}{
		{"html named as png", "not_an_image", 415, []byte("<script>alert(1)</script>"), []string{"Content-Type", "image/png"}},
		{"svg", "not_an_image", 415, []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`), []string{"Content-Type", "image/svg+xml"}},
		{"a gif", "not_an_image", 415, []byte("GIF89a\x01\x00\x01\x00\x00\x00\x00;"), []string{"Content-Type", "image/gif"}},
		{"an encoded body is not unpacked", "not_an_image", 415, gzipped(pngSeed(1)), []string{"Content-Encoding", "gzip"}},
		{"empty", "not_an_image", 415, nil, nil},
		{"over 2 MB", "image_too_large", 413, append(pngSeed(1), make([]byte, 2<<20)...), nil},
		{"huge dimensions", "image_dimensions", 400, huge, nil},
	} {
		r := sendRaw(t, e, e.A, owner.Token, http.MethodPost, mediaAdmin, tc.body, tc.headers...)
		if r.Status != tc.status || r.ErrCode() != tc.code {
			t.Errorf("%s: %d %s", tc.name, r.Status, r.raw)
		}
	}
	if mediaRows(t, e) != 0 || len(stored(t, e)) != 0 {
		t.Fatal("something was stored")
	}

	// Data after the picture is not kept.
	up := upload(t, e, owner, append(pngSeed(3), "<script>HIDDEN</script>"...))
	got := sendRaw(t, e, e.A, "", http.MethodGet, up.Str("url"), nil)
	if up.Status != 201 || got.Status != 200 || bytes.Contains(got.raw, []byte("HIDDEN")) {
		t.Fatalf("tail: %d %d", up.Status, got.Status)
	}
}

// brokenStore fails as told. The text it fails with must never reach a client.
type brokenStore struct {
	*archive.Memory
	put, get bool
}

const storeSecret = "store-internal-detail"

func (b *brokenStore) Put(ctx context.Context, key string, body []byte) error {
	if b.put {
		return errors.New(storeSecret)
	}
	return b.Memory.Put(ctx, key, body)
}

func (b *brokenStore) Get(ctx context.Context, key string) ([]byte, error) {
	if b.get {
		return nil, errors.New(storeSecret)
	}
	return b.Memory.Get(ctx, key)
}

func TestMediaStorageFailureLeavesNoRow(t *testing.T) {
	e := flowtest.New(t)
	owner := e.Staff(t, e.A, "owner@a.test", auth.RoleOwner)
	store := &brokenStore{Memory: e.MediaStore, put: true}
	e.Media.Store = store

	r := upload(t, e, owner, pngSeed(1))
	if r.Status != 500 || r.ErrCode() != "internal" || bytes.Contains(r.raw, []byte(storeSecret)) {
		t.Fatalf("put fails: %d %s", r.Status, r.raw)
	}
	if mediaRows(t, e) != 0 || audits(t, e, "media.upload") != 0 {
		t.Fatal("a row without a file")
	}

	store.put = false
	up := upload(t, e, owner, pngSeed(1))
	if up.Status != 201 {
		t.Fatalf("after recovery: %d %s", up.Status, up.raw)
	}
	store.get = true
	if r := sendRaw(t, e, e.A, "", http.MethodGet, up.Str("url"), nil); r.Status != 500 || bytes.Contains(r.raw, []byte(storeSecret)) ||
		r.Header.Get("Cache-Control") != "" {
		t.Fatalf("get fails: %d %v %s", r.Status, r.Header, r.raw)
	}
	store.get = false

	// A file that was lost is a 404, and sending the picture again brings it back under the same address.
	if err := e.MediaStore.Delete(context.Background(), stored(t, e)[0]); err != nil {
		t.Fatal(err)
	}
	if r := sendRaw(t, e, e.A, "", http.MethodGet, up.Str("url"), nil); r.Status != 404 {
		t.Fatalf("lost file: %d", r.Status)
	}
	if again := upload(t, e, owner, pngSeed(1)); again.Status != 200 || again.Str("uuid") != up.Str("uuid") {
		t.Fatalf("again: %d %s", again.Status, again.raw)
	}
	if r := sendRaw(t, e, e.A, "", http.MethodGet, up.Str("url"), nil); r.Status != 200 {
		t.Fatalf("restored: %d", r.Status)
	}
}

// The same round trip with the store a server uses for a bucket.
func TestMediaInAnS3Bucket(t *testing.T) {
	options, _ := s3test.Bucket(t)
	store, err := archive.NewS3(options)
	if err != nil {
		t.Fatal(err)
	}
	e := flowtest.New(t)
	e.Media.Store = store
	owner := e.Staff(t, e.A, "owner@a.test", auth.RoleOwner)
	up := upload(t, e, owner, pngSeed(1))
	if up.Status != 201 {
		t.Fatalf("upload: %d %s", up.Status, up.raw)
	}
	got := sendRaw(t, e, e.A, "", http.MethodGet, up.Str("url"), nil)
	if got.Status != 200 || int64(len(got.raw)) != up.Int("size_bytes") {
		t.Fatalf("read: %d %s", got.Status, got.raw)
	}
	keys, err := store.List(context.Background(), e.A.UUID+"/media/")
	if err != nil || len(keys) != 1 {
		t.Fatalf("keys: %v %v", keys, err)
	}
	if again := upload(t, e, owner, pngSeed(1)); again.Status != 200 || again.Str("uuid") != up.Str("uuid") {
		t.Fatalf("again: %d %s", again.Status, again.raw)
	}
}

func TestMediaLimitsOfAShop(t *testing.T) {
	e := flowtest.New(t)
	ownerA := e.Staff(t, e.A, "owner@a.test", auth.RoleOwner)
	ownerB := e.Staff(t, e.B, "owner@b.test", auth.RoleOwner)
	e.Media.MaxFiles = 2
	first := upload(t, e, ownerA, pngSeed(1))
	if first.Status != 201 || upload(t, e, ownerA, pngSeed(2)).Status != 201 {
		t.Fatalf("upload: %d %s", first.Status, first.raw)
	}
	if r := upload(t, e, ownerA, pngSeed(3)); r.Status != 409 || r.ErrCode() != "media_limit" {
		t.Fatalf("third: %d %s", r.Status, r.raw)
	}
	if len(stored(t, e)) != 2 || mediaRows(t, e) != 2 {
		t.Fatalf("a refused upload left something: %v", stored(t, e))
	}
	// A full shop still gets the address of a picture it has, and another shop is not full.
	if r := upload(t, e, ownerA, pngSeed(1)); r.Status != 200 || r.Str("uuid") != first.Str("uuid") {
		t.Fatalf("same again: %d %s", r.Status, r.raw)
	}
	if r := upload(t, e, ownerB, pngSeed(3)); r.Status != 201 {
		t.Fatalf("shop B: %d %s", r.Status, r.raw)
	}

	e.Media.MaxFiles = 0
	e.Media.MaxTotalBytes = int64(e.Count(t, `SELECT sum(size_bytes) FROM media_files WHERE tenant_id = $1`, e.A.ID)) + 10
	if r := upload(t, e, ownerA, pngSeed(4)); r.Status != 409 || r.ErrCode() != "media_limit" {
		t.Fatalf("over the total size: %d %s", r.Status, r.raw)
	}
}

// gatedStore holds every Put until all of them have arrived, so that the uploads add their rows at the same time.
type gatedStore struct {
	*archive.Memory
	arrived sync.WaitGroup
}

func (g *gatedStore) Put(ctx context.Context, key string, body []byte) error {
	g.arrived.Done()
	g.arrived.Wait()
	return g.Memory.Put(ctx, key, body)
}

// Uploads that run at once cannot get past a limit together.
func TestMediaLimitHoldsForUploadsAtOnce(t *testing.T) {
	const uploads = 8
	e := flowtest.New(t)
	owner := e.Staff(t, e.A, "owner@a.test", auth.RoleOwner)
	e.Media.MaxFiles = 1
	gate := &gatedStore{Memory: e.MediaStore}
	gate.arrived.Add(uploads)
	e.Media.Store = gate
	statuses := make(chan int, uploads)
	for i := range uploads {
		go func() {
			req := httptest.NewRequest(http.MethodPost, mediaAdmin, bytes.NewReader(pngSeed(byte(10+i))))
			req.Host = e.A.Domain
			req.Header.Set("Authorization", "Bearer "+owner.Token)
			resp, err := e.App.Test(req, fiber.TestConfig{Timeout: 30 * time.Second})
			if err != nil {
				statuses <- 0
				return
			}
			resp.Body.Close()
			statuses <- resp.StatusCode
		}()
	}
	got := map[int]int{}
	for range uploads {
		got[<-statuses]++
	}
	if got[201] != 1 || got[409] != uploads-1 || mediaRows(t, e) != 1 {
		t.Fatalf("answers %v, %d rows", got, mediaRows(t, e))
	}
}

func TestMediaUploadsAreRateLimitedPerShop(t *testing.T) {
	e := flowtest.New(t)
	ownerA := e.Staff(t, e.A, "owner@a.test", auth.RoleOwner)
	ownerB := e.Staff(t, e.B, "owner@b.test", auth.RoleOwner)
	e.Media.Uploads = 2
	app, err := server.New(e.Deps)
	if err != nil {
		t.Fatal(err)
	}
	e.App = app
	// Somebody who is not signed in does not use up the shop's turns.
	for range 4 {
		sendRaw(t, e, e.A, "", http.MethodPost, mediaAdmin, pngSeed(1))
	}
	for i := range 2 {
		if r := upload(t, e, ownerA, pngSeed(byte(i))); r.Status != 201 {
			t.Fatalf("upload %d: %d %s", i, r.Status, r.raw)
		}
	}
	if r := upload(t, e, ownerA, pngSeed(9)); r.Status != 429 || r.ErrCode() != "rate_limited" {
		t.Fatalf("third: %d %s", r.Status, r.raw)
	}
	if r := upload(t, e, ownerB, pngSeed(9)); r.Status != 201 {
		t.Fatalf("shop B: %d %s", r.Status, r.raw)
	}
}

func TestMediaWithoutAStoreSaysSo(t *testing.T) {
	e := flowtest.New(t)
	owner := e.Staff(t, e.A, "owner@a.test", auth.RoleOwner)
	e.Media.Store = nil
	r := e.Call(t, owner, http.MethodGet, mediaAdmin, "", nil)
	if r.Status != 200 || r.Body["enabled"] != false {
		t.Fatalf("list: %d %v", r.Status, r.Body)
	}
	if up := upload(t, e, owner, pngSeed(1)); up.Status != 503 || up.ErrCode() != "upload_off" {
		t.Fatalf("upload: %d %s", up.Status, up.raw)
	}
	if r := sendRaw(t, e, e.A, "", http.MethodGet, "/v1/media/0198f000-0000-7000-8000-000000000000", nil); r.Status != 404 {
		t.Fatalf("read: %d", r.Status)
	}
}

// A picture is page content like the config itself, so a platform user acting as the shop may add one. The rows say
// who did it.
func TestMediaUploadByAPlatformUserActingAsTheShop(t *testing.T) {
	e := flowtest.New(t)
	god := signUp(t, e, "boss@platform.test", auth.PlatformGod)
	token, _ := impersonate(t, e, god, e.A)
	r := sendRaw(t, e, e.A, token, http.MethodPost, mediaAdmin, pngSeed(1))
	if r.Status != 201 {
		t.Fatalf("upload: %d %s", r.Status, r.raw)
	}
	if n := e.Count(t, `SELECT count(*) FROM media_files WHERE uploaded_by = $1 AND tenant_id = $2`, god.id, e.A.ID); n != 1 {
		t.Errorf("uploaded_by does not name the platform user")
	}
	if n := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'media.upload' AND actor_type = 'god_impersonation' AND actor_id = $1`, god.id); n != 1 {
		t.Errorf("the audit row does not name the platform user")
	}
	// Not on another shop's domain.
	if r := sendRaw(t, e, e.B, token, http.MethodPost, mediaAdmin, pngSeed(2)); r.Status != 401 {
		t.Errorf("another shop: %d %s", r.Status, r.raw)
	}
}

func TestMediaFollowsTheShopStatus(t *testing.T) {
	e := flowtest.New(t)
	owner := e.Staff(t, e.A, "owner@a.test", auth.RoleOwner)
	url := upload(t, e, owner, pngSeed(1)).Str("url")
	become := func(status string) {
		if _, err := e.DB.Admin.Exec(context.Background(), `UPDATE tenants SET status = $2::text::tenant_status_t WHERE id = $1`, e.A.ID, status); err != nil {
			t.Fatal(err)
		}
		d := e.Deps
		d.Resolver = &tenancy.Resolver{Store: tenancy.PGStore{Pool: e.DB.App}}
		app, err := server.New(d)
		if err != nil {
			t.Fatal(err)
		}
		e.App = app
	}
	become("lapsed")
	if r := sendRaw(t, e, e.A, "", http.MethodGet, url, nil); r.Status != 200 {
		t.Errorf("lapsed read: %d %s", r.Status, r.raw)
	}
	if r := upload(t, e, owner, pngSeed(2)); r.Status != 403 || r.ErrCode() != "tenant_lapsed" {
		t.Errorf("lapsed upload: %d %s", r.Status, r.raw)
	}
	become("suspended")
	if r := sendRaw(t, e, e.A, "", http.MethodGet, url, nil); r.Status != 403 || r.ErrCode() != "tenant_suspended" {
		t.Errorf("suspended read: %d %s", r.Status, r.raw)
	}
}
