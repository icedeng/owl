package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	sc "github.com/gowvp/owl/internal/core/sightcore"
	"github.com/ixugo/goddd/pkg/orm"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

type sightCoreBridge struct {
	uc      *Usecase
	store   *sc.Store
	initErr error
	mu      sync.Mutex
}

func prepareSightCore(uc *Usecase) *sightCoreBridge {
	b := &sightCoreBridge{uc: uc}
	if uc.AIWebhookAPI.legacyEventGate == nil {
		uc.AIWebhookAPI.legacyEventGate = &sync.RWMutex{}
	}
	// 密文和参数绝不进入 GORM SQL 日志。
	db := uc.DB.Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)})
	b.store, b.initErr = sc.New(db, filepath.Join(uc.Conf.ConfigDir, "secrets"), orm.GetEnabledAutoMigrate())
	if b.initErr != nil {
		slog.Error("SightCore 宿主桥接未就绪，请检查迁移和密钥备份")
	}
	if db.Migrator().HasTable(&sc.Binding{}) || db.Migrator().HasTable(&sc.Connection{}) || db.Migrator().HasTable(&sc.Release{}) {
		uc.AIWebhookAPI.sightcoreCheck = func(ctx context.Context, id string) error {
			var count int64
			if e := db.WithContext(ctx).Model(&sc.Binding{}).Where("channel_id = ? AND fence = ?", id, true).Count(&count).Error; e != nil {
				return errors.New("AI 迁移隔离状态不可读取")
			}
			if count > 0 {
				return errors.New("此通道已由 SightCore 接管，请从 AI 分析管理页操作")
			}
			return nil
		}
	}
	return b
}

func scError(c *gin.Context, code int, message string) {
	c.AbortWithStatusJSON(code, gin.H{"msg": message})
}
func (b *sightCoreBridge) ready(c *gin.Context) {
	if b.initErr != nil || b.store == nil {
		scError(c, 503, "SightCore 宿主桥接未就绪，请检查数据库迁移和密钥")
		return
	}
	c.Header("Cache-Control", "no-store")
	c.Next()
}
func scActor(c *gin.Context) string { return fmt.Sprint(c.MustGet("open_admin")) }
func scConnectionView(row sc.Connection) gin.H {
	return gin.H{"revision": row.Revision, "enabled": row.Enabled, "base_url": row.BaseURL, "lease_seconds": row.LeaseSeconds, "request_timeout_seconds": row.RequestTimeoutSeconds, "upload_timeout_seconds": row.UploadTimeoutSeconds, "service_token_configured": row.ServiceSecret != "", "admin_token_configured": row.AdminSecret != "", "callback_secret_configured": row.CallbackSecret != "", "updated_at": row.UpdatedAt}
}

func (b *sightCoreBridge) mount(r *gin.Engine) {
	b.mountEvents(r)
	g := r.Group("/admin/sightcore", strictOpenAdmin(b.uc), b.ready)
	g.GET("/connection", func(c *gin.Context) {
		row, e := b.store.Connection(c.Request.Context())
		if e != nil {
			scError(c, 503, "连接配置读取失败")
			return
		}
		c.JSON(200, scConnectionView(row))
	})
	g.PUT("/connection", func(c *gin.Context) {
		var in sc.ConnectionWrite
		if e := c.ShouldBindJSON(&in); e != nil {
			scError(c, 400, "连接参数格式无效")
			return
		}
		row, e := b.store.Save(c.Request.Context(), in, scActor(c))
		if e != nil {
			status := 400
			if errors.Is(e, sc.ErrConflict) {
				status = 409
			}
			scError(c, status, e.Error())
			return
		}
		c.JSON(200, scConnectionView(row))
	})
	g.GET("/bindings", func(c *gin.Context) {
		var rows []sc.Binding
		if e := b.store.DB.Order("channel_id").Limit(1000).Find(&rows).Error; e != nil {
			scError(c, 503, "读取映射失败")
			return
		}
		c.JSON(200, gin.H{"items": rows})
	})
	g.POST("/channels/:id/bind", b.bind)
	g.GET("/channels/:id/migration-preview", b.migrationPreview)
	g.POST("/channels/:id/releases", b.release)
	g.GET("/releases", func(c *gin.Context) {
		var rows []sc.Release
		if e := b.store.DB.Order("created_at DESC").Limit(100).Find(&rows).Error; e != nil {
			scError(c, 503, "读取发布记录失败")
			return
		}
		c.JSON(200, gin.H{"items": rows})
	})
	g.GET("/audit", func(c *gin.Context) {
		var rows []sc.Audit
		if e := b.store.DB.Order("id DESC").Limit(200).Find(&rows).Error; e != nil {
			scError(c, 503, "读取审计失败")
			return
		}
		c.JSON(200, gin.H{"items": rows})
	})
	g.Any("/remote/*path", b.proxy)
}

