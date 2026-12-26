package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

type Visit struct {
	ID          int64  `json:"id"`
	Socket      string `json:"socket"`
	ClientID    string `json:"client_id"`
	Seq         int64  `json:"seq"`
	WorkspaceID string `json:"workspace_id"`
	ToSessionID string `json:"to_session_id"`
	ToWindowID  string `json:"to_window_id"`
	ToPaneID    string `json:"to_pane_id"`
	FromSession string `json:"from_session_id"`
	FromWindow  string `json:"from_window_id"`
	FromPane    string `json:"from_pane_id"`
	VisitedAt   int64  `json:"visited_at"`
}

func (s *Store) RecordVisit(ctx context.Context, v *Visit) error {
	if v.VisitedAt == 0 {
		v.VisitedAt = time.Now().UnixMilli()
	}
	_, err := s.db.ExecContext(ctx, `
        INSERT INTO visits (socket, client_id, seq, workspace_id, to_session_id, to_window_id, to_pane_id, from_session_id, from_window_id, from_pane_id, visited_at)
        SELECT ?, ?, COALESCE(MAX(seq), 0) + 1, ?, ?, ?, ?, ?, ?, ?, ?
        FROM visits WHERE socket = ? AND client_id = ?`,
		v.Socket, v.ClientID, v.WorkspaceID, v.ToSessionID, v.ToWindowID, v.ToPaneID, v.FromSession, v.FromWindow, v.FromPane, v.VisitedAt,
		v.Socket, v.ClientID)
	return err
}

// RecentVisits returns up to limit most recent non-trivial visits for (socket, clientID), newest first.
func (s *Store) RecentVisits(ctx context.Context, socket, clientID string, limit int) ([]Visit, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, `
        SELECT id, socket, client_id, seq, workspace_id, to_session_id, to_window_id, to_pane_id, from_session_id, from_window_id, from_pane_id, visited_at
        FROM visits WHERE socket = ? AND client_id = ?
        AND (from_session_id != to_session_id OR from_pane_id != to_pane_id)
        ORDER BY seq DESC LIMIT ?`, socket, clientID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Visit{}
	for rows.Next() {
		var v Visit
		if err := rows.Scan(&v.ID, &v.Socket, &v.ClientID, &v.Seq, &v.WorkspaceID, &v.ToSessionID, &v.ToWindowID, &v.ToPaneID, &v.FromSession, &v.FromWindow, &v.FromPane, &v.VisitedAt); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

type Binding struct {
	WorkspaceID string            `json:"workspace_id"`
	Socket      string            `json:"socket"`
	Generation  string            `json:"generation"`
	SessionID   string            `json:"session_id"`
	SessionName string            `json:"session_name"`
	Panes       map[string]string `json:"panes"` // role -> pane ID
	Status      string            `json:"status"`
	UpdatedAt   int64             `json:"updated_at"`
}

func (s *Store) SaveBinding(ctx context.Context, b *Binding) error {
	panes, _ := json.Marshal(b.Panes)
	if b.Panes == nil {
		panes = []byte("{}")
	}
	if b.Status == "" {
		b.Status = "active"
	}
	b.UpdatedAt = time.Now().UnixMilli()
	_, err := s.db.ExecContext(ctx, `
        INSERT INTO bindings (workspace_id, socket, generation, session_id, session_name, panes, status, updated_at)
        VALUES (?, ?, ?, ?, ?, ?, ?, ?)
        ON CONFLICT(workspace_id, socket) DO UPDATE SET
            generation = excluded.generation,
            session_id = excluded.session_id,
            session_name = excluded.session_name,
            panes = excluded.panes,
            status = excluded.status,
            updated_at = excluded.updated_at`,
		b.WorkspaceID, b.Socket, b.Generation, b.SessionID, b.SessionName, string(panes), b.Status, b.UpdatedAt)
	return err
}

func scanBinding(row interface{ Scan(...any) error }) (*Binding, error) {
	b := &Binding{}
	var panes string
	err := row.Scan(&b.WorkspaceID, &b.Socket, &b.Generation, &b.SessionID, &b.SessionName, &panes, &b.Status, &b.UpdatedAt)
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(panes), &b.Panes)
	if b.Panes == nil {
		b.Panes = map[string]string{}
	}
	return b, nil
}

const bindCols = `workspace_id, socket, generation, session_id, session_name, panes, status, updated_at`

func (s *Store) GetBinding(ctx context.Context, workspaceID, socket string) (*Binding, error) {
	b, err := scanBinding(s.db.QueryRowContext(ctx, `SELECT `+bindCols+` FROM bindings WHERE workspace_id = ? AND socket = ?`, workspaceID, socket))
	if err != nil {
		return nil, err
	}
	return b, nil
}

func (s *Store) ListBindings(ctx context.Context, workspaceID string) ([]Binding, error) {
	q := `SELECT ` + bindCols + ` FROM bindings`
	var args []any
	if workspaceID != "" {
		q += ` WHERE workspace_id = ?`
		args = append(args, workspaceID)
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Binding{}
	for rows.Next() {
		b, err := scanBinding(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *b)
	}
	return out, rows.Err()
}

func (s *Store) UpdateBindingPanes(ctx context.Context, wsID, socket string, panes map[string]string) error {
	raw, _ := json.Marshal(panes)
	_, err := s.db.ExecContext(ctx, `UPDATE bindings SET panes = ?, updated_at = ? WHERE workspace_id = ? AND socket = ?`, string(raw), time.Now().UnixMilli(), wsID, socket)
	return err
}

func (s *Store) SetBindingStatus(ctx context.Context, wsID, socket, status string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE bindings SET status = ?, updated_at = ? WHERE workspace_id = ? AND socket = ?`, status, time.Now().UnixMilli(), wsID, socket)
	return err
}

func (s *Store) DeleteBinding(ctx context.Context, wsID, socket string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM bindings WHERE workspace_id = ? AND socket = ?`, wsID, socket)
	return err
}

var ErrNoBinding = sql.ErrNoRows

func isNotFoundErr(err error) bool { return errors.Is(err, sql.ErrNoRows) }
