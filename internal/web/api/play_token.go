package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/ixugo/goddd/pkg/web"
)

const (
	playTokenPrefix = "p1."
	playTokenTagLen = 16
)

var errInvalidPlayToken = errors.New("无效的播放 token")

func (g smsPlayGrant) validBinding() bool {
	return (g.app == "" || smsPlaySegment(g.app)) && smsPlaySegment(g.stream) && smsPlaySegment(g.mediaServerID)
}

func (uc *Usecase) newPlayToken(c *gin.Context, grant smsPlayGrant) (string, error) {
	if !grant.validBinding() {
		return "", errInvalidPlayToken
	}
	// 已通过鉴权的请求沿用当时的会话代次，避免改密过程中签出新代次的凭据。
	_, version := uc.sessionSnapshot()
	if value, ok := c.Get(sessionVersionClaim); ok {
		version, ok = value.(string)
		if !ok {
			return "", errInvalidPlayToken
		}
	}
	return grant.signPlayToken(uc.Conf.Server.HTTP.JwtSecret, version, resourceExpiry(c, 42*time.Hour)), nil
}

// 授权字段均为单个路径段，可以用斜线无歧义地分隔，包括 Lalmax 的空 app。
func (g smsPlayGrant) signPlayToken(secret, version string, expires time.Time) string {
	body := binary.BigEndian.AppendUint64(nil, uint64(expires.Unix()))
	body = append(body, g.mediaServerID+"/"+g.app+"/"+g.stream...)
	tag := playTokenTag(secret, version, body)
	return playTokenPrefix + base64.RawURLEncoding.EncodeToString(append(body, tag...))
}

func playTokenTag(secret, version string, body []byte) []byte {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("gowvp/play/p1\x00"))
	mac.Write([]byte(version))
	mac.Write([]byte{0})
	mac.Write(body)
	return mac.Sum(nil)[:playTokenTagLen]
}

func (uc *Usecase) parsePlayGrant(token string) (smsPlayGrant, error) {
	encoded, compact := strings.CutPrefix(token, playTokenPrefix)
	if !compact {
		// 兼容升级前已签发且仍在有效期内的播放链接。
		claims, err := web.ParseToken(token, uc.Conf.Server.HTTP.JwtSecret+"_play")
		if err != nil || !uc.validPlaySession(claims) {
			return smsPlayGrant{}, errInvalidPlayToken
		}
		app, hasApp := claims.Data["app"].(string)
		stream, _ := claims.Data["stream"].(string)
		mediaServerID, _ := claims.Data["media_server_id"].(string)
		grant := smsPlayGrant{app: app, stream: stream, mediaServerID: mediaServerID, token: token}
		if !hasApp || !grant.validBinding() {
			return smsPlayGrant{}, errInvalidPlayToken
		}
		return grant, nil
	}
	data, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil || len(data) < 8+playTokenTagLen || strings.ContainsAny(encoded, "\r\n") {
		return smsPlayGrant{}, errInvalidPlayToken
	}
	body, tag := data[:len(data)-playTokenTagLen], data[len(data)-playTokenTagLen:]
	_, version := uc.sessionSnapshot()
	if !hmac.Equal(tag, playTokenTag(uc.Conf.Server.HTTP.JwtSecret, version, body)) ||
		int64(binary.BigEndian.Uint64(body)) <= time.Now().Unix() {
		return smsPlayGrant{}, errInvalidPlayToken
	}
	node, rest, _ := strings.Cut(string(body[8:]), "/")
	app, stream, ok := strings.Cut(rest, "/")
	grant := smsPlayGrant{app: app, stream: stream, mediaServerID: node, token: token}
	if !ok || !grant.validBinding() {
		return smsPlayGrant{}, errInvalidPlayToken
	}
	return grant, nil
}
