package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v4"
	"github.com/gowvp/owl/internal/core/ipc"
	"github.com/gowvp/owl/internal/core/sms"
	"github.com/ixugo/goddd/pkg/web"
)

func directPeer(c *gin.Context) string {
	host, _, _ := net.SplitHostPort(c.Request.RemoteAddr)
	return host
}

// 维护标记仅由宿主机创建或移除，受控验收从容器回环执行。
func (uc *Usecase) legacyEntry(c *gin.Context) {
	p := c.Request.URL.Path
	if c.Request.Method == "GET" && uc.Conf.LegacyAPI.WebRedirects {
		target := map[string]string{"/web/devices": "devices", "/web/gb/sip": "sip-settings"}[p]
		if target != "" {
			c.Redirect(302, "/web/#/"+target)
			c.Abort()
			return
		}
	}
	readOnly := c.Request.Method == "GET" || c.Request.Method == "HEAD" || c.Request.Method == "OPTIONS"
	playback := c.FullPath() == "/channels/:id/play" || strings.HasPrefix(p, "/proxy/sms/")
	callback := strings.HasPrefix(p, "/gb28181/snapshot") || strings.HasPrefix(p, "/webhook/on_")
	if !readOnly && !playback && !callback && p != "/login" && !net.ParseIP(directPeer(c)).IsLoopback() {
		if _, err := os.Stat(filepath.Join(uc.Conf.ConfigDir, "maintenance.lock")); !os.IsNotExist(err) {
			c.AbortWithStatusJSON(503, gin.H{"msg": "升级维护中，请稍后重试"})
			return
		}
	}
	c.Next()
}

func resourceExpiry(c *gin.Context, ttl time.Duration) time.Time {
	exp := time.Now().Add(ttl)
	if end := c.GetTime("legacyDeadline"); !end.IsZero() && end.Before(exp) {
		return end
	}
	return exp
}

func (uc *Usecase) compatibleAccess(c *gin.Context) bool {
	l := uc.Conf.LegacyAPI
	q, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil || len(q["token"]) > 1 {
		return false
	}
	auth := c.GetHeader("Authorization")
	route := c.Request.Method + " " + c.FullPath()
	if route == "GET /captures/:capture_id/image" && auth == "" && strings.HasPrefix(q.Get("token"), "img1.") {
		_, version := uc.sessionSnapshot()
		token := q.Get("token")
		parts := strings.Split(token, ".")
		if len(parts) != 3 {
			return false
		}
		exp, e := strconv.ParseInt(parts[1], 10, 64)
		return e == nil && exp > time.Now().Unix() && hmac.Equal([]byte(token), []byte(uc.imageToken(c.Param("capture_id"), version, exp)))
	}
	if !l.Enabled {
		return false
	}
	if l.EventRead && auth == "" && !q.Has("token") && (route == "GET /events/:id" || route == "GET /events/image/*path") {
		for _, g := range l.Grants {
			if g.Protocol != "event" || g.Peer != directPeer(c) {
				continue
			}
			db := uc.DB.WithContext(c.Request.Context()).Table("events").Where("id=? AND cid=?", g.EventID, g.Channel)
			if route == "GET /events/:id" {
				if strconv.FormatInt(g.EventID, 10) != c.Param("id") {
					continue
				}
			} else {
				path := c.Param("path")
				if !smsPlayPath(path) {
					return false
				}
				db = db.Where("image_path=?", strings.TrimPrefix(path, "/"))
			}
			var count int64
			if db.Count(&count).Error == nil && count == 1 {
				return true
			}
		}
	}
	if !l.SessionBridge {
		return false
	}
	switch route {
	case "GET /devices", "GET /devices/:id", "GET /devices/channels", "GET /channels", "GET /channels/:id/snapshot", "POST /channels/:id/play", "POST /channels/:id/snapshot", "POST /channels/:id/ptz":
	default:
		return false
	}
	if auth == "" && route == "GET /channels/:id/snapshot" {
		auth = q.Get("token")
	} else if !strings.HasPrefix(auth, "Bearer ") {
		return false
	}
	var claims web.Claims
	_, err = jwt.ParseWithClaims(strings.TrimPrefix(auth, "Bearer "), &claims, func(*jwt.Token) (any, error) { return []byte(uc.Conf.Server.HTTP.JwtSecret), nil }, jwt.WithValidMethods([]string{"HS256"}))
	name, version := uc.sessionSnapshot()
	now := time.Now().Unix()
	if err != nil || version == "" || version != l.InitialVersion || name == "" || len(claims.Data) != 1 || claims.Data[web.KeyUsername] != name || claims.Issuer != "xx@golang.space" || claims.IssuedAt == nil || claims.ExpiresAt == nil {
		return false
	}
	iat, exp := claims.IssuedAt.Unix(), claims.ExpiresAt.Unix()
	if iat > l.CutoverUnix || now < l.CutoverUnix || exp <= now || exp <= iat || exp-iat > 72*3600 {
		return false
	}
	c.Set(web.KeyTokenString, auth)
	c.Set(web.KeyUsername, name)
	c.Set(sessionVersionClaim, version)
	c.Set("legacyDeadline", time.Unix(exp, 0))
	return true
}

