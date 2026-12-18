// Package sightcore 保存宿主连接和映射；AI 业务配置只在 SightCore 数据库保存。
package sightcore

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Connection struct {
	ID                    int       `gorm:"primaryKey" json:"-"`
	Revision              int       `json:"revision"`
	Enabled               bool      `json:"enabled"`
	BaseURL               string    `json:"base_url"`
	ServiceSecret         string    `gorm:"type:text" json:"-"`
	AdminSecret           string    `gorm:"type:text" json:"-"`
	CallbackSecret        string    `gorm:"type:text" json:"-"`
	IntegrationID         string    `gorm:"size:36" json:"integration_id"`
	LeaseSeconds          int       `json:"lease_seconds"`
	RequestTimeoutSeconds int       `json:"request_timeout_seconds"`
	UploadTimeoutSeconds  int       `json:"upload_timeout_seconds"`
	UpdatedAt             time.Time `json:"updated_at"`
}

func (Connection) TableName() string { return "sightcore_connections" }

type ConnectionWrite struct {
	BaseRevision          int     `json:"base_revision"`
	Enabled               bool    `json:"enabled"`
	BaseURL               string  `json:"base_url"`
	ServiceToken          *string `json:"service_token"`
	AdminToken            *string `json:"admin_token"`
	CallbackToken         *string `json:"callback_secret"`
	LeaseSeconds          int     `json:"lease_seconds"`
	RequestTimeoutSeconds int     `json:"request_timeout_seconds"`
	UploadTimeoutSeconds  int     `json:"upload_timeout_seconds"`
}

