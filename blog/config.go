package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Config 是整站配置。敏感信息（密钥、SMTP 密码）优先从环境变量读取，
// 这样生产环境可以只放一份不含秘密的 config.yaml。
type Config struct {
	Site SiteConfig `yaml:"site"`
	// 站长信息：ASCII 横幅、hero 文案、社交链接
	Owner  OwnerConfig  `yaml:"owner"`
	Server ServerConfig `yaml:"server"`
	Auth   AuthConfig   `yaml:"auth"`
	SMTP   SMTPConfig   `yaml:"smtp"`
	DB     DBConfig     `yaml:"database"`
	Upload UploadConfig `yaml:"upload"`
}

type SiteConfig struct {
	Title         string `yaml:"title"`
	Subtitle      string `yaml:"subtitle"`
	Description   string `yaml:"description"`
	BaseURL       string `yaml:"base_url"`
	Author        string `yaml:"author"`
	Language      string `yaml:"language"`
	PostsPerPage  int    `yaml:"posts_per_page"`
	FooterText    string `yaml:"footer_text"`
	ICPNumber     string `yaml:"icp_number"`     // 备案号（国内服务器必填）
	AnalyticsCode string `yaml:"analytics_code"` // 可选：统计脚本 HTML，留空则不加
}

type OwnerConfig struct {
	Name     string       `yaml:"name"`
	Banner   string       `yaml:"banner"` // 首页 ASCII 横幅文字（英文/数字）
	Bio      string       `yaml:"bio"`    // hero 一句话介绍
	Now      string       `yaml:"now"`    // "现在在做什么"一行
	Location string       `yaml:"location"`
	AsciiArt string       `yaml:"ascii_art"` // 自定义 ASCII 图（多行）；留空用内置的
	Links    []SocialLink `yaml:"links"`
	Skills   []string     `yaml:"skills"`
}

type SocialLink struct {
	Label string `yaml:"label"`
	URL   string `yaml:"url"`
}

type ServerConfig struct {
	Addr       string `yaml:"addr"`        // 监听地址，如 :8080
	Production bool   `yaml:"production"`  // true = 安全 cookie + 严格校验
	TrustProxy bool   `yaml:"trust_proxy"` // 在 Caddy/Nginx 后面时读 X-Forwarded-*
	UploadsDir string `yaml:"uploads_dir"`
}

type AuthConfig struct {
	OwnerEmail string `yaml:"owner_email"` // 用这个邮箱登录即为站长
	Secret     string `yaml:"secret"`      // HMAC 密钥；建议留空改用环境变量 BLOG_SECRET
	CodeTTL    string `yaml:"code_ttl"`    // 验证码有效期，如 10m
	SessionTTL string `yaml:"session_ttl"` // 登录态有效期，如 720h
}

type SMTPConfig struct {
	Host    string `yaml:"host"`
	Port    int    `yaml:"port"`
	User    string `yaml:"user"`
	Pass    string `yaml:"pass"` // 环境变量 BLOG_SMTP_PASS 优先
	From    string `yaml:"from"`
	SSL     bool   `yaml:"ssl"` // 465 端口隐式 TLS 时设 true
	DevMode bool   `yaml:"dev"` // true = 不发邮件，验证码打到日志和页面上
}

type DBConfig struct {
	Path string `yaml:"path"`
	DSN  string `yaml:"dsn"`
}

type UploadConfig struct {
	MaxSizeMB int `yaml:"max_size_mb"` // 图片上传大小上限
}

