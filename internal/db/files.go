package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// The contents of files attached to a product's records (Benefit keeps them
// in BSTORAGE.dbo.ATCH_FILE), read one chunk at a time by fixed,
// parameterised statements on the table the configuration screen granted:
// no SQL from the relay runs here. They read as a query does (readTx: READ
// UNCOMMITTED, a lock timeout, rolled back) on one core (MAXDOP 1), so a
// file being written never holds them up, nor they the writer.

// ErrNoFileStore: the connection's selection has no file table granted.
var ErrNoFileStore = errors.New("no file store was granted on this connection: tick the attachments module on the configuration screen")

// ErrFileNotFound: no file has this key.
var ErrFileNotFound = errors.New("no file with this key")

// MaxKeyLength bounds a file's key (a GUID is 36 characters).
const MaxKeyLength = 128

// FileSource reads attached files' contents.
type FileSource interface {
	FileSize(ctx context.Context, key string) (int64, error)
	FileChunk(ctx context.Context, key string, offset int64, n int) ([]byte, error)
}

func (m *MSSQL) fileTable() (table, keyCol, dataCol string, err error) {
	if m.selection == nil || m.selection.Files == nil {
		return "", "", "", ErrNoFileStore
	}
	f := m.selection.Files
	table = quoteName(f.Schema) + "." + quoteName(f.Table)
	if f.Database != "" {
		table = quoteName(f.Database) + "." + table
	}
	return table, quoteName(f.KeyColumn), quoteName(f.DataColumn), nil
}

func checkKey(key string) error {
	if key == "" || len(key) > MaxKeyLength {
		return fmt.Errorf("a file key is 1 to %d characters", MaxKeyLength)
	}
	return nil
}

// FileSize is the size in bytes of the file with this key.
func (m *MSSQL) FileSize(ctx context.Context, key string) (int64, error) {
	if err := checkKey(key); err != nil {
		return 0, err
	}
	table, k, data, err := m.fileTable()
	if err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(ctx, QueryTimeout)
	defer cancel()
	tx, done, err := readTx(ctx, m.pool())
	if err != nil {
		return 0, err
	}
	defer done()
	var n sql.NullInt64
	err = tx.QueryRowContext(ctx, fmt.Sprintf("SELECT DATALENGTH(%s) FROM %s WHERE %s = @k OPTION (MAXDOP 1)", data, table, k),
		sql.Named("k", key)).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrFileNotFound
	}
	if err != nil {
		return 0, err
	}
	if !n.Valid {
		return 0, ErrFileNotFound
	}
	return n.Int64, nil
}

// FileChunk reads n bytes of the file from offset (0-based).
func (m *MSSQL) FileChunk(ctx context.Context, key string, offset int64, n int) ([]byte, error) {
	if err := checkKey(key); err != nil {
		return nil, err
	}
	table, k, data, err := m.fileTable()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, QueryTimeout)
	defer cancel()
	tx, done, err := readTx(ctx, m.pool())
	if err != nil {
		return nil, err
	}
	defer done()
	var b []byte
	err = tx.QueryRowContext(ctx, fmt.Sprintf("SELECT SUBSTRING(%s, @o, @n) FROM %s WHERE %s = @k OPTION (MAXDOP 1)", data, table, k),
		sql.Named("o", offset+1), sql.Named("n", n), sql.Named("k", key)).Scan(&b)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrFileNotFound
	}
	return b, err
}