type Binding struct {
	ChannelID     string     `gorm:"primaryKey;size:128" json:"channel_id"`
	SourceID      string     `gorm:"uniqueIndex;size:36" json:"source_id"`
	Revision      int        `json:"revision"`
	Fence         bool       `gorm:"index;not null;default:false" json:"fence"`
	LegacyEnabled bool       `json:"legacy_enabled"`
	LegacyStopped bool       `json:"legacy_stopped"`
	Mode          string     `gorm:"size:32" json:"mode"`
	LastError     string     `gorm:"size:100" json:"last_error"`
	NextLeaseAt   *time.Time `gorm:"index" json:"next_lease_at"`
	DeletedAt     *time.Time `gorm:"index" json:"deleted_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

func (Binding) TableName() string { return "sightcore_bindings" }

// Release 冻结宿主策略、原请求和幂等键；超时只能重试此记录，不能换键重新发布。
type Release struct {
	ID          string    `gorm:"primaryKey;size:36" json:"id"`
	ChannelID   string    `gorm:"index;size:128" json:"channel_id"`
	SourceID    string    `gorm:"size:36" json:"source_id"`
	Action      string    `gorm:"size:20" json:"action"`
	Request     string    `gorm:"type:text" json:"-"`
	Policy      string    `gorm:"type:text" json:"policy"`
	Actor       string    `gorm:"size:160" json:"actor"`
	Status      string    `gorm:"index;size:32" json:"status"`
	OperationID string    `gorm:"size:36" json:"operation_id"`
	LastError   string    `gorm:"size:100" json:"last_error"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func (Release) TableName() string { return "sightcore_releases" }

type Audit struct {
	ID        uint64    `gorm:"primaryKey" json:"id"`
	Actor     string    `gorm:"size:160" json:"actor"`
	Action    string    `gorm:"size:80" json:"action"`
	Resource  string    `gorm:"size:160" json:"resource"`
	CreatedAt time.Time `json:"created_at"`
}

func (Audit) TableName() string { return "sightcore_audits" }

var ErrConflict = errors.New("配置已变化，请刷新后重试")
var ErrUnavailable = errors.New("SightCore 连接未启用或凭据未配置")

type Store struct {
	DB   *gorm.DB
	aead cipher.AEAD
}

func New(db *gorm.DB, root string, migrate bool) (*Store, error) {
	models := []any{&Connection{}, &Binding{}, &Release{}, &Audit{}, &Inbox{}, &Incident{}, &Evidence{}}
	models = append(models, &SyncState{})
	if migrate {
		if err := db.AutoMigrate(models...); err != nil {
			return nil, err
		}
	}
	// 不能只凭表存在就宣布就绪：旧表可能缺少本版新增列。
	for _, model := range models {
		if !db.Migrator().HasTable(model) {
			return nil, errors.New("SightCore 宿主表未迁移，请在受控维护中启用迁移")
		}
		statement := &gorm.Statement{DB: db}
		if err := statement.Parse(model); err != nil {
			return nil, err
		}
		for _, field := range statement.Schema.Fields {
			if field.DBName != "" && !db.Migrator().HasColumn(model, field.DBName) {
				return nil, errors.New("SightCore 宿主表缺少本版字段，请先完成受控迁移")
			}
		}
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	path := filepath.Join(root, "sightcore.key")
	key, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		var count int64
		if e := db.Model(&Connection{}).Where("service_secret <> '' OR admin_secret <> '' OR callback_secret <> ''").Count(&count).Error; e != nil {
			return nil, e
		}
		if count > 0 {
			return nil, errors.New("SightCore 加密密钥缺失，须恢复原密钥")
		}
		key = make([]byte, 32)
		if _, err = rand.Read(key); err != nil {
			return nil, err
		}
		file, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return nil, e
		}
		_, err = file.Write(key)
		if err == nil {
			err = file.Sync()
		}
		closeErr := file.Close()
		if err != nil {
			return nil, err
		}
		if closeErr != nil {
			return nil, closeErr
		}
	} else if err != nil {
		return nil, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("SightCore 密钥文件权限须为 0600")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	s := &Store{DB: db, aead: aead}
	seed := Connection{ID: 1, Revision: 1, LeaseSeconds: 120, RequestTimeoutSeconds: 15, UploadTimeoutSeconds: 600}
	if err = db.Clauses(clause.OnConflict{DoNothing: true}).Create(&seed).Error; err != nil {
		return nil, err
	}
	return s, nil
}
func (s *Store) encrypt(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	nonce := make([]byte, s.aead.NonceSize())
	if _, e := rand.Read(nonce); e != nil {
		return "", e
	}
	return base64.StdEncoding.EncodeToString(s.aead.Seal(nonce, nonce, []byte(value), []byte("owl:sightcore:v1"))), nil
}
func (s *Store) decrypt(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	raw, e := base64.StdEncoding.DecodeString(value)
	if e != nil || len(raw) < s.aead.NonceSize() {
		return "", errors.New("凭据密文无效")
	}
	n := s.aead.NonceSize()
	plain, e := s.aead.Open(nil, raw[:n], raw[n:], []byte("owl:sightcore:v1"))
	return string(plain), e
}
func (s *Store) Connection(ctx context.Context) (Connection, error) {
	var c Connection
	e := s.DB.WithContext(ctx).First(&c, 1).Error
	return c, e
}
func (s *Store) Save(ctx context.Context, in ConnectionWrite, actor string) (Connection, error) {
	var out Connection
	if in.LeaseSeconds < 30 || in.LeaseSeconds > 3600 || in.RequestTimeoutSeconds < 3 || in.RequestTimeoutSeconds > 60 {
		return out, errors.New("租约须为 30～3600 秒，请求超时须为 3～60 秒")
	}
	if in.UploadTimeoutSeconds < 30 || in.UploadTimeoutSeconds > 3600 {
		return out, errors.New("上传超时须为 30～3600 秒")
	}
	if in.CallbackToken != nil && *in.CallbackToken != "" && len(*in.CallbackToken) < 32 {
		return out, errors.New("回调签名密钥至少 32 个字符")
	}
	u, err := url.Parse(in.BaseURL)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return out, errors.New("请输入不带路径、凭据和查询的服务地址")
	}
	ip := net.ParseIP(u.Hostname())
	if u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || (ip != nil && ip.IsLoopback()))) {
		return out, errors.New("服务地址须使用 HTTPS，同机环回允许 HTTP")
	}
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&out, 1).Error; e != nil {
			return e
		}
		if in.BaseRevision != out.Revision {
			return ErrConflict
		}
		if out.BaseURL != "" && out.BaseURL != strings.TrimSuffix(in.BaseURL, "/") {
			var count int64
			if e := tx.Model(&Binding{}).Count(&count).Error; e != nil {
				return e
			}
			if count > 0 {
				return errors.New("已有宿主映射，不能直接更换控制面地址；须按备份迁移流程保留原身份")
			}
		}
		for _, v := range []struct {
			input  *string
			target *string
		}{{in.ServiceToken, &out.ServiceSecret}, {in.AdminToken, &out.AdminSecret}, {in.CallbackToken, &out.CallbackSecret}} {
			if v.input == nil {
				continue
			}
			if len(*v.input) > 8192 || strings.ContainsAny(*v.input, "\r\n") {
				return errors.New("凭据格式无效")
			}
			encrypted, e := s.encrypt(*v.input)
			if e != nil {
				return e
			}
			*v.target = encrypted
		}
		if in.Enabled && out.ServiceSecret == "" {
			return ErrUnavailable
		}
		out.BaseURL = strings.TrimSuffix(in.BaseURL, "/")
		out.Enabled = in.Enabled
		out.LeaseSeconds = in.LeaseSeconds
		out.RequestTimeoutSeconds = in.RequestTimeoutSeconds
		out.UploadTimeoutSeconds = in.UploadTimeoutSeconds
		if out.Enabled {
			resp, e := s.requestWith(ctx, out, "GET", "/v1/identity", nil, "application/json", "", actor, false)
			if e != nil {
				return e
			}
			var identity struct {
				IntegrationID string   `json:"integration_id"`
				Scopes        []string `json:"scopes"`
				SourceIDs     []string `json:"source_ids"`
			}
			e = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&identity)
			resp.Body.Close()
			if resp.StatusCode != 200 || e != nil || len(identity.IntegrationID) != 36 || identity.SourceIDs != nil {
				return errors.New("服务凭据无效或受限，需使用此 Owl 专属接入方的完整服务凭据")
			}
			if out.IntegrationID != "" && out.IntegrationID != identity.IntegrationID {
				return errors.New("新凭据属于其他接入方，拒绝改变既有映射归属")
			}
			out.IntegrationID = identity.IntegrationID
			if out.AdminSecret != "" {
				resp, e = s.requestWith(ctx, out, "GET", "/v1/identity", nil, "application/json", "", actor, true)
				if e != nil {
					return e
				}
				var admin struct {
					Scopes []string `json:"scopes"`
				}
				e = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&admin)
				resp.Body.Close()
				allowed := false
				for _, scope := range admin.Scopes {
					if scope == "platform:admin" {
						allowed = true
					}
				}
				if resp.StatusCode != 200 || e != nil || !allowed {
					return errors.New("平台管理令牌缺少 platform:admin 权限")
				}
			}
		}
		out.Revision++
		if e := tx.Save(&out).Error; e != nil {
			return e
		}
		return tx.Create(&Audit{Actor: actor, Action: "connection.save", Resource: "connection"}).Error
	})
	return out, err
}

