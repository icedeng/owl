package api

import (
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/gowvp/owl/internal/core/ipc"
	"github.com/gowvp/owl/internal/core/sms"
	"github.com/gowvp/owl/pkg/zlm"
	"github.com/ixugo/goddd/pkg/reason"
	"github.com/ixugo/goddd/pkg/web"
)

type legacyStreamInput struct {
	Name      *string `json:"name"`
	App       *string `json:"app"`
	Stream    *string `json:"stream"`
	Node      *string `json:"media_server_id"`
	Auth      *bool   `json:"is_auth_enabled"`
	URL       *string `json:"source_url"`
	Timeout   *int    `json:"timeout_s"`
	Transport *int    `json:"transport"`
	Enabled   *bool   `json:"enabled"`
	Audio     *bool   `json:"enabled_audio"`
	Remove    *bool   `json:"enabled_remove_none_reader"`
	Disable   *bool   `json:"enabled_disabled_none_reader"`
}

func registerLegacyRoutes(r gin.IRouter, a IPCAPI, auth gin.HandlerFunc) {
	r.GET("/onvif/devices-discover", auth, func(c *gin.Context) { c.Header("X-Accel-Buffering", "no"); a.discover(c) })
	r.POST("/onvif", auth, web.WrapH(func(c *gin.Context, in *ipc.AddDeviceInput) (any, error) {
		in.Type = ipc.TypeOnvif
		return a.addDevice(c, in)
	}))
	for route, kind := range map[string]string{"/stream_pushs": ipc.TypeRTMP, "/stream_proxys": ipc.TypeRTSP} {
		g := r.Group(route, auth)
		g.GET("", web.WrapH(func(c *gin.Context, in *web.PagerFilter) (any, error) { return a.legacyList(c, in, kind) }))
		write := web.WrapH(func(c *gin.Context, in *legacyStreamInput) (any, error) { return a.legacyWrite(c, in, kind) })
		g.POST("", write)
		if kind == ipc.TypeRTMP {
			g.PUT("/:id", write)
		} else {
			g.PUT("", write)
		}
		g.DELETE("/:id", web.WrapH(func(c *gin.Context, _ *struct{}) (any, error) { return a.legacyWrite(c, &legacyStreamInput{}, kind) }))
	}
}
func (a IPCAPI) legacyItem(c *gin.Context, ch *ipc.Channel) gin.H {
	cfg := ch.Config
	node := channelMediaServerID(ch)
	out := gin.H{"id": ch.ID, "created_at": ch.CreatedAt, "updated_at": ch.UpdatedAt, "name": ch.Name, "app": ch.App, "stream": ch.Stream, "media_server_id": node}
	online := ch.IsOnline && a.uc.SMSAPI.smsCore.IsOnline(node)
	if ch.GetType() == ipc.TypeRTMP {
		a.fillRTMPPushAddr(c, []*ipc.Channel{ch})
		out["server_id"] = ""
		out["status"] = "STOPPED"
		if online {
			out["status"] = "PUSHING"
		}
		out["is_auth_enabled"] = !cfg.IsAuthDisabled
		out["pushed_at"] = cfg.PushedAt
		out["stopped_at"] = cfg.StoppedAt
		out["push_addrs"] = []string{}
		if ch.Config.PushAddr != "" {
			out["push_addrs"] = []string{ch.Config.PushAddr}
		}
	} else {
		out["source_url"] = cfg.SourceURL
		out["timeout_s"] = cfg.TimeoutS
		out["enabled"] = !cfg.LegacyPull || cfg.Enabled
		out["transport"] = 1 - cfg.Transport
		out["stream_key"] = cfg.StreamKey
		out["pulling"] = online && cfg.StreamKey != ""
		out["enabled_audio"] = cfg.EnabledAudio
		out["enabled_remove_none_reader"] = cfg.EnabledRemoveNoneReader
		out["enabled_disabled_none_reader"] = cfg.EnabledDisabledNoneReader
	}
	return out
}
func (a IPCAPI) legacyList(c *gin.Context, in *web.PagerFilter, kind string) (any, error) {
	var all []*ipc.Channel
	db := a.uc.DB.WithContext(c.Request.Context()).Where("type=?", kind)
	if k := c.Query("key"); k != "" {
		pattern := "%" + k + "%"
		db = db.Where("(name LIKE ? OR app LIKE ? OR stream LIKE ? OR id=?)", pattern, pattern, pattern, k)
	}
	order := "created_at DESC,id"
	if in.Sort == "created_at" {
		order = "created_at,id"
	}
	if err := db.Order(order).Find(&all).Error; err != nil {
		return nil, reason.ErrDB.WithMsg("读取流失败")
	}
	page, size := max(1, in.Page), in.Size
	if size < 1 {
		size = 10
	}
	size = min(size, 1000)
	start := min(page-1, len(all)) * size
	items := []gin.H{}
	total := 0
	for _, ch := range all {
		row := a.legacyItem(c, ch)
		match := true
		for _, key := range []string{"status", "app", "stream", "media_server_id", "source_url", "timeout_s", "transport", "enabled", "pulling", "stream_key", "enabled_audio", "enabled_remove_none_reader", "enabled_disabled_none_reader"} {
			if value := c.Query(key); value != "" && fmt.Sprint(row[key]) != value {
				match = false
				break
			}
		}
		if !match {
			continue
		}
		if total >= start && len(items) < size {
			items = append(items, row)
		}
		total++
	}
	return gin.H{"items": items, "total": total}, nil
}

