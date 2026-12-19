package moeapi

import (
	"context"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
)

// CloneData snapshots KV and Files (including versions, IDs and both scopes)
// into a new, unpublished store. The store has a single SQLite connection:
// holding it keeps file deletions from committing while blobs are copied.
func (f *Files) CloneData(ctx context.Context, source, dest string) error {
	if !appIDPattern.MatchString(dest) {
		return errors.New("invalid destination")
	}
	db, err := f.stores.DB(source)
	if err != nil {
		return err
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	dir := f.stores.Dir(dest)
	if err = os.Mkdir(dir, 0700); err != nil {
		return err
	}
	done := false
	defer func() {
		if !done {
			os.RemoveAll(dir)
		}
	}()
	if _, err = conn.ExecContext(ctx, `VACUUM INTO ?`, filepath.Join(dir, "moe.sqlite")); err != nil {
		return err
	}
	rows, err := conn.QueryContext(ctx, `SELECT DISTINCT sha256 FROM files`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var sum string
		if err = rows.Scan(&sum); err != nil {
			return err
		}
		if _, err = hex.DecodeString(sum); len(sum) != 64 || err != nil {
			return errors.New("invalid file digest")
		}
		if err = copyBlob(f.blobPath(source, sum), f.blobPath(dest, sum)); err != nil {
			return err
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	done = true
	return nil
}
func copyBlob(from, to string) error {
	if err := os.MkdirAll(filepath.Dir(to), 0700); err != nil {
		return err
	}
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}