// Request 不转发浏览器凭据/任意头；DNS 在 DialContext 内解析并固定地址，保留原 TLS 校验。
func (s *Store) Request(ctx context.Context, method, path string, body io.Reader, contentType, key, actor string, admin bool) (*http.Response, error) {
	cfg, e := s.Connection(ctx)
	if e != nil {
		return nil, e
	}
	return s.requestWith(ctx, cfg, method, path, body, contentType, key, actor, admin)
}
func (s *Store) requestWith(ctx context.Context, cfg Connection, method, path string, body io.Reader, contentType, key, actor string, admin bool) (*http.Response, error) {
	if method == "POST" && (strings.HasSuffix(path, "/artifact") || strings.HasSuffix(path, "/validation-sample")) {
		cfg.RequestTimeoutSeconds = cfg.UploadTimeoutSeconds
	}
	if !cfg.Enabled {
		return nil, ErrUnavailable
	}
	encrypted := cfg.ServiceSecret
	if admin {
		encrypted = cfg.AdminSecret
	}
	token, e := s.decrypt(encrypted)
	if e != nil || token == "" {
		return nil, ErrUnavailable
	}
	if !strings.HasPrefix(path, "/v1/") || strings.ContainsAny(path, "\\\r\n") || strings.Contains(path, "..") {
		return nil, errors.New("无效的控制路径")
	}
	transport := &http.Transport{Proxy: nil, DisableKeepAlives: true, ResponseHeaderTimeout: time.Duration(cfg.RequestTimeoutSeconds) * time.Second,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, e := net.SplitHostPort(address)
			if e != nil {
				return nil, e
			}
			ips, e := net.DefaultResolver.LookupIPAddr(ctx, host)
			if e != nil {
				return nil, errors.New("控制面地址解析失败")
			}
			for _, entry := range ips {
				ip := entry.IP
				if ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
					continue
				}
				d := net.Dialer{Timeout: 5 * time.Second}
				conn, e := d.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
				if e == nil {
					return conn, nil
				}
			}
			return nil, errors.New("控制面连接不可达")
		}}
	client := &http.Client{Transport: transport, Timeout: time.Duration(cfg.RequestTimeoutSeconds) * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}
	req, e := http.NewRequestWithContext(ctx, method, cfg.BaseURL+path, body)
	if e != nil {
		return nil, e
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("X-Actor-Ref", actor)
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	resp, e := client.Do(req)
	if e != nil {
		return nil, errors.New("SightCore 请求失败或超时，持久操作请按原幂等键恢复")
	}
	return resp, nil
}
func (s *Store) JSON(ctx context.Context, method, path string, in, out any, key, actor string) error {
	var body io.Reader
	if in != nil {
		raw, e := json.Marshal(in)
		if e != nil {
			return e
		}
		body = bytes.NewReader(raw)
	}
	resp, e := s.Request(ctx, method, path, body, "application/json", key, actor, false)
	if e != nil {
		return e
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &RemoteError{Status: resp.StatusCode}
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(out)
}

type RemoteError struct{ Status int }

func (e *RemoteError) Error() string {
	return fmt.Sprintf("SightCore 返回状态 %d，请查看操作详情", e.Status)
}

func (s *Store) CallbackKey(ctx context.Context) (string, error) {
	c, e := s.Connection(ctx)
	if e != nil || !c.Enabled {
		return "", ErrUnavailable
	}
	return s.decrypt(c.CallbackSecret)
}
