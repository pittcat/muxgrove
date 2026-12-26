package store

import (
	"context"
	"encoding/json"
	"time"
)

type Operation struct {
	OperationID   string         `json:"operation_id"`
	ProjectID     string         `json:"project_id"`
	WorkspaceID   string         `json:"workspace_id"`
	TargetBranch  string         `json:"target_branch"`
	Phase         string         `json:"phase"`
	Status        string         `json:"status"`
	Dispatched    bool           `json:"dispatched"`
	DeliveryState string         `json:"delivery_state"`
	ErrorCode     string         `json:"error_code,omitempty"`
	ErrorMessage  string         `json:"error_message,omitempty"`
	Payload       map[string]any `json:"payload,omitempty"`
	CreatedAt     int64          `json:"created_at"`
	UpdatedAt     int64          `json:"updated_at"`
}

func (s *Store) SaveOperation(ctx context.Context, op *Operation) error {
	raw, _ := json.Marshal(op.Payload)
	if op.Payload == nil {
		raw = []byte("{}")
	}
	now := time.Now().UnixMilli()
	if op.CreatedAt == 0 {
		op.CreatedAt = now
	}
	op.UpdatedAt = now
	if op.DeliveryState == "" {
		op.DeliveryState = "not_sent"
	}
	_, err := s.db.ExecContext(ctx, `
        INSERT INTO operations (operation_id, project_id, workspace_id, target_branch, phase, status, dispatched, delivery_state, error_code, error_message, payload, created_at, updated_at)
        VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
        ON CONFLICT(operation_id) DO UPDATE SET
            workspace_id = excluded.workspace_id,
            phase = excluded.phase,
            status = excluded.status,
            dispatched = excluded.dispatched,
            delivery_state = excluded.delivery_state,
            error_code = excluded.error_code,
            error_message = excluded.error_message,
            payload = excluded.payload,
            updated_at = excluded.updated_at`,
		op.OperationID, op.ProjectID, op.WorkspaceID, op.TargetBranch, op.Phase, op.Status, b2i(op.Dispatched), op.DeliveryState, op.ErrorCode, op.ErrorMessage, string(raw), op.CreatedAt, op.UpdatedAt)
	return err
}

func (s *Store) GetOperation(ctx context.Context, id string) (*Operation, error) {
	op := &Operation{}
	var raw string
	var disp int
	err := s.db.QueryRowContext(ctx, `
        SELECT operation_id, project_id, workspace_id, target_branch, phase, status, dispatched, delivery_state, error_code, error_message, payload, created_at, updated_at
        FROM operations WHERE operation_id = ?`, id).Scan(
		&op.OperationID, &op.ProjectID, &op.WorkspaceID, &op.TargetBranch, &op.Phase, &op.Status, &disp, &op.DeliveryState, &op.ErrorCode, &op.ErrorMessage, &raw, &op.CreatedAt, &op.UpdatedAt)
	if err != nil {
		return nil, err
	}
	op.Dispatched = disp != 0
	_ = json.Unmarshal([]byte(raw), &op.Payload)
	return op, nil
}

func (s *Store) FindOperationByBranch(ctx context.Context, projectID, branch string) (*Operation, error) {
	var id string
	err := s.db.QueryRowContext(ctx, `
        SELECT operation_id FROM operations WHERE project_id = ? AND target_branch = ? ORDER BY updated_at DESC LIMIT 1`, projectID, branch).Scan(&id)
	if err != nil {
		return nil, err
	}
	return s.GetOperation(ctx, id)
}
