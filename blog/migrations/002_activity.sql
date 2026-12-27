-- 002_activity.sql — 站长活动记录
CREATE TABLE IF NOT EXISTS activity (
  id          BIGINT PRIMARY KEY AUTO_INCREMENT,
  day         VARCHAR(10) NOT NULL,
  kind        VARCHAR(30) NOT NULL,
  created_at  VARCHAR(32) NOT NULL,
  INDEX idx_activity_day (day)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
