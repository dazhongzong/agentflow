CREATE INDEX requests_recent ON requests (tenant_id, created_at DESC, request_id DESC);
