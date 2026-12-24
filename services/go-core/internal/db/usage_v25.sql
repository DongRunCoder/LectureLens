CREATE UNIQUE INDEX IF NOT EXISTS usage_attempt ON api_usage_logs(attempt_id) WHERE attempt_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS usage_history ON api_usage_logs(created_at DESC, id DESC);
CREATE TABLE IF NOT EXISTS usage_budget (
 singleton INTEGER PRIMARY KEY CHECK(singleton = 1),
 monthly_limit_micros INTEGER NOT NULL DEFAULT 0 CHECK(monthly_limit_micros >= 0),
 soft_limit_micros INTEGER NOT NULL DEFAULT 0 CHECK(soft_limit_micros >= 0),
 timezone TEXT NOT NULL, fx_version TEXT NOT NULL, cny_per_usd_micros INTEGER NOT NULL CHECK(cny_per_usd_micros > 0)
);
CREATE TABLE IF NOT EXISTS usage_reservations (
 attempt_id TEXT PRIMARY KEY, job_id TEXT NOT NULL, capability TEXT NOT NULL,
 billing_month TEXT NOT NULL, reserved_micros INTEGER NOT NULL CHECK(reserved_micros>=0),
 state TEXT NOT NULL CHECK(state IN ('reserved','in_flight','settled','released','unresolved')),
 actual_micros INTEGER, created_at TEXT NOT NULL, updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS usage_pending ON usage_reservations(billing_month,state);
CREATE TABLE IF NOT EXISTS usage_rates (
 provider TEXT NOT NULL, model TEXT NOT NULL, currency TEXT NOT NULL CHECK(currency IN ('USD','CNY')),
 input_hit REAL NOT NULL, input_miss REAL NOT NULL, output REAL NOT NULL, version TEXT NOT NULL,
 PRIMARY KEY(provider, model)
);
