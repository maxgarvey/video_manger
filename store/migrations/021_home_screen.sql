-- The app now opens on a home screen. Until now it played a random video at
-- startup whatever this setting said, so the stored value was never a choice.
UPDATE settings SET value = 'false' WHERE key = 'autoplay_random';
