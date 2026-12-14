-- tasks.resume_json: set once, at intake, on a task `faro task resume` created: the ended task's output it continues
-- from. GC keeps that output's out ref while the task is open. NULL on every other task, every existing one included.
-- SQLite keeps a column definition's own text, so the schema marker sits inside it, not after the statement.
ALTER TABLE tasks ADD COLUMN resume_json TEXT /* schema: faro/common.v1#/$defs/task_resume */ CHECK (json_valid(resume_json));
