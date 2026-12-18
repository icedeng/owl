package api

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	sc "github.com/gowvp/owl/internal/core/sightcore"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// 相互独立的有界循环，慢图片下载或事件接收不能拖住媒体租约和停止命令。
func (b *sightCoreBridge) runLoops(ctx context.Context) {
	var workers sync.WaitGroup
	for _, job := range []struct {
		interval time.Duration
		run      func(context.Context, sc.Connection)
	}{
		{2 * time.Second, func(c context.Context, _ sc.Connection) { b.advance(c) }},
		{2 * time.Second, b.renew},
		{3 * time.Second, func(c context.Context, _ sc.Connection) { b.pullEvents(c) }},
		{3 * time.Second, func(c context.Context, _ sc.Connection) { b.copyEvidence(c) }},
		{15 * time.Second, func(c context.Context, _ sc.Connection) { b.removeOrphans(c) }},
	} {
		workers.Add(1)
		go func() {
			defer workers.Done()
			tick := time.NewTicker(job.interval)
			defer tick.Stop()
			for {
				cfg, err := b.store.Connection(ctx)
				if err == nil && cfg.Enabled {
					job.run(ctx, cfg)
				}
				select {
				case <-ctx.Done():
					return
				case <-tick.C:
				}
			}
		}()
	}
	workers.Wait()
}

// 宿主物理删除通道后先停止续租并持久隔离，再用相同操作 ID 清理远端源。
// 查询只认数据库确实不存在，不把通道离线或网络异常误当删除。
func (b *sightCoreBridge) removeOrphans(ctx context.Context) {
	var rows []sc.Binding
	if err := b.store.DB.WithContext(ctx).Where("deleted_at IS NULL AND NOT EXISTS (SELECT 1 FROM channels WHERE channels.id = sightcore_bindings.channel_id)").Order("channel_id").Limit(64).Find(&rows).Error; err != nil {
		return
	}
	for _, row := range rows {
		if ctx.Err() != nil {
			return
		}
		if err := b.removeOneOrphan(ctx, row); err != nil {
			b.store.DB.Model(&sc.Binding{}).Where("channel_id = ?", row.ChannelID).Update("last_error", "CHANNEL_DELETE_CLEANUP_PENDING")
		}
	}
}
func (b *sightCoreBridge) removeOneOrphan(ctx context.Context, binding sc.Binding) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.uc.AIWebhookAPI.legacyEventGate.Lock()
	err := b.store.DB.WithContext(ctx).Model(&sc.Binding{}).Where("channel_id = ? AND deleted_at IS NULL", binding.ChannelID).Updates(map[string]any{"fence": true, "mode": "orphaned"}).Error
	b.uc.AIWebhookAPI.legacyEventGate.Unlock()
	if err != nil {
		return err
	}
	key := uuid.NewSHA1(uuid.NameSpaceOID, []byte("sightcore:channel-deleted:"+binding.SourceID)).String()
	var existing sc.Release
	err = b.store.DB.First(&existing, "id = ?", key).Error
	if err == nil {
		return nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	var source struct {
		Generation int64      `json:"run_generation"`
		DeletedAt  *time.Time `json:"deleted_at"`
	}
	if err = b.store.JSON(ctx, "GET", "/v1/sources/"+binding.SourceID, nil, &source, "", "system:channel-deleted"); err != nil {
		var remote *sc.RemoteError
		if !errors.As(err, &remote) || remote.Status != 404 {
			return err
		}
		var tombstone struct {
			DeletedAt *time.Time `json:"deleted_at"`
		}
		if err = b.store.JSON(ctx, "GET", "/v1/sources/"+binding.SourceID+"/tombstone", nil, &tombstone, "", "system:channel-deleted"); err != nil {
			return err
		}
		if tombstone.DeletedAt == nil {
			return errors.New("远端视频源消失但没有删除墓碑")
		}
		return b.store.DB.Model(&sc.Binding{}).Where("channel_id = ?", binding.ChannelID).Updates(map[string]any{"deleted_at": time.Now(), "mode": "deleted", "last_error": ""}).Error
	}
	request, _ := json.Marshal(map[string]any{"base_generation": source.Generation})
	return b.store.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&binding, "channel_id = ?", binding.ChannelID).Error; err != nil {
			return err
		}
		var count int64
		if err := tx.Table("channels").Where("id = ?", binding.ChannelID).Count(&count).Error; err != nil {
			return err
		}
		if count != 0 {
			return errors.New("通道已恢复，拒绝删除远端源，请人工检查映射")
		}
		if err := tx.Model(&sc.Release{}).Where("channel_id = ? AND status IN ?", binding.ChannelID, []string{"pending", "waiting", "retrying"}).Update("status", "superseded").Error; err != nil {
			return err
		}
		release := sc.Release{ID: key, ChannelID: binding.ChannelID, SourceID: binding.SourceID, Action: "delete", Request: string(request), Policy: "{}", Actor: "system:channel-deleted", Status: "pending"}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&release).Error; err != nil {
			return err
		}
		return tx.Create(&sc.Audit{Actor: release.Actor, Action: "channel.delete_cleanup", Resource: binding.ChannelID}).Error
	})
}

