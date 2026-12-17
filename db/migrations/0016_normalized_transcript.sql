-- stage_runs.normalized_sha256, normalized_bytes, transcript_normalizer: the run's normalized transcript
-- (faro/transcript.v1), an object of the transcript store named by that digest, and the version of the normalizer
-- that wrote it. All three are NULL together, every existing run included, until `normalize_transcripts` makes one;
-- the engine's single write keeps them together.
ALTER TABLE stage_runs ADD COLUMN normalized_sha256 TEXT CHECK (length(normalized_sha256) = 64);
ALTER TABLE stage_runs ADD COLUMN normalized_bytes INTEGER CHECK (normalized_bytes >= 0);
ALTER TABLE stage_runs ADD COLUMN transcript_normalizer TEXT CHECK (length(transcript_normalizer) BETWEEN 1 AND 64);
