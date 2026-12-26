package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
)

type Project struct {
	ProjectID       string `json:"project_id"`
	CommonDir       string `json:"common_dir"`
	Name            string `json:"name"`
	Alias           string `json:"alias,omitempty"`
	Group           string `json:"group,omitempty"`
	RootDir         string `json:"root_dir"`
	DefaultTemplate string `json:"default_template,omitempty"`
	TrustedDigest   string `json:"-"`
	CreatedAt       int64  `json:"created_at"`
	UpdatedAt       int64  `json:"updated_at"`
}

type Workspace struct {
	WorkspaceID  string `json:"workspace_id"`
	ProjectID    string `json:"project_id"`
	Path         string `json:"path"`
	GitDir       string `json:"git_dir"`
	Branch       string `json:"branch"`
	Head         string `json:"head"`
	Detached     bool   `json:"detached"`
	Bare         bool   `json:"bare"`
	Locked       bool   `json:"locked"`
	Prunable     bool   `json:"prunable"`
	IsMain       bool   `json:"is_main"`
	Pinned       bool   `json:"pinned"`
	Archived     bool   `json:"archived"`
	Provisioned  bool   `json:"provisioned"`
	Template     string `json:"template,omitempty"`
	LastSeenAt   int64  `json:"last_seen_at"`
	LastOpenedAt int64  `json:"last_opened_at"`
	StatusNote   string `json:"status_note,omitempty"`
	ProjectName  string `json:"project_name,omitempty"`
	ProjectAlias string `json:"project_alias,omitempty"`
	Group        string `json:"group,omitempty"`
}

type WorkspaceFilter struct {
	ProjectID       string
	IncludeArchived bool
	OnlyArchived    bool
	PinnedOnly      bool
}

func (s *Store) UpsertProject(ctx context.Context, commonDir, name, rootDir string) (string, error) {
	if commonDir == "" {
		return "", errors.New("commonDir is required")
	}
	now := nowMilli()
	id := uuid.NewString()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `
        INSERT INTO projects (project_id, common_dir, name, root_dir, created_at, updated_at)
        VALUES (?, ?, ?, ?, ?, ?)
        ON CONFLICT(common_dir) DO UPDATE SET
            root_dir = CASE WHEN excluded.root_dir != '' THEN excluded.root_dir ELSE projects.root_dir END,
            updated_at = excluded.updated_at`,
		id, commonDir, name, rootDir, now, now); err != nil {
		return "", err
	}
	var existing string
	if err := tx.QueryRowContext(ctx, `SELECT project_id FROM projects WHERE common_dir = ?`, commonDir).Scan(&existing); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return existing, nil
}

