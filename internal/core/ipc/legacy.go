package ipc

import (
	"context"
	"sync"

	"github.com/ixugo/goddd/pkg/reason"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// 仅串行化流配置变更和按需建流，媒体通知本身不能等待建流完成。
var streamChanges sync.Mutex

func LockStreamChanges() func() { streamChanges.Lock(); return streamChanges.Unlock }

// 兼容入口以统一通道为主数据，专用父设备和计数必须和通道一同提交。
func (c Core) CreateLegacyStream(ctx context.Context, ch *Channel) error {
	ch.ID = GenerateChannelID(ch, c.uniqueID)
	ch.DID = getDevicePrefix(ch.Type) + "-legacy"
	return c.store.Channel().Session(ctx, func(tx *gorm.DB) error {
		var parent Device
		if err := tx.Where("id=?", ch.DID).Attrs(Device{ID: ch.DID, DeviceID: ch.DID, Type: ch.Type, Name: "兼容接入 " + ch.Type, IsOnline: true}).FirstOrCreate(&parent).Error; err != nil {
			return err
		}
		if parent.Type != ch.Type || parent.DeviceID != ch.DID {
			return reason.ErrBadRequest.WithMsg("专用父设备冲突")
		}
		if err := tx.Create(ch).Error; err != nil {
			return err
		}
		return tx.Model(&parent).UpdateColumn("channels", gorm.Expr("channels+1")).Error
	})
}
func (c Core) DeleteStream(ctx context.Context, id string) (*Channel, error) {
	var ch Channel
	err := c.store.Channel().Session(ctx, func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND type IN ?", id, []string{TypeRTSP, TypeRTMP}).Take(&ch).Error; err != nil {
			return err
		}
		if err := tx.Delete(&ch).Error; err != nil {
			return err
		}
		if ch.DID == "" {
			return nil
		}
		r := tx.Model(&Device{}).Where("id=? AND channels>0", ch.DID).UpdateColumn("channels", gorm.Expr("channels-1"))
		if r.Error != nil {
			return r.Error
		}
		if r.RowsAffected != 1 {
			return reason.ErrBadRequest.WithMsg("父设备计数不一致")
		}
		return nil
	})
	return &ch, err
}