var scRead = regexp.MustCompile(`^/v1/(capabilities|algorithms|models(/[A-Za-z0-9_.:-]+(/references)?)?|workers|sources(/[A-Za-z0-9_.:-]+(/(config|status|revisions|tombstone|previews/[A-Za-z0-9-]+(/results)?))?)?|settings|subscriptions(/[A-Za-z0-9-]+/deliveries)?|credentials|events(/[A-Za-z0-9-]+)?|artifacts/[A-Za-z0-9-]+(/status)?|operations/[A-Za-z0-9-]+|audit-logs)$`)
var scWrite = map[string]*regexp.Regexp{
	"POST":   regexp.MustCompile(`^/v1/(models(/[A-Za-z0-9-]+/(artifact|validation-sample|actions))?|workers(/[A-Za-z0-9_.:-]+/rotate-credential)?|credentials|sources/[A-Za-z0-9-]+/(validate|previews)|subscriptions/[A-Za-z0-9-]+/rotate-secret)$`),
	"PUT":    regexp.MustCompile(`^/v1/(models/[A-Za-z0-9-]+/parameters|workers/[A-Za-z0-9_.:-]+|settings/(platform|network)|sources/[A-Za-z0-9-]+/(config|scene)|subscriptions/[A-Za-z0-9-]+)$`),
	"DELETE": regexp.MustCompile(`^/v1/(models/[A-Za-z0-9-]+/artifact|credentials/[A-Za-z0-9-]+|sources/[A-Za-z0-9-]+/previews/[A-Za-z0-9-]+)$`),
}

func (b *sightCoreBridge) proxy(c *gin.Context) {
	path := c.Param("path")
	method := c.Request.Method
	allowed := method == "GET" && scRead.MatchString(path)
	if pattern := scWrite[method]; pattern != nil {
		allowed = pattern.MatchString(path)
	}
	if !allowed {
		scError(c, 403, "此操作须通过宿主通道及持久发布入口执行")
		return
	}
	if strings.Contains(path, "/sources/") {
		sourceID := strings.Split(strings.TrimPrefix(path, "/v1/sources/"), "/")[0]
		var count int64
		if e := b.store.DB.Model(&sc.Binding{}).Where("source_id = ? AND deleted_at IS NULL", sourceID).Count(&count).Error; e != nil || count != 1 {
			scError(c, 404, "未找到有效的宿主通道映射")
			return
		}
		if method == "POST" && strings.HasSuffix(path, "/previews") {
			var binding sc.Binding
			cfg, e := b.store.Connection(c.Request.Context())
			if e != nil {
				scError(c, 503, "连接配置不可用")
				return
			}
			if e = b.store.DB.First(&binding, "source_id = ?", sourceID).Error; e != nil {
				scError(c, 404, "映射不存在")
				return
			}
			cfg.LeaseSeconds = max(cfg.LeaseSeconds, 90)
			if e = b.renewOne(c.Request.Context(), binding, cfg); e != nil {
				scError(c, 503, "媒体租约或起流未就绪，请检查通道及网络白名单")
				return
			}
		}
	}
	// 只接受实际接口声明的查询项，禁止通过原始 URL 或头选择其他上游。
	values := url.Values{}
	for _, name := range []string{"limit", "offset", "source_id", "status", "model_version_id", "target_code", "region_id", "rule_id", "task_id", "started_after", "started_before", "after_sequence"} {
		if v := c.Query(name); v != "" {
			values.Set(name, v)
		}
	}
	if len(values) > 0 {
		path += "?" + values.Encode()
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, (512<<20)+(1<<20))
	resp, e := b.store.Request(c.Request.Context(), method, path, c.Request.Body, c.GetHeader("Content-Type"), c.GetHeader("Idempotency-Key"), scActor(c), strings.HasPrefix(path, "/v1/workers") || strings.HasPrefix(path, "/v1/audit-logs"))
	if e != nil {
		scError(c, 503, e.Error())
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		scError(c, 502, "SightCore 上游凭据被拒绝，请在平台连接中轮换；Owl 登录仍然有效")
		return
	}
	for _, h := range []string{"Content-Type", "X-Content-SHA256", "X-Content-Type-Options"} {
		if v := resp.Header.Get(h); v != "" {
			c.Header(h, v)
		}
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		scError(c, 502, "控制面重定向已被拒绝")
		return
	}
	c.Status(resp.StatusCode)
	limit := int64(8 << 20)
	if method == "GET" && strings.HasPrefix(path, "/v1/artifacts/") && !strings.Contains(path, "/status") {
		limit = 513 << 20
	}
	_, _ = io.Copy(c.Writer, io.LimitReader(resp.Body, limit))
}

