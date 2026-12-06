package plugins

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"fmt"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"time"
)

const keyID = "kek-v1"

type Vault struct{ kek []byte }
type envelope struct{ Wrapped, WrapNonce, Nonce, Ciphertext []byte }
type SecretMeta struct {
	Name    string     `json:"secret_name"`
	Version int64      `json:"row_version"`
	Rotated time.Time  `json:"rotated_at"`
	Revoked *time.Time `json:"revoked_at"`
}

func gcm(key []byte) (cipher.AEAD, error) {
	if len(key) != 32 {
		return nil, ErrInvalid
	}
	b, e := aes.NewCipher(key)
	if e != nil {
		return nil, e
	}
	return cipher.NewGCM(b)
}
func random(n int) []byte { b := make([]byte, n); rand.Read(b); return b }
func aad(id uuid.UUID, name string, version int64) []byte {
	return fmt.Appendf(nil, "%s|%s|%d|%s", id, name, version, keyID)
}
func (v Vault) seal(plain, aad []byte) (box envelope, err error) {
	if len(plain) > 65536-16 {
		return box, ErrInvalid
	}
	wrap, e := gcm(v.kek)
	if e != nil {
		return box, e
	}
	dek := random(32)
	defer clear(dek)
	data, e := gcm(dek)
	if e != nil {
		return box, e
	}
	box.WrapNonce = random(12)
	box.Nonce = random(12)
	box.Wrapped = wrap.Seal(nil, box.WrapNonce, dek, aad)
	box.Ciphertext = data.Seal(nil, box.Nonce, plain, aad)
	return box, nil
}
func (v Vault) open(box envelope, aad []byte) ([]byte, error) {
	wrap, e := gcm(v.kek)
	if e != nil {
		return nil, e
	}
	if len(box.WrapNonce) != 12 || len(box.Nonce) != 12 || len(box.Wrapped) != 48 {
		return nil, ErrInvalid
	}
	dek, e := wrap.Open(nil, box.WrapNonce, box.Wrapped, aad)
	if e != nil {
		return nil, e
	}
	defer clear(dek)
	data, e := gcm(dek)
	if e != nil {
		return nil, e
	}
	return data.Open(nil, box.Nonce, box.Ciphertext, aad)
}

// refreshCookie deliberately does not bump the configuration credential epoch:
// it refreshes an active jar, not the administrator's authorization. The row CAS
// ensures a stale invocation cannot overwrite a concurrent update or revocation.
func (v Vault) refreshCookie(ctx context.Context, tx pgx.Tx, id uuid.UUID, name string, version int64, jar *cookieState) error {
	plain, e := jar.encoded()
	if e != nil {
		return e
	}
	defer clear(plain)
	b, e := v.seal(plain, aad(id, name, version+1))
	if e != nil {
		return e
	}
	tag, e := tx.Exec(ctx, `update qi.plugin_secrets set row_version=row_version+1,rotated_at=now(),key_id=$4,wrapped_dek=$5,wrap_nonce=$6,nonce=$7,ciphertext=$8 where config_id=$1 and secret_name=$2 and row_version=$3 and revoked_at is null`, id, name, version, keyID, b.Wrapped, b.WrapNonce, b.Nonce, b.Ciphertext)
	if e == nil && tag.RowsAffected() != 1 {
		return ErrConflict
	}
	return e
}

// The caller holds the parent config row lock while rotating, serializing concurrent inserts.
func (v Vault) PutSecret(ctx context.Context, tx pgx.Tx, id uuid.UUID, name, value string) error {
	if !length(name, 1, 200) {
		return ErrInvalid
	}
	var ver int64
	if e := tx.QueryRow(ctx, `select coalesce((select row_version from qi.plugin_secrets where config_id=$1 and secret_name=$2),0)+1`, id, name).Scan(&ver); e != nil {
		return e
	}
	b, e := v.seal([]byte(value), aad(id, name, ver))
	if e != nil {
		return e
	}
	_, e = tx.Exec(ctx, `insert into qi.plugin_secrets(config_id,secret_name,row_version,key_id,wrapped_dek,wrap_nonce,nonce,ciphertext) values($1,$2,$3,$4,$5,$6,$7,$8) on conflict(config_id,secret_name) do update set row_version=excluded.row_version,key_id=excluded.key_id,wrapped_dek=excluded.wrapped_dek,wrap_nonce=excluded.wrap_nonce,nonce=excluded.nonce,ciphertext=excluded.ciphertext,revoked_at=null,rotated_at=now()`, id, name, ver, keyID, b.Wrapped, b.WrapNonce, b.Nonce, b.Ciphertext)
	return e
}

// ListSecretMeta and RevokeSecret operate within an authorized user transaction.
func (v Vault) ListSecretMeta(ctx context.Context, tx pgx.Tx, id uuid.UUID) ([]SecretMeta, error) {
	rows, e := tx.Query(ctx, `select secret_name,row_version,rotated_at,revoked_at from qi.plugin_secrets where config_id=$1 order by secret_name`, id)
	if e != nil {
		return nil, e
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[SecretMeta])
}
func (v Vault) RevokeSecret(ctx context.Context, tx pgx.Tx, id uuid.UUID, name string) error {
	var ver int64
	if e := tx.QueryRow(ctx, `select row_version+1 from qi.plugin_secrets where config_id=$1 and secret_name=$2 and revoked_at is null for update`, id, name).Scan(&ver); e != nil {
		return e
	}
	box, e := v.seal(nil, aad(id, name, ver))
	if e != nil {
		return e
	}
	_, e = tx.Exec(ctx, `update qi.plugin_secrets set revoked_at=now(),row_version=$3,key_id=$4,wrapped_dek=$5,wrap_nonce=$6,nonce=$7,ciphertext=$8 where config_id=$1 and secret_name=$2`, id, name, ver, keyID, box.Wrapped, box.WrapNonce, box.Nonce, box.Ciphertext)
	return e
}
func (v Vault) decryptSecret(ctx context.Context, tx pgx.Tx, id uuid.UUID, name string) ([]byte, int64, error) {
	var b envelope
	var ver int64
	e := tx.QueryRow(ctx, `select row_version,wrapped_dek,wrap_nonce,nonce,ciphertext from qi.plugin_secrets where config_id=$1 and secret_name=$2 and revoked_at is null and key_id=$3`, id, name, keyID).Scan(&ver, &b.Wrapped, &b.WrapNonce, &b.Nonce, &b.Ciphertext)
	if e != nil {
		return nil, 0, e
	}
	plain, e := v.open(b, aad(id, name, ver))
	return plain, ver, e
}