var legacyStreamName = regexp.MustCompile(`^[a-zA-Z0-9_-][a-zA-Z0-9_.-]{0,127}$`)

func setLegacy[T any](p *T, v *T) {
	if v != nil {
		*p = *v
	}
}
func (in *legacyStreamInput) apply(ch *ipc.Channel) error {
	setLegacy(&ch.App, in.App)
	setLegacy(&ch.Stream, in.Stream)
	setLegacy(&ch.Name, in.Name)
	cfg := &ch.Config
	setLegacy(&cfg.MediaServerID, in.Node)
	if !legacyStreamName.MatchString(ch.App) || !legacyStreamName.MatchString(ch.Stream) || strings.EqualFold(ch.App, "rtp") || ch.App == "index" || ch.App == "_media" {
		return reason.ErrBadRequest.WithMsg("无效或保留的应用名、流名")
	}
	if ch.Name == "" {
		ch.Name = ch.App + "/" + ch.Stream
	}
	if cfg.MediaServerID == "" {
		cfg.MediaServerID = sms.DefaultMediaServerID
	}
	if ch.Type == ipc.TypeRTMP {
		if in.Auth != nil {
			cfg.IsAuthDisabled = !*in.Auth
		}
		return nil
	}
	if !cfg.LegacyPull {
		if ch.ID == "" {
			cfg.Transport = 1
		}
		cfg.Enabled = true
	}
	cfg.LegacyPull = true
	setLegacy(&cfg.SourceURL, in.URL)
	setLegacy(&cfg.TimeoutS, in.Timeout)
	setLegacy(&cfg.Enabled, in.Enabled)
	setLegacy(&cfg.EnabledAudio, in.Audio)
	setLegacy(&cfg.EnabledRemoveNoneReader, in.Remove)
	setLegacy(&cfg.EnabledDisabledNoneReader, in.Disable)
	if in.Transport != nil {
		cfg.Transport = 1 - *in.Transport
	}
	if cfg.Transport < 0 || cfg.Transport > 1 || cfg.TimeoutS < 0 || cfg.TimeoutS > 300 {
		return reason.ErrBadRequest.WithMsg("无效的传输方式或超时时间")
	}
	u, err := url.Parse(cfg.SourceURL)
	if err != nil || u.Scheme != "rtsp" || u.Hostname() == "" || u.Fragment != "" {
		return reason.ErrBadRequest.WithMsg("需要有效的 RTSP 地址")
	}
	ips, err := net.LookupIP(u.Hostname())
	if err != nil || len(ips) == 0 {
		return reason.ErrBadRequest.WithMsg("拉流地址无法解析")
	}
	for _, ip := range ips {
		if !ip.IsGlobalUnicast() {
			return reason.ErrBadRequest.WithMsg("禁止访问本机或链路地址")
		}
	}
	return nil
}
func (a IPCAPI) legacyWrite(c *gin.Context, in *legacyStreamInput, kind string) (any, error) {
	unlock := ipc.LockStreamChanges()
	defer unlock()
	ctx := c.Request.Context()
	db := a.uc.DB.WithContext(ctx)
	create := c.Request.Method == "POST"
	del := c.Request.Method == "DELETE"
	ch := ipc.Channel{Type: kind}
	if !create {
		query := db.Where("type=?", kind)
		if id := c.Param("id"); id != "" {
			query = query.Where("id=?", id)
		} else if in.App != nil && in.Stream != nil {
			query = query.Where("app=? AND stream=?", *in.App, *in.Stream)
		} else {
			return nil, reason.ErrBadRequest.WithMsg("需要 app 和 stream")
		}
		var rows []ipc.Channel
		if err := query.Limit(2).Find(&rows).Error; err != nil || len(rows) != 1 {
			return nil, reason.ErrBadRequest.WithMsg("目标不存在或不唯一")
		}
		ch = rows[0]
	}
	before := ch
	if !del {
		if err := in.apply(&ch); err != nil {
			return nil, err
		}
		var n int64
		if err := db.Model(&ipc.Channel{}).Where("id<>? AND ((app=? AND stream=?) OR id=?)", ch.ID, ch.App, ch.Stream, ch.Stream).Count(&n).Error; err != nil || n != 0 {
			return nil, reason.ErrBadRequest.WithMsg("流名冲突")
		}
	}
	release, err := a.lockRequestedMediaNode(ctx, channelMediaServerID(&ch))
	if err != nil {
		return nil, err
	}
	defer release()
	if create {
		if err := a.ipc.CreateLegacyStream(ctx, &ch); err != nil {
			return nil, reason.ErrDB.WithMsg("创建流失败")
		}
		return a.legacyItem(c, &ch), nil
	}
	// 按需拉流。变更源或停用时先关闭原流，失败时保持原配置，下次请求会按原配置拉起。
	changed := ch.Config != before.Config || ch.App != before.App || ch.Stream != before.Stream
	if !del && !changed {
		if err := db.Model(&ch).Where("type=?", kind).Update("name", ch.Name).Error; err != nil {
			return nil, reason.ErrDB.WithMsg("流名称更新失败")
		}
		return a.legacyItem(c, &ch), nil
	}
	if before.IsOnline || before.Config.StreamKey != "" {
		if before.App == "" || before.Stream == "" || strings.EqualFold(before.App, "rtp") {
			return nil, reason.ErrBadRequest.WithMsg("无法安全定位原流")
		}
		core := a.uc.SMSAPI.smsCore
		node, err := core.GetMediaServer(ctx, channelMediaServerID(&before))
		if err != nil {
			return nil, err
		}
		result, err := core.CloseStreams(node, zlm.CloseStreamsRequest{App: before.App, Stream: before.Stream, Vhost: "__defaultVhost__", Force: true})
		if err != nil || result == nil || result.CountClosed < result.CountHit {
			return nil, reason.ErrBadRequest.WithMsg("媒体流未成功关闭")
		}
		ch.Config.StreamKey = ""
		ch.IsOnline = false
		ch.IsPlaying = false
	}
	if del {
		out := a.legacyItem(c, &before)
		if _, err := a.removeStream(c, ch.ID, true); err != nil {
			return nil, err
		}
		return out, nil
	}
	result := db.Model(&ch).Where("type=?", kind).Select("name", "app", "stream", "config", "is_online", "is_playing").Updates(&ch)
	if result.Error != nil || result.RowsAffected != 1 {
		return nil, reason.ErrDB.WithMsg("更新流失败")
	}
	return a.legacyItem(c, &ch), nil
}