// LoadConfig 读取 YAML 并叠加环境变量覆盖。
func LoadConfig(path string) (*Config, error) {
	cfg := &Config{}
	raw, err := os.ReadFile(path)
	if err == nil {
		if err := yaml.Unmarshal(raw, cfg); err != nil {
			return nil, fmt.Errorf("解析 %s: %w", path, err)
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}

	// ---- 默认值 ----
	cfg.Site.Title = orDefault(cfg.Site.Title, "My Blog")
	cfg.Site.Subtitle = orDefault(cfg.Site.Subtitle, "写点东西，留给未来的自己")
	cfg.Site.Description = orDefault(cfg.Site.Description, cfg.Site.Subtitle)
	cfg.Site.BaseURL = strings.TrimRight(orDefault(cfg.Site.BaseURL, "http://localhost:8080"), "/")
	cfg.Site.Author = orDefault(cfg.Site.Author, cfg.Owner.Name)
	cfg.Site.Language = orDefault(cfg.Site.Language, "zh-CN")
	cfg.Site.PostsPerPage = orDefaultInt(cfg.Site.PostsPerPage, 8)
	cfg.Site.FooterText = orDefault(cfg.Site.FooterText, "© %d %s · 用 Go 手写 · 暖色调")
	cfg.Owner.Banner = orDefault(cfg.Owner.Banner, "HELLO")
	cfg.Owner.AsciiArt = strings.TrimRight(cfg.Owner.AsciiArt, "\n")
	cfg.Server.Addr = orDefault(cfg.Server.Addr, ":8080")
	cfg.Server.UploadsDir = orDefault(cfg.Server.UploadsDir, "data/uploads")
	cfg.Auth.CodeTTL = orDefault(cfg.Auth.CodeTTL, "10m")
	cfg.Auth.SessionTTL = orDefault(cfg.Auth.SessionTTL, "720h")
	cfg.SMTP.Port = orDefaultInt(cfg.SMTP.Port, 465)
	cfg.DB.Path = orDefault(cfg.DB.Path, "data/blog.db")
	cfg.Upload.MaxSizeMB = orDefaultInt(cfg.Upload.MaxSizeMB, 5)

	// ---- 环境变量覆盖（秘密只走环境变量） ----
	if v := os.Getenv("BLOG_SECRET"); v != "" {
		cfg.Auth.Secret = v
	}
	if v := os.Getenv("BLOG_SMTP_PASS"); v != "" {
		cfg.SMTP.Pass = v
	}
	if v := os.Getenv("BLOG_OWNER_EMAIL"); v != "" {
		cfg.Auth.OwnerEmail = strings.ToLower(v)
	}
	if v := os.Getenv("BLOG_BASE_URL"); v != "" {
		cfg.Site.BaseURL = strings.TrimRight(v, "/")
	}
	if v := os.Getenv("BLOG_ADDR"); v != "" {
		cfg.Server.Addr = v
	}
	if v := os.Getenv("BLOG_DB_PATH"); v != "" {
		cfg.DB.Path = v
	}
	if v := os.Getenv("BLOG_SMTP_DEV"); v == "1" || strings.EqualFold(v, "true") {
		cfg.SMTP.DevMode = true
	}
	cfg.Auth.OwnerEmail = strings.ToLower(strings.TrimSpace(cfg.Auth.OwnerEmail))

	for _, d := range []struct {
		name, v string
	}{{"auth.code_ttl", cfg.Auth.CodeTTL}, {"auth.session_ttl", cfg.Auth.SessionTTL}} {
		if _, err := time.ParseDuration(d.v); err != nil {
			return nil, fmt.Errorf("%s 不是合法时长（如 10m / 720h）: %w", d.name, err)
		}
	}
	if cfg.Site.PostsPerPage < 1 {
		cfg.Site.PostsPerPage = 8
	}
	if !cfg.SMTP.DevMode && (cfg.SMTP.Host == "" || cfg.SMTP.User == "") && cfg.Server.Production {
		return nil, fmt.Errorf("生产模式必须配置 smtp（host/user/pass），或显式设置 smtp.dev: true")
	}
	return cfg, nil
}

func (c *Config) CodeTTL() time.Duration    { d, _ := time.ParseDuration(c.Auth.CodeTTL); return d }
func (c *Config) SessionTTL() time.Duration { d, _ := time.ParseDuration(c.Auth.SessionTTL); return d }

// IsProd: 生产模式或非 localhost 地址都按生产对待。
func (c *Config) IsProd() bool { return c.Server.Production }

func (c *Config) CookieSecure() bool {
	return c.Server.Production && strings.HasPrefix(c.Site.BaseURL, "https://")
}

// ResolvePath 把配置里的相对路径锚定到配置文件所在目录，避免「在哪个目录启动就找哪里」的坑。
func ResolvePath(cfgPath, p string) string {
	if p == "" || filepath.IsAbs(p) {
		return p
	}
	abs, err := filepath.Abs(cfgPath)
	if err != nil {
		return p
	}
	return filepath.Join(filepath.Dir(abs), p)
}

func orDefault(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return v
}

func orDefaultInt(v, def int) int {
	if v <= 0 {
		return def
	}
	return v
}
