CREATE TABLE IF NOT EXISTS projects (
    project_id TEXT PRIMARY KEY,
    common_dir TEXT NOT NULL UNIQUE,
    name TEXT NOT NULL DEFAULT '',
    alias TEXT NOT NULL DEFAULT '',
    grp TEXT NOT NULL DEFAULT '',
    root_dir TEXT NOT NULL DEFAULT '',
    default_template TEXT NOT NULL DEFAULT '',
    trusted_digest TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS workspaces (
    workspace_id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL REFERENCES projects(project_id),
    path TEXT NOT NULL,
    git_dir TEXT NOT NULL DEFAULT '',
    branch TEXT NOT NULL DEFAULT '',
    head TEXT NOT NULL DEFAULT '',
    detached INTEGER NOT NULL DEFAULT 0,
    bare INTEGER NOT NULL DEFAULT 0,
    locked INTEGER NOT NULL DEFAULT 0,
    prunable INTEGER NOT NULL DEFAULT 0,
    is_main INTEGER NOT NULL DEFAULT 0,
    pinned INTEGER NOT NULL DEFAULT 0,
    archived INTEGER NOT NULL DEFAULT 0,
    template TEXT NOT NULL DEFAULT '',
    last_seen_at INTEGER NOT NULL DEFAULT 0,
    last_opened_at INTEGER NOT NULL DEFAULT 0,
    provisioned INTEGER NOT NULL DEFAULT 0,
    status_note TEXT NOT NULL DEFAULT '',
    UNIQUE(project_id, path)
);
CREATE INDEX IF NOT EXISTS idx_workspaces_project ON workspaces(project_id);

CREATE TABLE IF NOT EXISTS bindings (
    workspace_id TEXT NOT NULL REFERENCES workspaces(workspace_id),
    socket TEXT NOT NULL,
    generation TEXT NOT NULL,
    session_id TEXT NOT NULL,
    session_name TEXT NOT NULL DEFAULT '',
    panes TEXT NOT NULL DEFAULT '{}',
    status TEXT NOT NULL DEFAULT 'active',
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (workspace_id, socket)
);

CREATE TABLE IF NOT EXISTS visits (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    socket TEXT NOT NULL,
    client_id TEXT NOT NULL,
    seq INTEGER NOT NULL,
    workspace_id TEXT NOT NULL DEFAULT '',
    to_session_id TEXT NOT NULL DEFAULT '',
    to_window_id TEXT NOT NULL DEFAULT '',
    to_pane_id TEXT NOT NULL DEFAULT '',
    from_session_id TEXT NOT NULL DEFAULT '',
    from_window_id TEXT NOT NULL DEFAULT '',
    from_pane_id TEXT NOT NULL DEFAULT '',
    visited_at INTEGER NOT NULL,
    UNIQUE(socket, client_id, seq)
);
CREATE INDEX IF NOT EXISTS idx_visits_lookup ON visits(socket, client_id, seq DESC);

CREATE TABLE IF NOT EXISTS conversations (
    workspace_id TEXT NOT NULL,
    socket TEXT NOT NULL,
    provider TEXT NOT NULL,
    role TEXT NOT NULL,
    conversation_id TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'unknown',
    event_at INTEGER NOT NULL DEFAULT 0,
    generation TEXT NOT NULL DEFAULT '',
    pane_id TEXT NOT NULL DEFAULT '',
    event_seq INTEGER NOT NULL DEFAULT 0,
    last_dedup TEXT NOT NULL DEFAULT '',
    last_event TEXT NOT NULL DEFAULT '',
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (workspace_id, socket, provider, role)
);

CREATE TABLE IF NOT EXISTS operations (
    operation_id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL DEFAULT '',
    workspace_id TEXT NOT NULL DEFAULT '',
    target_branch TEXT NOT NULL DEFAULT '',
    phase TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'started',
    dispatched INTEGER NOT NULL DEFAULT 0,
    delivery_state TEXT NOT NULL DEFAULT 'not_sent',
    error_code TEXT NOT NULL DEFAULT '',
    error_message TEXT NOT NULL DEFAULT '',
    payload TEXT NOT NULL DEFAULT '{}',
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS preferences (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL
);
