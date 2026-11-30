CREATE INDEX flag_submissions_gamebox_valid_idx
  ON flag_submissions (victim_gamebox_id, created_at DESC) WHERE is_valid;
CREATE INDEX flag_submissions_ip_valid_idx
  ON flag_submissions (ip, created_at DESC) WHERE is_valid;
