-- Until now the flag was set as soon as a video started playing. Clear it where
-- the saved position shows the video was left part-way. Positions 0 and 1 are
-- what finishing on the Roku or marking by hand leave behind.
UPDATE videos SET watched = 0
WHERE watched = 1 AND duration_s > 0 AND id IN (
    SELECT wh.video_id FROM watch_history wh JOIN videos v ON v.id = wh.video_id
    WHERE wh.position > 1 AND wh.position < v.duration_s * 0.95
);
