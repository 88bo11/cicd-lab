-- 站长活动记录：登录 / 新建文章 / 修改文章 / 删除文章。
-- 首页的活动热力格按 day 聚合点亮，一天一格。
CREATE TABLE IF NOT EXISTS activity (
  id         INTEGER PRIMARY KEY,
  day        TEXT NOT NULL,             -- 本地时区 YYYY-MM-DD
  kind       TEXT NOT NULL,             -- login | post_new | post_edit | post_delete
  created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_activity_day ON activity(day);
