package rtspadapter

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/gowvp/owl/internal/core/ipc"
	"github.com/gowvp/owl/internal/core/sms"
	"github.com/gowvp/owl/pkg/zlm"
)

var _ ipc.Protocoler = (*Adapter)(nil)

// Adapter RTSP 协议适配器
// 处理 RTSP 拉流的状态管理
type Adapter struct {
	ipcCore ipc.Core
	smsCore sms.Core
}

// DeleteDevice implements ipc.Protocoler.
func (a *Adapter) DeleteDevice(ctx context.Context, device *ipc.Device) error {
	return nil
}

func NewAdapter(ipcCore ipc.Core, smsCore sms.Core) *Adapter {
	return &Adapter{
		ipcCore: ipcCore,
		smsCore: smsCore,
	}
}

// InitDevice implements ipc.Protocoler.
func (a *Adapter) InitDevice(ctx context.Context, device *ipc.Device) error {
	return nil
}

// OnStreamChanged implements ipc.Protocoler.
// RTSP 拉流断开时更新通道状态（IsOnline=false, IsPlaying=false）
func (a *Adapter) OnStreamChanged(ctx context.Context, app, stream string) error {
	return a.OnStreamChangedOnMediaServer(ctx, "", app, stream)
}
func (a *Adapter) OnStreamChangedOnMediaServer(ctx context.Context, node, app, stream string) error {
	ch, err := a.ipcCore.GetChannelByAppStreamOrID(ctx, app, stream)
	if err != nil {
		return err
	}
	if !matches(ch, node, app, stream) {
		return fmt.Errorf("拉流通道不匹配")
	}
	_, err = a.ipcCore.UpdateChannelConfigAndOnline(ctx, ch.ID, false, func(cfg *ipc.StreamConfig) { cfg.StreamKey = "" })
	return err
}
func matches(ch *ipc.Channel, node, app, stream string) bool {
	actual := ch.Config.MediaServerID
	if actual == "" {
		actual = sms.DefaultMediaServerID
	}
	if ch.GetType() != ipc.TypeRTSP || node != "" && node != actual {
		return false
	}
	if !ch.Config.LegacyPull && ch.ID == stream {
		return true
	}
	return ch.App == app && ch.Stream == stream
}
func (a *Adapter) OnStreamNotFound(ctx context.Context, app, stream string) error {
	return a.OnStreamNotFoundOnMediaServer(ctx, "", app, stream)
}
func (a *Adapter) OnStreamNotFoundOnMediaServer(ctx context.Context, node, app, stream string) error {
	unlock := ipc.LockStreamChanges()
	defer unlock()
	ch, err := a.ipcCore.GetChannelByAppStreamOrID(ctx, app, stream)
	if err != nil {
		return err
	}
	if !matches(ch, node, app, stream) || ch.Config.LegacyPull && !ch.Config.Enabled {
		return fmt.Errorf("拉流通道未启用或节点不匹配")
	}
	app, stream = ch.App, ch.Stream
	node = ch.Config.MediaServerID
	if node == "" {
		node = sms.DefaultMediaServerID
	}
	svr, err := a.smsCore.GetMediaServer(ctx, node)
	if err != nil {
		return err
	}
	if svr.Disabled {
		return fmt.Errorf("节点已禁用")
	}
	resp, err := a.smsCore.CreateStreamProxy(svr, sms.AddStreamProxyRequest{App: app, Stream: stream, URL: ch.Config.SourceURL, RTPType: ch.Config.Transport, TimeoutSec: float32(ch.Config.TimeoutS)})
	if err != nil || resp == nil || resp.Data.Key == "" {
		return fmt.Errorf("媒体节点拉流失败")
	}
	_, err = a.ipcCore.UpdateChannelConfigAndOnline(ctx, ch.ID, true, func(cfg *ipc.StreamConfig) { cfg.StreamKey = resp.Data.Key })
	if err != nil {
		if _, closeErr := a.smsCore.CloseStreams(svr, zlm.CloseStreamsRequest{App: app, Stream: stream, Vhost: "__defaultVhost__", Force: true}); closeErr != nil {
			slog.ErrorContext(ctx, "拉流失败后释放资源异常", "channel", ch.ID)
		}
	}
	return err
}

// QueryCatalog implements ipc.Protocoler.
func (a *Adapter) QueryCatalog(ctx context.Context, device *ipc.Device) error {
	return nil
}

// StartPlay implements ipc.Protocoler.
func (a *Adapter) StartPlay(ctx context.Context, device *ipc.Device, channel *ipc.Channel) (*ipc.PlayResponse, error) {
	return nil, nil
}

// StopPlay implements ipc.Protocoler.
func (a *Adapter) StopPlay(ctx context.Context, device *ipc.Device, channel *ipc.Channel) error {
	return nil
}

// ValidateDevice implements ipc.Protocoler.
func (a *Adapter) ValidateDevice(ctx context.Context, device *ipc.Device) error {
	return nil
}
