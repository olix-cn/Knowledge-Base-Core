CREATE TABLE IF NOT EXISTS source_operations (
    id TEXT PRIMARY KEY,
    tenant_id INTEGER NOT NULL,
    kb_id TEXT NOT NULL,
    knowledge_id TEXT NOT NULL,
    caller_id INTEGER NOT NULL,
    request_key TEXT NOT NULL,
    digest TEXT NOT NULL,
    status TEXT NOT NULL,
    updated_at DATETIME NOT NULL,
    UNIQUE(tenant_id, kb_id, knowledge_id, caller_id, request_key)
);
CREATE TABLE IF NOT EXISTS source_cleanup (
    id TEXT PRIMARY KEY,
    tenant_id INTEGER NOT NULL,
    kb_id TEXT NOT NULL,
    knowledge_id TEXT NOT NULL,
    kind TEXT NOT NULL,
    resource TEXT NOT NULL,
    model_id TEXT NOT NULL,
    attempts INTEGER NOT NULL DEFAULT 0,
    retry_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS source_cleanup_due ON source_cleanup(retry_at);
