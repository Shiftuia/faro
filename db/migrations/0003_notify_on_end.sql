-- tasks.notify_on_end: the effective value intake records at creation (the work type's declared
-- default, overridden by the task spec); dispatch reads it to decide whether the task's end queues
-- a task_ended row.
ALTER TABLE tasks ADD COLUMN notify_on_end INTEGER NOT NULL DEFAULT 0 CHECK (notify_on_end IN (0, 1));
