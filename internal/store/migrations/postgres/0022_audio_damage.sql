-- Where a copy's audio stops decoding, in seconds from the start (0: every
-- sample decoded, or not checked; damage at the very start is stored as
-- 1), and the audio stamp it was checked at.
ALTER TABLE library_items ADD COLUMN audio_damage INTEGER NOT NULL DEFAULT 0;
ALTER TABLE library_items ADD COLUMN damage_stamp TEXT NOT NULL DEFAULT '';
