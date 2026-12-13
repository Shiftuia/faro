-- The daemon's per-second passes select pending rows, the last sends of one rate-limit interval, the runs a capacity
-- pass looks at and one run's commands; without these partial indexes each pass scans every outbox row ever
-- written, so its cost grows with the history.
CREATE INDEX outbox_pending ON outbox (seq) WHERE state = 'pending'; -- enum: local
CREATE INDEX outbox_sent_notifications ON outbox (done_at) WHERE kind = 'send_notification' AND state = 'done'; -- enum: local
CREATE INDEX outbox_stage_run ON outbox (stage_run_id, kind) WHERE stage_run_id IS NOT NULL;
CREATE INDEX stage_runs_broker_work ON stage_runs (created_seq) WHERE broker_settled = 0 AND (broker_ref IS NOT NULL OR broker_pending = 1 OR state IN ('starting', 'running')); -- enum: local
