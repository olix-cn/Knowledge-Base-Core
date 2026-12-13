CREATE TABLE IF NOT EXISTS kb_token_usage (
    tenant_id BIGINT NOT NULL,
    knowledge_base_id TEXT NOT NULL,
    day TEXT NOT NULL,
    kind TEXT NOT NULL,
    model TEXT NOT NULL,
    calls BIGINT NOT NULL,
    unreported_calls BIGINT NOT NULL,
    input_tokens BIGINT NOT NULL,
    output_tokens BIGINT NOT NULL,
    total_tokens BIGINT NOT NULL,
    PRIMARY KEY (tenant_id, knowledge_base_id, day, kind, model)
);
