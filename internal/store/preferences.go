package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

func (s *Store) GetPreference(ctx context.Context, key string) (string, bool, error) {
	var val string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM preferences WHERE key = ?`, key).Scan(&val)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return val, true, nil
}

func (s *Store) SetPreference(ctx context.Context, key, value string) error {
	_, err := s.db.ExecContext(ctx, `
        INSERT INTO preferences (key, value) VALUES (?, ?)
        ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

func (s *Store) DeletePreference(ctx context.Context, key string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM preferences WHERE key = ?`, key)
	return err
}

func (s *Store) SetWorkspaceProvisioned(ctx context.Context, wsID string, done bool) error {
	_, err := s.db.ExecContext(ctx, `UPDATE workspaces SET provisioned = ? WHERE workspace_id = ?`, b2i(done), wsID)
	return err
}

func (s *Store) SetWorkspaceTemplate(ctx context.Context, wsID, tmpl string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE workspaces SET template = ? WHERE workspace_id = ?`, tmpl, wsID)
	return err
}

var _ = time.Now

func (s *Store) DeleteWorkspace(ctx context.Context, wsID string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM bindings WHERE workspace_id = ?`, wsID); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM workspaces WHERE workspace_id = ?`, wsID)
	return err
}
