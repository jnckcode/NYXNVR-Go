/*
 * @file db.go
 * @description Koneksi SQLite WAL (pure-Go modernc.org/sqlite), inisialisasi skema, dan seed default settings.
 * @functions Open, DB.Close
 * @dependencies context, database/sql, fmt, os, path/filepath, modernc.org/sqlite, internal/db/schema.go
 */

package db

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

// DB wraps *sql.DB with NYX NVR SQLite WAL defaults.
type DB struct {
	SQL *sql.DB
}

// Open initializes the SQLite database file, applies WAL pragmas, creates tables/indexes, and seeds defaults.
func Open(path string) (*DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("create db directory: %w", err)
	}

	// busy_timeout prevents transient SQLITE_BUSY errors during concurrent reads/writes.
	dsn := path + "?_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)"
	sqlDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}

	// Single writer pool avoids lock contention on low-spec STB storage while keeping WAL reads fast.
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)

	if err := sqlDB.Ping(); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("ping sqlite: %w", err)
	}

	if _, err := sqlDB.Exec(SchemaSQL); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("init schema: %w", err)
	}

	db := &DB{SQL: sqlDB}
	if err := db.seedDefaults(context.Background()); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("seed defaults: %w", err)
	}

	return db, nil
}

func (d *DB) seedDefaults(ctx context.Context) error {
	tx, err := d.SQL.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.PrepareContext(ctx, `INSERT OR IGNORE INTO settings (key, value) VALUES (?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for k, v := range DefaultSettings {
		if _, err := stmt.ExecContext(ctx, k, v); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Close closes the underlying database connection cleanly.
func (d *DB) Close() error {
	if d == nil || d.SQL == nil {
		return nil
	}
	return d.SQL.Close()
}

