-- When the advisor last evaluated each instance (BUGFIX 02/12 point 14).
--
-- Before the first pass an instance has no findings, and the console could not
-- tell "not evaluated yet" from "nothing found". NULL means the advisor has not
-- evaluated the instance since this column exists.
ALTER TABLE instances ADD COLUMN IF NOT EXISTS advisor_ran_at timestamptz;
