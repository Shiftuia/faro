-- Task 117981: the models once metered as pool 3p are no longer served on those accounts, so nothing reports the
-- pool again. Its current windows would show a dead pool for good, and an old rejection there would still count in
-- account state. The observation history stays as recorded.
DELETE FROM quota_windows WHERE pool = '3p';