// 只读迁移预览不发布、不推断旧模型或像素坐标可直接兼容。
func (b *sightCoreBridge) migrationPreview(c *gin.Context) {
	ctx := c.Request.Context()
	var binding sc.Binding
	if err := b.store.DB.WithContext(ctx).First(&binding, "channel_id = ? AND deleted_at IS NULL", c.Param("id")).Error; err != nil {
		scError(c, 404, "宿主映射不存在")
		return
	}
	ch, err := b.uc.GB28181API.ipc.GetChannel(ctx, binding.ChannelID)
	if err != nil {
		scError(c, 404, "通道不存在")
		return
	}
	var current any
	if err = b.store.JSON(ctx, "GET", "/v1/sources/"+binding.SourceID+"/config", nil, &current, "", scActor(c)); err != nil {
		scError(c, 503, "新平台配置暂不可读取")
		return
	}
	interval := ch.Ext.AnalysisInterval
	intervalSource := "channel"
	if interval <= 0 {
		interval = b.uc.Conf.Server.AI.AnalysisInterval
		intervalSource = "legacy_global_default"
	}
	if interval <= 0 {
		interval = 5
		intervalSource = "legacy_builtin_default"
	}
	c.JSON(200, gin.H{
		"channel_id": binding.ChannelID, "source_id": binding.SourceID, "binding": binding,
		"legacy":    gin.H{"enabled": ch.Ext.EnabledAI, "analysis_interval_seconds": interval, "interval_source": intervalSource, "alert_cooldown_seconds": b.uc.Conf.Server.AI.AlertCooldownSeconds, "threshold": 0.75, "zones": ch.Ext.Zones, "record_mode": ch.Ext.RecordMode},
		"sightcore": current, "automatic_publish": false,
		"warnings": []string{"旧模型未固定不可变摘要，须明确选择并验证新模型与目标编码", "旧区域坐标与视场未经确认；请在任务页按当前原图重画或校对，禁止盲目按比例迁移", "录像配置归 Owl；首版只接入图片事件，不把旧 AI 触发录像模式当作已迁移能力", "草稿/预览不切正式告警；正式发布先隔离并确认停止旧任务，回退须确认新任务停止"},
	})
}

// 完成旧发布前重新核对持久状态；已被通道删除流程接管的发布不能复活映射。
func (b *sightCoreBridge) updateReleaseBinding(ctx context.Context, release *sc.Release, changes map[string]any) error {
	return b.store.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var binding sc.Binding
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&binding, "channel_id = ?", release.ChannelID).Error; err != nil {
			return err
		}
		var current sc.Release
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&current, "id = ?", release.ID).Error; err != nil {
			return err
		}
		if current.Status != "pending" && current.Status != "waiting" && current.Status != "retrying" {
			return errors.New("发布已被后续操作取代")
		}
		if binding.DeletedAt != nil || (binding.Mode == "orphaned" && release.Actor != "system:channel-deleted") {
			return errors.New("通道已删除，拒绝旧发布覆盖隔离状态")
		}
		return tx.Model(&sc.Binding{}).Where("channel_id = ?", binding.ChannelID).Updates(changes).Error
	})
}
