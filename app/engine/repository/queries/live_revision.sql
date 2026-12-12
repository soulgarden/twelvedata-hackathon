-- Wait for any transaction whose COMMIT response was lost to finish.
SELECT revision FROM engine_live_revision WHERE singleton FOR SHARE;