func (b *sightCoreBridge) bind(c *gin.Context) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ctx := c.Request.Context()
	id := c.Param("id")
	ch, e := b.uc.GB28181API.ipc.GetChannel(ctx, id)
	if e != nil {
		scError(c, 404, "通道不存在")
		return
	}
	var row sc.Binding
	e = b.store.DB.First(&row, "channel_id = ?", id).Error
	if e == nil {
		if row.DeletedAt != nil {
			scError(c, 409, "通道映射已删除，历史身份不能复用")
			return
		}
		c.JSON(200, row)
		return
	}
	if !errors.Is(e, gorm.ErrRecordNotFound) {
		scError(c, 503, "映射读取失败")
		return
	}
	// 外部源标识用于远端成功、本地提交失败时恢复同一映射，不能随重试生成新身份。
	external := "owl:" + id
	var listing struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	e = b.store.JSON(ctx, "GET", "/v1/sources?external_source_ref="+url.QueryEscape(external), nil, &listing, "", scActor(c))
	if e != nil {
		scError(c, 503, e.Error())
		return
	}
	sourceID := ""
	if len(listing.Items) > 1 {
		scError(c, 409, "远端源映射不唯一，请先核对")
		return
	}
	if len(listing.Items) == 1 {
		sourceID = listing.Items[0].ID
	} else {
		var out struct {
			ID string `json:"id"`
		}
		e = b.store.JSON(ctx, "POST", "/v1/sources", gin.H{"name": ch.Name, "external_source_ref": external, "tags": []string{"owl"}}, &out, "", scActor(c))
		if e != nil {
			scError(c, 503, e.Error())
			return
		}
		sourceID = out.ID
	}
	row = sc.Binding{ChannelID: id, SourceID: sourceID, Revision: 1, Mode: "draft", LegacyEnabled: ch.Ext.EnabledAI}
	if e = b.store.DB.Transaction(func(tx *gorm.DB) error {
		if e := tx.Create(&row).Error; e != nil {
			return e
		}
		return tx.Create(&sc.Audit{Actor: scActor(c), Action: "channel.bind", Resource: id}).Error
	}); e != nil {
		scError(c, 409, "映射提交失败，请刷新后按原通道重试")
		return
	}
	c.JSON(201, row)
}

type scHostPolicy struct {
	NotifyOpen   bool `json:"notify_open"`
	NotifyActive bool `json:"notify_active"`
	NotifyClosed bool `json:"notify_closed"`
	CopyImages   bool `json:"copy_images"`
}

