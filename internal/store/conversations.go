package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type Conversation struct {
	WorkspaceID    string `json:"workspace_id"`
	Socket         string `json:"socket"`
	Provider       string `json:"provider"`
	Role           string `json:"role"`
	ConversationID string `json:"conversation_id"`
	Status         string `json:"status"`
	EventAt        int64  `json:"event_at"`
	Generation     string `json:"generation"`
	PaneID         string `json:"pane_id"`
	EventSeq       int64  `json:"event_seq"`
	LastDedup      string `json:"-"`
	LastEvent      string `json:"last_event,omitempty"`
	UpdatedAt      int64  `json:"updated_at"`
}

type EventWriteOutcome struct {
	Outcome      string        `json:"outcome"` // created, updated, deduped, stale_ignored, ambiguous_unknown
	Conversation *Conversation `json:"conversation"`
}

const convCols = `workspace_id, socket, provider, role, conversation_id, status, event_at, generation, pane_id, event_seq, last_dedup, last_event, updated_at`

func scanConv(row interface{ Scan(...any) error }) (*Conversation, error) {
	c := &Conversation{}
	err := row.Scan(&c.WorkspaceID, &c.Socket, &c.Provider, &c.Role, &c.ConversationID, &c.Status, &c.EventAt, &c.Generation, &c.PaneID, &c.EventSeq, &c.LastDedup, &c.LastEvent, &c.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return c, nil
}

func (s *Store) GetConversation(ctx context.Context, wsID, socket, provider, role string) (*Conversation, error) {
	c, err := scanConv(s.db.QueryRowContext(ctx, `SELECT `+convCols+` FROM conversations WHERE workspace_id=? AND socket=? AND provider=? AND role=?`, wsID, socket, provider, role))
	if err != nil {
		return nil, err
	}
	return c, nil
}

func (s *Store) ListConversations(ctx context.Context, wsID, socket string) ([]Conversation, error) {
	q := `SELECT ` + convCols + ` FROM conversations WHERE 1=1`
	var args []any
	if wsID != "" {
		q += ` AND workspace_id=?`
		args = append(args, wsID)
	}
	if socket != "" {
		q += ` AND socket=?`
		args = append(args, socket)
	}
	q += ` ORDER BY event_at DESC, workspace_id, role`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Conversation{}
	for rows.Next() {
		c, err := scanConv(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

// RecordConversationEvent writes one main-agent event in a single IMMEDIATE transaction.
// Empty ev.ConversationID keeps the previously stored conversation ID.
func (s *Store) RecordConversationEvent(ctx context.Context, ev *Conversation, dedupKey string) (*EventWriteOutcome, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var cur *Conversation
	existing, scanErr := scanConv(tx.QueryRowContext(ctx, `SELECT `+convCols+` FROM conversations WHERE workspace_id=? AND socket=? AND provider=? AND role=?`, ev.WorkspaceID, ev.Socket, ev.Provider, ev.Role))
	outcome := "created"
	if scanErr == nil {
		cur = existing
		if cur.LastDedup != "" && cur.LastDedup == dedupKey {
			return &EventWriteOutcome{Outcome: "deduped", Conversation: cur}, nil
		}
		if ev.EventAt < cur.EventAt {
			return &EventWriteOutcome{Outcome: "stale_ignored", Conversation: cur}, nil
		}
		if ev.EventAt == cur.EventAt && ev.LastEvent != cur.LastEvent {
			ev.Status = "unknown"
			outcome = "ambiguous_unknown"
		} else {
			outcome = "updated"
		}
		if ev.ConversationID == "" {
			ev.ConversationID = cur.ConversationID
		}
		ev.EventSeq = cur.EventSeq + 1
	} else if !errors.Is(scanErr, sql.ErrNoRows) {
		return nil, scanErr
	}
	if ev.EventSeq == 0 {
		ev.EventSeq = 1
	}
	now := time.Now().UnixMilli()
	if ev.EventAt == 0 {
		ev.EventAt = now
	}
	if ev.Status == "" {
		ev.Status = "unknown"
	}
	ev.UpdatedAt = now
	ev.LastDedup = dedupKey

	_, err = tx.ExecContext(ctx, `
        INSERT INTO conversations (`+convCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)
        ON CONFLICT(workspace_id, socket, provider, role) DO UPDATE SET
            conversation_id = excluded.conversation_id,
            status = excluded.status,
            event_at = excluded.event_at,
            generation = excluded.generation,
            pane_id = excluded.pane_id,
            event_seq = excluded.event_seq,
            last_dedup = excluded.last_dedup,
            last_event = excluded.last_event,
            updated_at = excluded.updated_at`,
		ev.WorkspaceID, ev.Socket, ev.Provider, ev.Role, ev.ConversationID, ev.Status, ev.EventAt, ev.Generation, ev.PaneID, ev.EventSeq, ev.LastDedup, ev.LastEvent, ev.UpdatedAt)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	got, err := s.GetConversation(ctx, ev.WorkspaceID, ev.Socket, ev.Provider, ev.Role)
	if err != nil {
		return nil, err
	}
	return &EventWriteOutcome{Outcome: outcome, Conversation: got}, nil
}