func (uc *Usecase) imageToken(id, version string, expiry int64) string {
	exp := strconv.FormatInt(expiry, 10)
	mac := hmac.New(sha256.New, []byte(uc.Conf.Server.HTTP.JwtSecret))
	mac.Write([]byte("owl-image\x00" + version + "\x00" + id + "\x00" + exp))
	return "img1." + exp + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}
func (a IPCAPI) imageLink(c *gin.Context, id string) string {
	prefix := web.GetBaseURL(c.Request)
	l := a.uc.Conf.LegacyAPI
	if l.Enabled && l.PublicURL != "" {
		prefix = l.PublicURL
	} else if value := c.GetHeader("X-Forwarded-Prefix"); value != "" {
		prefix = value
	}
	_, version := a.uc.sessionSnapshot()
	if v, ok := c.Get(sessionVersionClaim); ok {
		version, _ = v.(string)
	}
	token := a.uc.imageToken(id, version, resourceExpiry(c, 15*time.Minute).Unix())
	return strings.TrimRight(prefix, "/") + "/captures/" + url.PathEscape(id) + "/image?token=" + url.QueryEscape(token)
}

func (uc *Usecase) fixedAddresses(c *gin.Context, ch *ipc.Channel, node string, item *sms.StreamLiveAddr) {
	l := uc.Conf.LegacyAPI
	if !l.Enabled || !l.FixedMedia {
		return
	}
	for _, g := range l.Grants {
		if g.Channel != ch.ID || g.Node != node || g.Peer != directPeer(c) {
			continue
		}
		link := map[string]*string{"flv": &item.FLV, "ws-flv": &item.WSFLV, "hls": &item.HLS, "webrtc": &item.WebRTC}[g.Protocol]
		if link == nil {
			continue
		}
		u, err := url.Parse(*link)
		if err != nil {
			continue
		}
		q := u.Query()
		q.Del("token")
		u.RawQuery = q.Encode()
		u.Path = strings.Replace(u.Path, "/proxy/sms/"+sms.MediaServerProxyRoute(node)+"/", "/proxy/sms/", 1)
		*link = u.String()
	}
}

// 仅把精确授权的旧资源路径交给原有节点、流和协议校验。显式无效票据不回退。
func (uc *Usecase) fixedMediaPath(c *gin.Context, p string) string {
	q, e := smsPlayQuery(c.Request.URL.RawQuery)
	if e != nil || q.Has("token") || c.GetHeader("Authorization") != "" || !smsPlayPath(p) {
		return p
	}
	protocol := "hls"
	if p == "/index/api/webrtc" {
		protocol = "webrtc"
	} else if strings.HasSuffix(p, ".live.flv") {
		protocol = "flv"
		if strings.EqualFold(c.GetHeader("Upgrade"), "websocket") {
			protocol = "ws-flv"
		}
	}
	var grant smsPlayGrant
	for _, g := range uc.Conf.LegacyAPI.Grants {
		if g.Peer != directPeer(c) || g.Protocol != protocol {
			continue
		}
		ch, err := uc.GB28181API.ipc.GetChannel(c.Request.Context(), g.Channel)
		if err != nil || channelMediaServerID(ch) != g.Node {
			continue
		}
		app, stream := ch.App, ch.Stream
		switch ch.GetType() {
		case ipc.TypeGB28181:
			app, stream = "rtp", ch.ID
		case ipc.TypeOnvif:
			app, stream = "live", ch.ID
		default:
			var n int64
			if uc.DB.WithContext(c.Request.Context()).Model(&ipc.Channel{}).Where("app=? AND stream=?", app, stream).Count(&n).Error != nil || n != 1 {
				continue
			}
		}
		candidate := smsPlayGrant{app: app, stream: stream, mediaServerID: g.Node}
		if !candidate.validBinding() || candidate.authorize(c.Request.Method, p, c.Request.URL.RawQuery, sms.ProtocolZLMediaKit) != nil {
			continue
		}
		if grant.mediaServerID != "" {
			return p
		}
		grant = candidate
	}
	if grant.mediaServerID == "" {
		return p
	}
	_, v := uc.sessionSnapshot()
	q.Set("token", grant.signPlayToken(uc.Conf.Server.HTTP.JwtSecret, v, time.Now().Add(5*time.Minute)))
	c.Request.URL.RawQuery = q.Encode()
	return "/" + sms.MediaServerProxyRoute(grant.mediaServerID) + p
}