func (b *sightCoreBridge) release(c *gin.Context) {
	var in struct {
		Action              string       `json:"action"`
		BaseRevision        int          `json:"base_revision"`
		DraftRevision       int          `json:"draft_revision"`
		TargetRevision      int          `json:"target_revision"`
		BaseGeneration      int          `json:"base_generation"`
		Policy              scHostPolicy `json:"policy"`
		LegacyIsolated      bool         `json:"legacy_isolated"`
		LegacyIsolationNote string       `json:"legacy_isolation_note"`
	}
	if e := c.ShouldBindJSON(&in); e != nil {
		scError(c, 400, "发布参数格式无效")
		return
	}
	if in.Action != "publish" && in.Action != "disable" && in.Action != "rollback" && in.Action != "delete" && in.Action != "restore_legacy" {
		scError(c, 400, "不支持的发布动作")
		return
	}
	if in.LegacyIsolated && (len(strings.TrimSpace(in.LegacyIsolationNote)) < 6 || len(in.LegacyIsolationNote) > 1000) {
		scError(c, 400, "外部旧服务隔离确认须填写 6～1000 字节说明，记录到审计发布")
		return
	}
	key := c.GetHeader("Idempotency-Key")
	if _, e := uuid.Parse(key); e != nil {
		scError(c, 400, "发布须提供 UUID Idempotency-Key")
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	var old sc.Release
	e := b.store.DB.First(&old, "id = ?", key).Error
	raw, _ := json.Marshal(in)
	if e == nil {
		if old.ChannelID != c.Param("id") || old.Request != string(raw) {
			scError(c, 409, "幂等键已用于其他发布内容")
			return
		}
		c.JSON(202, old)
		return
	}
	if !errors.Is(e, gorm.ErrRecordNotFound) {
		scError(c, 503, "发布记录读取失败")
		return
	}
	var binding sc.Binding
	if e := b.store.DB.First(&binding, "channel_id = ? AND deleted_at IS NULL", c.Param("id")).Error; e != nil {
		scError(c, 404, "通道尚未绑定")
		return
	}
	ch, e := b.uc.GB28181API.ipc.GetChannel(c.Request.Context(), binding.ChannelID)
	if e != nil {
		scError(c, 404, "通道不存在")
		return
	}
	policy, _ := json.Marshal(in.Policy)
	row := sc.Release{ID: key, ChannelID: binding.ChannelID, SourceID: binding.SourceID, Action: in.Action, Request: string(raw), Policy: string(policy), Actor: scActor(c), Status: "pending"}
	// 旧启停和自动恢复共用 taskMu；先持久 fence，再由后台确认旧任务停止和执行远端发布。
	b.uc.AIWebhookAPI.taskMu.Lock()
	defer b.uc.AIWebhookAPI.taskMu.Unlock()
	// 此锁仅保护入库与 fence 提交，不跨停止 RPC，避免旧服务同步回调死锁。
	b.uc.AIWebhookAPI.legacyEventGate.Lock()
	defer b.uc.AIWebhookAPI.legacyEventGate.Unlock()
	e = b.store.DB.Transaction(func(tx *gorm.DB) error {
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&binding, "channel_id = ?", binding.ChannelID).Error; e != nil {
			return e
		}
		var active int64
		if e := tx.Model(&sc.Release{}).Where("channel_id = ? AND status IN ?", binding.ChannelID, []string{"pending", "waiting", "retrying"}).Count(&active).Error; e != nil {
			return e
		}
		if active > 0 {
			return errors.New("此通道已有未完成操作，请先处理原操作")
		}
		if !binding.Fence {
			binding.LegacyEnabled = ch.Ext.EnabledAI
			binding.LegacyStopped = false
		}
		if in.LegacyIsolated {
			binding.LegacyStopped = true
		}
		binding.Fence = true
		binding.Mode = "switching"
		binding.Revision++
		if e := tx.Save(&binding).Error; e != nil {
			return e
		}
		if e := tx.Create(&row).Error; e != nil {
			return e
		}
		return tx.Create(&sc.Audit{Actor: row.Actor, Action: "release." + in.Action, Resource: row.ID}).Error
	})
	if e != nil {
		scError(c, 409, e.Error())
		return
	}
	c.JSON(202, row)
}

// Run 只在 Owl 自身正常启动时执行；本次开发不会启动此循环或远端服务。
func (b *sightCoreBridge) Run(ctx context.Context) {
	if b.initErr != nil {
		return
	}
	b.runLoops(ctx)
}

