CREATE TABLE IF NOT EXISTS kb_token_usage (
    tenant_id INTEGER NOT NULL,
    knowledge_base_id TEXT NOT NULL,
    day TEXT NOT NULL,
    kind TEXT NOT NULL,
    model TEXT NOT NULL,
    calls INTEGER NOT NULL,
    unreported_calls INTEGER NOT NULL,
    input_tokens INTEGER NOT NULL,
    output_tokens INTEGER NOT NULL,
    total_tokens INTEGER NOT NULL,
    PRIMARY KEY (tenant_id, knowledge_base_id, day, kind, model)
);
