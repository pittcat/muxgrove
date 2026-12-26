package store

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schemaSQL string

type Store struct {
	db   *sql.DB
	path string
	mu   sync.Mutex
}

func Open(ctx context.Context, path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	dsn := fmt.Sprintf("file:%s?_txlock=immediate&_pragma=busy_timeout(10000)", path)
	var db *sql.DB
	var err error
	for attempt := 0; attempt < 20; attempt++ {
		db, err = sql.Open("sqlite", dsn)
		if err != nil {
			return nil, err
		}
		db.SetMaxOpenConns(1)
		if _, err = db.ExecContext(ctx, `PRAGMA busy_timeout=10000`); err != nil {
			db.Close()
			time.Sleep(time.Duration(25+attempt*25) * time.Millisecond)
			continue
		}
		if _, err = db.ExecContext(ctx, `PRAGMA journal_mode=WAL`); err != nil {
			db.Close()
			if isBusyErr(err) {
				time.Sleep(time.Duration(25+attempt*25) * time.Millisecond)
				continue
			}
			return nil, err
		}
		_, err = db.ExecContext(ctx, `PRAGMA foreign_keys=ON; PRAGMA synchronous=NORMAL;`)
		if err == nil {
			break
		}
		db.Close()
		if isBusyErr(err) {
			time.Sleep(time.Duration(25+attempt*25) * time.Millisecond)
			continue
		}
		return nil, err
	}
	if err != nil {
		return nil, err
	}
	s := &Store{db: db, path: path}
	for attempt := 0; attempt < 20; attempt++ {
		err = s.migrate(ctx)
		if err == nil {
			return s, nil
		}
		if !isBusyErr(err) {
			db.Close()
			return nil, err
		}
		time.Sleep(time.Duration(25+attempt*25) * time.Millisecond)
	}
	db.Close()
	return nil, err
}

func isBusyErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "locked") || strings.Contains(msg, "busy")
}

func (s *Store) migrate(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, schemaSQL); err != nil {
		return err
	}
	for _, alter := range []string{
		`ALTER TABLE workspaces ADD COLUMN provisioned INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE conversations ADD COLUMN last_dedup TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE conversations ADD COLUMN last_event TEXT NOT NULL DEFAULT ''`,
	} {
		if _, err := tx.ExecContext(ctx, alter); err != nil {
			if !strings.Contains(err.Error(), "duplicate column name") {
				return err
			}
		}
	}
	return tx.Commit()
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) DB() *sql.DB { return s.db }

func nowMilli() int64 { return time.Now().UnixMilli() }
