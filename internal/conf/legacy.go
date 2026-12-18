package conf

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// LegacyAPI 仅对显式启用的旧站点生效。授权使用直连对端地址，不信任转发头。
type LegacyAPI struct {
	Enabled, WebRedirects, SessionBridge, FixedMedia, EventRead bool
	PublicURL                                                   string
	CutoverUnix                                                 int64
	InitialVersion                                              string `json:"-"`
	RTCPort, PublicRTSP, PublicRTMP                             int
	RTPRange                                                    string
	Grants                                                      []LegacyGrant
}
type LegacyGrant struct {
	Peer, Channel, Node, Protocol string
	EventID                       int64
}

func (l LegacyAPI) validate() error {
	if !l.Enabled {
		return nil
	}
	if l.SessionBridge && (l.InitialVersion == "" || l.CutoverUnix <= 0) {
		return fmt.Errorf("旧会话缺少固定切换时间或初始版本")
	}
	if l.PublicURL != "" {
		u, err := url.Parse(l.PublicURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return fmt.Errorf("无效的旧站点外部地址")
		}
	}
	for _, p := range []int{l.RTCPort, l.PublicRTSP, l.PublicRTMP} {
		if p < 0 || p > 65535 {
			return fmt.Errorf("无效的媒体端口")
		}
	}
	if l.RTCPort != 0 || l.RTPRange != "" {
		a, b, _ := strings.Cut(l.RTPRange, "-")
		lo, e := strconv.Atoi(a)
		hi, f := strconv.Atoi(b)
		if e != nil || f != nil || lo < 1 || hi > 65535 || lo >= hi || l.RTCPort == 0 || l.RTCPort >= lo && l.RTCPort <= hi {
			return fmt.Errorf("RTC 和 RTP 端口必须独立且有效")
		}
	}
	for _, g := range l.Grants {
		if net.ParseIP(g.Peer) == nil || g.Channel == "" {
			return fmt.Errorf("兼容授权缺少对端或通道")
		}
		switch g.Protocol {
		case "event":
			if g.EventID <= 0 {
				return fmt.Errorf("缺少事件 ID")
			}
		case "flv", "ws-flv", "hls", "webrtc":
			if g.Node == "" {
				return fmt.Errorf("缺少节点 ID")
			}
		default:
			return fmt.Errorf("不支持的旧协议")
		}
	}
	return nil
}
