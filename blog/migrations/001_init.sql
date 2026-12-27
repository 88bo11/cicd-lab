-- 001_init.sql — MySQL/MariaDB 初始表结构（InnoDB / utf8mb4）
-- 时间列统一存 UTC RFC3339 字符串 VARCHAR(32)，字典序与时间序一致

CREATE TABLE IF NOT EXISTS users (
  id            BIGINT PRIMARY KEY AUTO_INCREMENT,
  email         VARCHAR(190) NOT NULL UNIQUE,
  name          VARCHAR(100) NOT NULL,
  role          VARCHAR(20) NOT NULL DEFAULT 'reader',
  created_at    VARCHAR(32) NOT NULL,
  last_seen_at  VARCHAR(32) NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS sessions (
  id          VARCHAR(64) PRIMARY KEY,
  user_id     BIGINT NOT NULL,
  csrf        VARCHAR(64) NOT NULL,
  created_at  VARCHAR(32) NOT NULL,
  expires_at  VARCHAR(32) NOT NULL,
  INDEX idx_sessions_expires (expires_at),
  FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS login_codes (
  id          BIGINT PRIMARY KEY AUTO_INCREMENT,
  email       VARCHAR(190) NOT NULL,
  code_hash   VARCHAR(128) NOT NULL,
  ip          VARCHAR(64) NOT NULL,
  attempts    INT NOT NULL DEFAULT 0,
  created_at  VARCHAR(32) NOT NULL,
  expires_at  VARCHAR(32) NOT NULL,
  INDEX idx_login_codes_email (email, created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS posts (
  id               BIGINT PRIMARY KEY AUTO_INCREMENT,
  slug             VARCHAR(190) NOT NULL UNIQUE,
  title            VARCHAR(500) NOT NULL,
  summary          TEXT NOT NULL,
  cover            VARCHAR(512) NOT NULL DEFAULT '',
  content          LONGTEXT NOT NULL,
  content_html     LONGTEXT NOT NULL,
  toc              TEXT NOT NULL,
  status           VARCHAR(20) NOT NULL DEFAULT 'draft',
  pinned           TINYINT NOT NULL DEFAULT 0,
  views            BIGINT NOT NULL DEFAULT 0,
  reading_minutes  INT NOT NULL DEFAULT 1,
  published_at     VARCHAR(32) NULL,
  created_at       VARCHAR(32) NOT NULL,
  updated_at       VARCHAR(32) NOT NULL,
  INDEX idx_posts_status_pub (status, published_at DESC)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS tags (
  id    BIGINT PRIMARY KEY AUTO_INCREMENT,
  name  VARCHAR(100) NOT NULL UNIQUE,
  slug  VARCHAR(190) NOT NULL UNIQUE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS post_tags (
  post_id BIGINT NOT NULL,
  tag_id  BIGINT NOT NULL,
  PRIMARY KEY (post_id, tag_id),
  INDEX idx_post_tags_tag (tag_id),
  FOREIGN KEY (post_id) REFERENCES posts(id) ON DELETE CASCADE,
  FOREIGN KEY (tag_id) REFERENCES tags(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS comments (
  id          BIGINT PRIMARY KEY AUTO_INCREMENT,
  post_id     BIGINT NULL,
  parent_id   BIGINT NULL,
  user_id     BIGINT NOT NULL,
  content     TEXT NOT NULL,
  status      VARCHAR(20) NOT NULL DEFAULT 'visible',
  created_at  VARCHAR(32) NOT NULL,
  INDEX idx_comments_post (post_id, status, created_at),
  FOREIGN KEY (post_id) REFERENCES posts(id) ON DELETE CASCADE,
  FOREIGN KEY (parent_id) REFERENCES comments(id) ON DELETE SET NULL,
  FOREIGN KEY (user_id) REFERENCES users(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS reactions (
  post_id     BIGINT NOT NULL,
  emoji       VARCHAR(32) NOT NULL,
  voter       VARCHAR(190) NOT NULL,
  created_at  VARCHAR(32) NOT NULL,
  PRIMARY KEY (post_id, emoji, voter),
  FOREIGN KEY (post_id) REFERENCES posts(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS projects (
  id          BIGINT PRIMARY KEY AUTO_INCREMENT,
  name        VARCHAR(190) NOT NULL,
  description TEXT NOT NULL,
  url         VARCHAR(512) NOT NULL DEFAULT '',
  tech        VARCHAR(190) NOT NULL DEFAULT '',
  year        VARCHAR(20) NOT NULL DEFAULT '',
  featured    TINYINT NOT NULL DEFAULT 0,
  sort        INT NOT NULL DEFAULT 0
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
