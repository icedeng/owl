package api

import (
	"encoding/base64"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestCompactPlayToken(t *testing.T) {
	uc := newTestUsecase()
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	grant := smsPlayGrant{mediaServerID: "local", app: "rtp", stream: "chuwmc6"}
	token, err := uc.newPlayToken(ctx, grant)
	if err != nil {
		t.Fatal(err)
	}
	if len(token) != 58 || !strings.HasPrefix(token, playTokenPrefix) {
		t.Fatalf("unexpected compact token format, length %d", len(token))
	}
	for _, tc := range []struct {
		path string
		want bool
	}{
		{"/_media/local/rtp/chuwmc6.live.flv", true},
		{"/_media/local/rtp/chuwmc6/seg.ts", true},
		{"/_media/local/rtp/another.live.flv", false},
		{"/_media/local/live/chuwmc6.live.flv", false},
		{"/_media/edge/rtp/chuwmc6.live.flv", false},
	} {
		ctx.Request = httptest.NewRequest("GET", tc.path+"?token="+token, nil)
		if err := uc.verifyPlayToken(ctx, tc.path); (err == nil) != tc.want {
			t.Errorf("path %s: want accepted=%v, got %v", tc.path, tc.want, err)
		}
	}
	expired := grant.signPlayToken(testPlaySecret, "", time.Now().Add(-time.Minute))
	if _, err := uc.parsePlayGrant(expired); err == nil {
		t.Error("expired compact token accepted")
	}
	data, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(token, playTokenPrefix))
	if err != nil {
		t.Fatal(err)
	}
	for _, offset := range []int{7, 8, len(data) - 1} {
		changed := append([]byte(nil), data...)
		changed[offset] ^= 1
		if _, err := uc.parsePlayGrant(playTokenPrefix + base64.RawURLEncoding.EncodeToString(changed)); err == nil {
			t.Errorf("altered token accepted at offset %d", offset)
		}
	}
}