func (b *sightCoreBridge) renewOne(ctx context.Context, binding sc.Binding, cfg sc.Connection) error {
	ch, e := b.uc.GB28181API.ipc.GetChannel(ctx, binding.ChannelID)
	if e != nil {
		return e
	}
	if !ch.IsOnline {
		return errors.New("通道离线，未续租")
	}
	var source struct {
		AccessRevision  int        `json:"access_revision"`
		AccessExpiresAt *time.Time `json:"access_expires_at"`
	}
	if e = b.store.JSON(ctx, "GET", "/v1/sources/"+binding.SourceID, nil, &source, "", "owl:media-lease"); e != nil {
		return e
	}
	if source.AccessExpiresAt != nil && time.Until(*source.AccessExpiresAt) > time.Duration(cfg.LeaseSeconds/2)*time.Second {
		next := source.AccessExpiresAt.Add(-time.Duration(cfg.LeaseSeconds/2) * time.Second)
		return b.store.DB.Model(&sc.Binding{}).Where("channel_id = ?", binding.ChannelID).Update("next_lease_at", next).Error
	}
	if _, e = (openHost{b.uc}).Start(ctx, binding.ChannelID); e != nil {
		return errors.New("宿主起流未就绪")
	}
	media, e := buildChannelRTSPURL(ctx, b.uc.SMSAPI.smsCore, ch)
	if e != nil {
		return errors.New("媒体节点不可用")
	}
	if !ch.Config.IsAuthDisabled && ch.Config.Session != "" {
		media += "?session=" + url.QueryEscape(ch.Config.Session)
	}
	var out any
	expires := time.Now().UTC().Add(time.Duration(cfg.LeaseSeconds) * time.Second)
	err := b.store.JSON(ctx, "PUT", "/v1/sources/"+binding.SourceID+"/access", gin.H{"base_revision": source.AccessRevision, "url": media, "permanent": false, "expires_at": expires.Format(time.RFC3339), "transport": "tcp", "stream_ref": "default"}, &out, "", "owl:media-lease")
	if err != nil {
		return err
	}
	next := expires.Add(-time.Duration(cfg.LeaseSeconds*2/3) * time.Second)
	return b.store.DB.Model(&sc.Binding{}).Where("channel_id = ?", binding.ChannelID).Update("next_lease_at", next).Error
}
func (b *sightCoreBridge) renew(ctx context.Context, cfg sc.Connection) {
	var rows []sc.Binding
	if e := b.store.DB.Where("deleted_at IS NULL AND fence = ? AND mode IN ? AND (next_lease_at IS NULL OR next_lease_at <= ?)", true, []string{"sightcore", "switching"}, time.Now()).Order("next_lease_at, channel_id").Limit(64).Find(&rows).Error; e != nil {
		return
	}
	jobs := make(chan sc.Binding)
	var workers sync.WaitGroup
	for i := 0; i < 4; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for row := range jobs {
				request, cancel := context.WithTimeout(ctx, time.Duration(min(cfg.RequestTimeoutSeconds+5, max(3, cfg.LeaseSeconds/3)))*time.Second)
				err := b.renewOne(request, row, cfg)
				cancel()
				if err != nil {
					b.store.DB.Model(&sc.Binding{}).Where("channel_id = ?", row.ChannelID).Updates(map[string]any{"last_error": "MEDIA_LEASE_UNAVAILABLE", "next_lease_at": time.Now().Add(5 * time.Second)})
				} else {
					b.store.DB.Model(&sc.Binding{}).Where("channel_id = ?", row.ChannelID).Update("last_error", "")
				}
			}
		}()
	}
