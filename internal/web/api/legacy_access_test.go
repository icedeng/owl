package api

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v4"
	"github.com/gowvp/owl/internal/conf"
	"github.com/gowvp/owl/internal/core/ipc"
	"github.com/ixugo/goddd/pkg/web"
)

func TestLegacyAccessBoundaries(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	cfg := &conf.Bootstrap{AdminSessionVersion: "initial", LegacyAPI: conf.LegacyAPI{Enabled: true, SessionBridge: true, InitialVersion: "initial", CutoverUnix: now.Unix()}}
	cfg.Server.Username = "test"
	cfg.Server.HTTP.JwtSecret = "test-only signing secret"
	uc := &Usecase{Conf: cfg}
	r := gin.New()
	auth := authMiddleware(cfg.Server.HTTP.JwtSecret, "", uc.validAdminSession, uc.compatibleAccess)
	for _, path := range []string{"/devices", "/media_servers", "/captures/:capture_id/image"} {
		r.GET(path, auth, func(c *gin.Context) {
			if !c.GetTime("legacyDeadline").IsZero() && resourceExpiry(c, time.Hour).After(now.Add(time.Minute)) {
				t.Error("派生授权超过旧令牌有效期")
			}
			c.Status(204)
		})
	}
	check := func(path, token string, want int) {
		t.Helper()
		req := httptest.NewRequest("GET", path, nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != want {
			t.Errorf("status=%d want=%d", w.Code, want)
		}
	}
	claims := web.Claims{Data: web.NewClaimsData().SetUsername("test"), RegisteredClaims: jwt.RegisteredClaims{Issuer: "xx@golang.space", IssuedAt: jwt.NewNumericDate(now.Add(-time.Hour)), ExpiresAt: jwt.NewNumericDate(now.Add(time.Minute))}}
	sign := func(method jwt.SigningMethod) string {
		v, e := jwt.NewWithClaims(method, claims).SignedString([]byte(cfg.Server.HTTP.JwtSecret))
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	valid := sign(jwt.SigningMethodHS256)
	check("/devices", valid, 204)
	check("/media_servers", valid, 401)
	check("/devices", sign(jwt.SigningMethodHS512), 401)
	cfg.LegacyAPI.CutoverUnix = now.Add(-2 * time.Hour).Unix()
	check("/devices", valid, 401)
	cfg.LegacyAPI.CutoverUnix = now.Unix()
	claims.Data[sessionVersionClaim] = "revoked"
	check("/devices", sign(jwt.SigningMethodHS256), 401)
	img := uc.imageToken("a", "initial", now.Add(time.Minute).Unix())
	check("/captures/a/image?token="+img, "", 204)
	check("/captures/b/image?token="+img, "", 401)
	check("/devices?token="+img, "", 401)
	cfg.AdminSessionVersion = "changed"
	check("/devices", valid, 401)
	check("/captures/a/image?token="+img, "", 401)
}

func TestLegacyInputMapping(t *testing.T) {
	var in updateSIPInput
	if err := json.Unmarshal([]byte(`{"host":"example.org","port":15060}`), &in); err != nil {
		t.Fatal(err)
	}
	got := mergeSIPUpdate(conf.SIP{EnableTLS: true, StrictSourceCheck: true, Password: "existing"}, &in)
	if !got.EnableTLS || !got.StrictSourceCheck || got.Port != 15060 || got.Password != "existing" {
		t.Fatal("旧表单覆盖了未传字段")
	}
	ch := ipc.Channel{Type: ipc.TypeRTSP, App: "pull", Stream: "demo"}
	patch := legacyStreamInput{Transport: new(0), URL: new("rtsp://192.0.2.1/demo"), Enabled: new(false)}
	if err := patch.apply(&ch); err != nil || ch.Config.Transport != 1 || !ch.Config.LegacyPull || ch.Config.Enabled {
		t.Fatal("拉流开关或 UDP 映射错误")
	}
	ch.Type = ipc.TypeRTMP
	patch = legacyStreamInput{Auth: new(false)}
	if err := patch.apply(&ch); err != nil || !ch.Config.IsAuthDisabled {
		t.Fatal("推流鉴权映射错误")
	}
}
