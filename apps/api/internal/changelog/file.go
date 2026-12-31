package changelog

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/secretbox"
)

// Entry is one change log entry as the archive keeps it: one JSON object per line. ActorRef and RequestID are empty
// when the entry had none.
type Entry struct {
	ID            int64           `json:"id"`
	TenantID      int64           `json:"tenant_id"`
	Table         string          `json:"table"`
	RowKey        string          `json:"row_key"`
	Op            string          `json:"op"`
	RowVersion    int64           `json:"row_version"`
	Data          json.RawMessage `json:"data,omitempty"`
	ActorKind     string          `json:"actor_kind"`
	ActorRef      string          `json:"actor_ref,omitempty"`
	RequestID     string          `json:"request_id,omitempty"`
	TxID          int64           `json:"txid"`
	SchemaVersion int32           `json:"schema_version"`
	CreatedAt     time.Time       `json:"created_at"`
}

// fileMagic starts every archive file. The header line after it says how the rest is sealed; the rest is the
// ciphertext of the zstd compressed JSON lines.
const fileMagic = "GCLA1\n"

type fileHeader struct {
	Version    int    `json:"v"`
	KeyID      string `json:"key_id"`
	WrappedDEK string `json:"wrapped_dek"`
}

// ErrBadFile is returned for bytes that are not an archive file this code can read.
var ErrBadFile = errors.New("changelog: not an archive file")

// fileAAD binds a file to its tenant and object key, so a file copied under another name or tenant does not open.
func fileAAD(tenantUUID, objectKey string) []byte {
	return []byte("changelog-file:" + tenantUUID + ":" + objectKey)
}

// SealFile encodes entries as JSON lines, compresses them and seals them with a fresh data key wrapped by the tenant
// key. The result is the archive file for objectKey.
func SealFile(tenantKey *secretbox.Keyring, tenantUUID, objectKey string, entries []Entry) ([]byte, error) {
	var plain bytes.Buffer
	zw, err := zstd.NewWriter(&plain)
	if err != nil {
		return nil, err
	}
	enc := json.NewEncoder(zw)
	for _, e := range entries {
		if err := enc.Encode(e); err != nil {
			zw.Close()
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	sealed, err := tenantKey.Seal(plain.Bytes(), fileAAD(tenantUUID, objectKey))
	if err != nil {
		return nil, err
	}
	h, err := json.Marshal(fileHeader{Version: 1, KeyID: sealed.KeyID, WrappedDEK: base64.StdEncoding.EncodeToString(sealed.WrappedDEK)})
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, len(fileMagic)+len(h)+1+len(sealed.Ciphertext))
	out = append(out, fileMagic...)
	out = append(out, h...)
	out = append(out, '\n')
	return append(out, sealed.Ciphertext...), nil
}

// OpenFile reverses SealFile. A wrong tenant key, tenant or object key returns secretbox.ErrOpen.
func OpenFile(tenantKey *secretbox.Keyring, tenantUUID, objectKey string, file []byte) ([]Entry, error) {
	rest, ok := bytes.CutPrefix(file, []byte(fileMagic))
	if !ok {
		return nil, ErrBadFile
	}
	line, body, ok := bytes.Cut(rest, []byte("\n"))
	if !ok {
		return nil, ErrBadFile
	}
	var h fileHeader
	if err := json.Unmarshal(line, &h); err != nil || h.Version != 1 {
		return nil, ErrBadFile
	}
	dek, err := base64.StdEncoding.DecodeString(h.WrappedDEK)
	if err != nil {
		return nil, ErrBadFile
	}
	plain, err := tenantKey.Open(secretbox.Sealed{KeyID: h.KeyID, WrappedDEK: dek, Ciphertext: body}, fileAAD(tenantUUID, objectKey))
	if err != nil {
		return nil, err
	}
	zr, err := zstd.NewReader(bytes.NewReader(plain))
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	var out []Entry
	sc := bufio.NewScanner(zr)
	sc.Buffer(make([]byte, 64*1024), 64*1024*1024)
	for sc.Scan() {
		var e Entry
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			return nil, fmt.Errorf("changelog: archive line %d: %w", len(out)+1, err)
		}
		out = append(out, e)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("changelog: read archive file: %w", err)
	}
	return out, nil
}