func (s *Store) GetProject(ctx context.Context, id string) (*Project, error) {
	p := &Project{}
	err := s.db.QueryRowContext(ctx, `
        SELECT project_id, common_dir, name, alias, grp, root_dir, default_template, trusted_digest, created_at, updated_at
        FROM projects WHERE project_id = ?`, id).Scan(
		&p.ProjectID, &p.CommonDir, &p.Name, &p.Alias, &p.Group, &p.RootDir, &p.DefaultTemplate, &p.TrustedDigest, &p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return p, nil
}

func (s *Store) FindProject(ctx context.Context, ref string) (*Project, error) {
	if ref == "" || ref == "current" {
		return nil, errors.New("empty project reference")
	}
	if p, err := s.GetProject(ctx, ref); err == nil {
		return p, nil
	}
	rows, err := s.db.QueryContext(ctx, `
        SELECT project_id, common_dir, name, alias, grp, root_dir, default_template, trusted_digest, created_at, updated_at
        FROM projects WHERE alias = ? OR name = ? OR root_dir = ? ORDER BY project_id`, ref, ref, ref)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var matches []*Project
	for rows.Next() {
		p := &Project{}
		if err := rows.Scan(&p.ProjectID, &p.CommonDir, &p.Name, &p.Alias, &p.Group, &p.RootDir, &p.DefaultTemplate, &p.TrustedDigest, &p.CreatedAt, &p.UpdatedAt); err != nil {
			return nil, err
		}
		matches = append(matches, p)
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) > 1 {
		return nil, fmt.Errorf("project reference %q is ambiguous (%d matches)", ref, len(matches))
	}
	return nil, sql.ErrNoRows
}

func (s *Store) ListProjects(ctx context.Context) ([]Project, error) {
	rows, err := s.db.QueryContext(ctx, `
        SELECT project_id, common_dir, name, alias, grp, root_dir, default_template, trusted_digest, created_at, updated_at
        FROM projects ORDER BY COALESCE(NULLIF(alias,''), name), project_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Project
	for rows.Next() {
		var p Project
		if err := rows.Scan(&p.ProjectID, &p.CommonDir, &p.Name, &p.Alias, &p.Group, &p.RootDir, &p.DefaultTemplate, &p.TrustedDigest, &p.CreatedAt, &p.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) UpdateProjectMeta(ctx context.Context, projectID string, alias, group, defaultTemplate *string, trustedDigest *string) error {
	res, err := s.db.ExecContext(ctx, `
        UPDATE projects SET
            alias = COALESCE(?, alias),
            grp = COALESCE(?, grp),
            default_template = COALESCE(?, default_template),
            trusted_digest = COALESCE(?, trusted_digest),
            updated_at = ?
        WHERE project_id = ?`,
		alias, group, defaultTemplate, trustedDigest, nowMilli(), projectID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// UpsertWorkspace inserts or refreshes a workspace discovered from Git.
// Identity is project_id + git_dir (worktree admin dir); path changes for the
// same admin dir are updated as a move, while path reuse with a different admin
// dir is flagged in status_note instead of silently overwriting.
func (s *Store) UpsertWorkspace(ctx context.Context, ws *Workspace) (string, error) {
	now := nowMilli()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()

	// Look up by project + git_dir when git_dir known.
	var existingID, existingPath, existingNote string
	if ws.GitDir != "" {
		err = tx.QueryRowContext(ctx, `SELECT workspace_id, path, status_note FROM workspaces WHERE project_id = ? AND git_dir = ?`, ws.ProjectID, ws.GitDir).Scan(&existingID, &existingPath, &existingNote)
	}
	if errors.Is(err, sql.ErrNoRows) || ws.GitDir == "" {
		err = tx.QueryRowContext(ctx, `SELECT workspace_id, path, status_note FROM workspaces WHERE project_id = ? AND path = ?`, ws.ProjectID, ws.Path).Scan(&existingID, &existingPath, &existingNote)
	}
	note := ws.StatusNote
	if err == nil {
		if existingPath != ws.Path {
			// Check that no other record already occupies ws.Path.
			var occupant string
			occErr := tx.QueryRowContext(ctx, `SELECT workspace_id FROM workspaces WHERE project_id = ? AND path = ? AND workspace_id != ?`, ws.ProjectID, ws.Path, existingID).Scan(&occupant)
			if occErr == nil {
				note = "path identity conflict: target path belongs to another record; confirmation required"
				ws.Path = existingPath
			} else {
				_, _ = tx.ExecContext(ctx, `UPDATE workspaces SET path = ? WHERE workspace_id = ?`, ws.Path, existingID)
			}
		}
	} else if errors.Is(err, sql.ErrNoRows) {
		id := uuid.NewString()
		if _, err := tx.ExecContext(ctx, `
            INSERT INTO workspaces (workspace_id, project_id, path, git_dir, branch, head, detached, bare, locked, prunable, is_main, pinned, archived, template, last_seen_at, last_opened_at, status_note)
            VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?)`,
			id, ws.ProjectID, ws.Path, ws.GitDir, ws.Branch, ws.Head, b2i(ws.Detached), b2i(ws.Bare), b2i(ws.Locked), b2i(ws.Prunable), b2i(ws.IsMain), b2i(ws.Pinned), b2i(ws.Archived), ws.Template, now, note); err != nil {
			return "", err
		}
		ws.WorkspaceID = id
		ws.StatusNote = note
		return id, tx.Commit()
	} else {
		return "", err
	}

	_, err = tx.ExecContext(ctx, `
        UPDATE workspaces SET
            path = ?, git_dir = ?, branch = ?, head = ?, detached = ?, bare = ?, locked = ?, prunable = ?, is_main = ?,
            last_seen_at = ?,
            status_note = CASE WHEN ? != '' THEN ? ELSE status_note END
        WHERE workspace_id = ?`,
		ws.Path, ws.GitDir, ws.Branch, ws.Head, b2i(ws.Detached), b2i(ws.Bare), b2i(ws.Locked), b2i(ws.Prunable), b2i(ws.IsMain),
		now, note, note, existingID)
	if err != nil {
		return "", err
	}
	ws.WorkspaceID = existingID
	if note != "" {
		ws.StatusNote = note
	} else {
		ws.StatusNote = existingNote
	}
	return existingID, tx.Commit()
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

const wsSelect = `
    SELECT w.workspace_id, w.project_id, w.path, w.git_dir, w.branch, w.head, w.detached, w.bare, w.locked, w.prunable, w.is_main,
           w.pinned, w.archived, w.template, w.last_seen_at, w.last_opened_at, w.provisioned, w.status_note,
           p.name, p.alias, p.grp
    FROM workspaces w JOIN projects p ON p.project_id = w.project_id`

func scanWorkspaces(rows *sql.Rows) ([]Workspace, error) {
	out := []Workspace{}
	for rows.Next() {
		var w Workspace
		var det, bare, locked, prunable, main, pin, arch, prov int
		if err := rows.Scan(&w.WorkspaceID, &w.ProjectID, &w.Path, &w.GitDir, &w.Branch, &w.Head, &det, &bare, &locked, &prunable, &main, &pin, &arch, &w.Template, &w.LastSeenAt, &w.LastOpenedAt, &prov, &w.StatusNote, &w.ProjectName, &w.ProjectAlias, &w.Group); err != nil {
			return nil, err
		}
		w.Detached, w.Bare, w.Locked, w.Prunable, w.IsMain = det != 0, bare != 0, locked != 0, prunable != 0, main != 0
		w.Pinned, w.Archived = pin != 0, arch != 0
		w.Provisioned = prov != 0
		out = append(out, w)
	}
	return out, rows.Err()
}

func (s *Store) ListWorkspaces(ctx context.Context, f WorkspaceFilter) ([]Workspace, error) {
	q := wsSelect + " WHERE 1=1"
	var args []any
	if f.ProjectID != "" {
		q += " AND w.project_id = ?"
		args = append(args, f.ProjectID)
	}
	if f.OnlyArchived {
		q += " AND w.archived = 1"
	} else if !f.IncludeArchived {
		q += " AND w.archived = 0"
	}
	if f.PinnedOnly {
		q += " AND w.pinned = 1"
	}
	q += " ORDER BY w.pinned DESC, w.last_opened_at DESC, w.path ASC"
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanWorkspaces(rows)
}

func (s *Store) GetWorkspace(ctx context.Context, id string) (*Workspace, error) {
	rows, err := s.db.QueryContext(ctx, wsSelect+" WHERE w.workspace_id = ?", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list, err := scanWorkspaces(rows)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, sql.ErrNoRows
	}
	return &list[0], nil
}

func (s *Store) FindWorkspaceByPath(ctx context.Context, path string) (*Workspace, error) {
	rows, err := s.db.QueryContext(ctx, wsSelect+" WHERE w.path = ?", filepath.Clean(path))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list, err := scanWorkspaces(rows)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, sql.ErrNoRows
	}
	return &list[0], nil
}

func (s *Store) SetWorkspaceFlags(ctx context.Context, id string, pinned, archived *bool, template *string) error {
	res, err := s.db.ExecContext(ctx, `
        UPDATE workspaces SET
            pinned = COALESCE(?, pinned),
            archived = COALESCE(?, archived),
            template = COALESCE(?, template)
        WHERE workspace_id = ?`,
		boolPtrVal(pinned), boolPtrVal(archived), template, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func boolPtrVal(b *bool) any {
	if b == nil {
		return nil
	}
	return b2i(*b)
}

func (s *Store) TouchWorkspaceOpened(ctx context.Context, id string) {
	_, _ = s.db.ExecContext(ctx, `UPDATE workspaces SET last_opened_at = ? WHERE workspace_id = ?`, nowMilli(), id)
}

func (s *Store) MatchWorkspaceByCWD(ctx context.Context, cwd string) (*Workspace, error) {
	cwd = filepath.Clean(cwd)
	rows, err := s.db.QueryContext(ctx, wsSelect+" WHERE w.path != '' ORDER BY length(w.path) DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list, err := scanWorkspaces(rows)
	if err != nil {
		return nil, err
	}
	for i := range list {
		p := list[i].Path
		if cwd == p || strings.HasPrefix(cwd, p+string(filepath.Separator)) {
			return &list[i], nil
		}
	}
	return nil, sql.ErrNoRows
}
