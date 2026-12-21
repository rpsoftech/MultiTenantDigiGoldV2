package changelog_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/changelog"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/secretbox"
)

func sampleEntries() []changelog.Entry {
	at := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	return []changelog.Entry{
		{ID: 1, TenantID: 7, Table: "customers", RowKey: "c-1", Op: "insert", RowVersion: 1,
			Data: json.RawMessage(`{"phone":"9876500001"}`), ActorKind: "staff", ActorRef: "s-1", RequestID: "r-1",
			TxID: 100, SchemaVersion: 1, CreatedAt: at},
		{ID: 2, TenantID: 7, Table: "customers", RowKey: "c-1", Op: "delete", RowVersion: 2, ActorKind: "unknown",
			TxID: 101, SchemaVersion: 1, CreatedAt: at.Add(time.Second)},
	}
}

// A sealed file opens to the same entries, and to nothing under another key, tenant or name, or after any change.
// These run without a database.
func TestArchiveFileRoundTripAndTamper(t *testing.T) {
	key, other := masterKeys(t, 1), masterKeys(t, 2)
	const tenant, name = "0b6f1c9e-1d2a-4f3b-9c8d-7e6f5a4b3c2d", "changelog/0b6f1c9e-1d2a-4f3b-9c8d-7e6f5a4b3c2d/2026/12/a.enc"
	in := sampleEntries()
	file, err := changelog.SealFile(key, tenant, name, in)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(file, []byte("9876500001")) {
		t.Fatal("the phone number is readable in the sealed file")
	}
	out, err := changelog.OpenFile(key, tenant, name, file)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(in)
	b, _ := json.Marshal(out)
	if !bytes.Equal(a, b) {
		t.Fatalf("round trip changed the entries:\n%s\n%s", a, b)
	}
	for what, open := range map[string]func() error{
		"another key":    func() error { _, err := changelog.OpenFile(other, tenant, name, file); return err },
		"another tenant": func() error { _, err := changelog.OpenFile(key, "platform", name, file); return err },
		"another name":   func() error { _, err := changelog.OpenFile(key, tenant, name+"x", file); return err },
	} {
		if err := open(); !errors.Is(err, secretbox.ErrOpen) {
			t.Errorf("opened with %s: %v", what, err)
		}
	}
	// Flip one bit at a time in the header and the body: no change opens.
	for _, i := range []int{len("GCLA1\n") + 3, len(file) / 2, len(file) - 1} {
		bad := bytes.Clone(file)
		bad[i] ^= 1
		if got, err := changelog.OpenFile(key, tenant, name, bad); err == nil {
			t.Errorf("a file changed at byte %d opened to %d entries", i, len(got))
		}
	}
	for _, junk := range [][]byte{nil, []byte("GCLA1\n"), []byte("GCLA1\n{}\nxx"), []byte("GCLA2\n{}\n")} {
		if _, err := changelog.OpenFile(key, tenant, name, junk); err == nil {
			t.Errorf("%q opened", junk)
		}
	}
	// Two seals of the same entries differ, because every file gets its own data key.
	again, _ := changelog.SealFile(key, tenant, name, in)
	if bytes.Equal(again, file) {
		t.Fatal("two files share a data key")
	}
}
