// Package backup protects and returns tenant data (issue #30). It has two halves that share one encrypted store:
//
//   - Backups: the worker dumps the whole database on a schedule (hourly, monthly, yearly), seals each dump and puts
//     it in the backup store, and checks that a stored dump can be read back and restored (Service.VerifyLatest).
//   - Tenant exports: a nightly job and an on demand request write one zip of JSON files per tenant, with KYC data
//     masked and no secrets, sealed and put in the same store. A signed link that expires lets the owner download it.
//
// Every object is sealed with secretbox before it leaves the process, so the store only ever holds ciphertext and
// can be any plain file or object store (Store is the archive.Store interface). The backup master keys are their
// own set (BACKUP_MASTER_KEYS), apart from the credential and change log keys.
package backup

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/secretbox"
)

// blobMagic starts every sealed object. The header line after it names the master key and carries the wrapped data
// key; the rest is the ciphertext.
const blobMagic = "GBKP1\n"

type blobHeader struct {
	Version    int    `json:"v"`
	KeyID      string `json:"key_id"`
	WrappedDEK string `json:"wrapped_dek"`
}

// ErrBadBlob is returned for bytes that are not a sealed object of this package.
var ErrBadBlob = errors.New("backup: not a sealed backup object")

// SealBlob seals plain under a fresh data key wrapped by the active master key. aad binds the object to its owner
// and its key in the store (see ObjectAAD), so an object copied to another name or tenant does not open.
func SealBlob(keys *secretbox.Keyring, aad, plain []byte) ([]byte, error) {
	sealed, err := keys.Seal(plain, aad)
	if err != nil {
		return nil, err
	}
	h, err := json.Marshal(blobHeader{Version: 1, KeyID: sealed.KeyID, WrappedDEK: base64.StdEncoding.EncodeToString(sealed.WrappedDEK)})
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, len(blobMagic)+len(h)+1+len(sealed.Ciphertext))
	out = append(out, blobMagic...)
	out = append(out, h...)
	out = append(out, '\n')
	return append(out, sealed.Ciphertext...), nil
}

// OpenBlob reverses SealBlob. A wrong key, wrong aad or damaged bytes return secretbox.ErrOpen.
func OpenBlob(keys *secretbox.Keyring, aad, blob []byte) ([]byte, error) {
	rest, ok := bytes.CutPrefix(blob, []byte(blobMagic))
	if !ok {
		return nil, ErrBadBlob
	}
	line, body, ok := bytes.Cut(rest, []byte("\n"))
	if !ok {
		return nil, ErrBadBlob
	}
	var h blobHeader
	if err := json.Unmarshal(line, &h); err != nil || h.Version != 1 {
		return nil, ErrBadBlob
	}
	dek, err := base64.StdEncoding.DecodeString(h.WrappedDEK)
	if err != nil {
		return nil, ErrBadBlob
	}
	return keys.Open(secretbox.Sealed{KeyID: h.KeyID, WrappedDEK: dek, Ciphertext: body}, aad)
}

// ObjectAAD is the additional data of an object: its kind ("backup" or "export"), its owner (the tenant uuid, or
// "platform" for a whole database backup) and its key in the store.
func ObjectAAD(kind, owner, objectKey string) []byte {
	return []byte("backup:" + kind + ":" + owner + ":" + objectKey)
}

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