loop:
	for _, row := range rows {
		select {
		case jobs <- row:
		case <-ctx.Done():
			break loop
		}
	}
	close(jobs)
	workers.Wait()
}
func (b *sightCoreBridge) advance(ctx context.Context) {
	var rows []sc.Release
	if e := b.store.DB.Where("status IN ?", []string{"pending", "waiting", "retrying"}).Order("created_at").Limit(16).Find(&rows).Error; e != nil {
		return
	}
	for _, row := range rows {
		err := b.advanceOne(ctx, &row)
		if err != nil {
			row.LastError = "RECONCILE_PENDING"
			var remote *sc.RemoteError
			if errors.As(err, &remote) && remote.Status >= 400 && remote.Status < 500 && remote.Status != 429 {
				row.Status = "failed"
				row.LastError = "REMOTE_REQUEST_REJECTED"
			} else if row.Status != "waiting" {
				row.Status = "retrying"
			}
		} else {
			row.LastError = ""
		}
		b.store.DB.Model(&sc.Release{}).Where("id = ? AND status IN ?", row.ID, []string{"pending", "waiting", "retrying"}).Updates(map[string]any{"status": row.Status, "operation_id": row.OperationID, "last_error": row.LastError, "updated_at": time.Now()})
	}
}
func (b *sightCoreBridge) advanceOne(ctx context.Context, row *sc.Release) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	var binding sc.Binding
	if e := b.store.DB.First(&binding, "channel_id = ?", row.ChannelID).Error; e != nil {
		return e
	}
	// advance 的列表可能早于孤儿清理读取；外部动作前先重读持久发布，不能提交已被取代的旧请求。
	var current sc.Release
	if e := b.store.DB.First(&current, "id = ?", row.ID).Error; e != nil {
		return e
	}
	if current.Status != "pending" && current.Status != "waiting" && current.Status != "retrying" {
		row.Status = current.Status
		return nil
	}
	if binding.DeletedAt != nil || (binding.Mode == "orphaned" && row.Actor != "system:channel-deleted") {
		row.Status = "superseded"
		return nil
	}
	*row = current
	if row.OperationID != "" {
		var op struct {
			Status string `json:"status"`
		}
		if e := b.store.JSON(ctx, "GET", "/v1/operations/"+row.OperationID, nil, &op, "", row.Actor); e != nil {
			return e
		}
		if op.Status == "failed" || op.Status == "cancelled" || op.Status == "superseded" {
			row.Status = "failed"
			return nil
		}
		if op.Status != "succeeded" {
			row.Status = "waiting"
			return nil
		}
		if row.Action == "restore_legacy" {
			// 远端 stop 已确认后才能解除 fence，旧历史及录像语义不重写。
			b.uc.AIWebhookAPI.taskMu.Lock()
			defer b.uc.AIWebhookAPI.taskMu.Unlock()
			if _, e := b.uc.GB28181API.ipc.SetAIEnabled(ctx, binding.ChannelID, binding.LegacyEnabled); e != nil {
				return e
			}
			binding.Fence = false
			binding.Mode = "legacy_start_pending"
			binding.LegacyStopped = false
			if e := b.updateReleaseBinding(ctx, row, map[string]any{"fence": false, "mode": "legacy_start_pending", "legacy_stopped": false}); e != nil {
				return e
			}
			if binding.LegacyEnabled {
				ch, e := b.uc.GB28181API.ipc.GetChannel(ctx, binding.ChannelID)
				if e != nil {
					return e
				}
				if _, e = (openHost{b.uc}).Start(ctx, binding.ChannelID); e != nil {
					return e
				}
				if e = b.uc.AIWebhookAPI.startAITask(ctx, b.uc.SMSAPI.smsCore, ch); e != nil {
					return e
				}
			}
			binding.Mode = "legacy"
		} else if row.Action == "delete" {
			now := time.Now()
			binding.DeletedAt = &now
			binding.Mode = "deleted"
		} else if row.Action == "disable" {
			binding.Mode = "stopped"
		} else {
			binding.Mode = "sightcore"
		}
		// 只写本次对账拥有的字段，保留并发续租时间和删除隔离状态。
		changes := map[string]any{"mode": binding.Mode, "revision": gorm.Expr("revision + 1")}
		if row.Action == "delete" {
			changes["deleted_at"] = binding.DeletedAt
		}
		if e := b.updateReleaseBinding(ctx, row, changes); e != nil {
			return e
		}
		row.Status = "succeeded"
		return nil
	}
	if row.Actor != "system:channel-deleted" {
		b.uc.AIWebhookAPI.taskMu.Lock()
		// 不以数据库 enabled=false 推断旧实例已停止；停用 RPC 失败时可能仍有旧负载。
		if !binding.LegacyStopped {
			if e := b.uc.AIWebhookAPI.stopAIDetection(ctx, binding.ChannelID); e != nil {
				b.uc.AIWebhookAPI.taskMu.Unlock()
				return e
			}
			binding.LegacyStopped = true
			if e := b.store.DB.Model(&sc.Binding{}).Where("channel_id = ?", binding.ChannelID).Update("legacy_stopped", true).Error; e != nil {
				b.uc.AIWebhookAPI.taskMu.Unlock()
				return e
			}
		}
		_, e := b.uc.GB28181API.ipc.SetAIEnabled(ctx, binding.ChannelID, false)
		b.uc.AIWebhookAPI.taskMu.Unlock()
		if e != nil {
			return e
		}
	}
	var in map[string]any
	if e := json.Unmarshal([]byte(row.Request), &in); e != nil {
		return e
	}
	var payload any
	action := row.Action
	if action == "publish" || action == "rollback" {
		cfg, e := b.store.Connection(ctx)
		if e != nil {
			return e
		}
		if e = b.renewOne(ctx, binding, cfg); e != nil {
			return e
		}
		payload = gin.H{"base_revision": in["base_revision"], "client_release_ref": row.ID}
		if action == "publish" {
			payload.(gin.H)["draft_revision"] = in["draft_revision"]
		} else {
			payload.(gin.H)["target_revision"] = in["target_revision"]
		}
	} else {
		payload = gin.H{"base_generation": in["base_generation"]}
		if action == "restore_legacy" {
			action = "disable"
		}
	}
	var op struct {
		ID     string `json:"operation_id"`
		Status string `json:"status"`
	}
	if e := b.store.JSON(ctx, "POST", "/v1/sources/"+row.SourceID+"/"+action, payload, &op, row.ID, row.Actor); e != nil {
		return e
	}
	if op.ID == "" {
		return errors.New("远端没有返回持久操作 ID")
	}
	row.OperationID = op.ID
	row.Status = "waiting"
	return nil
}
