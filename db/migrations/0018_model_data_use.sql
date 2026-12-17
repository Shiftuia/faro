-- tasks.model_data_use: the data-use ceiling a task's repo contracts gave it at intake or release (ADR 0037), the highest
-- third-party model terms its routes may carry. NULL allows paid routes only, which is what every existing task had.
-- SQLite keeps a column definition's own text, so the enum marker sits inside it, not after the statement.
ALTER TABLE tasks ADD COLUMN model_data_use TEXT CHECK (model_data_use IN ('none', 'retains', 'trains') -- enum: common.v1.json#/$defs/data_use
);
