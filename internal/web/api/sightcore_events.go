package api

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gowvp/owl/internal/core/event"
	op "github.com/gowvp/owl/internal/core/openplatform"
	sc "github.com/gowvp/owl/internal/core/sightcore"
	"github.com/ixugo/goddd/pkg/system"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func (b *sightCoreBridge) importEvent(raw []byte) error {
	// 复用宿主已有持久通知 outbox；表结构不完整则拒绝 ACK，绝不改用可能丢弃的内存队列。
	notify := func(tx *gorm.DB, id int64, kind string) error {
		if e := op.CheckNotificationSchema(tx); e != nil {
			return errors.New("宿主通知 outbox 尚未迁移")
		}
		return (&op.Service{DB: tx}).EnqueueEventChange(tx, id, kind)
	}
	return b.store.Ingest(raw, notify)
}
func (b *sightCoreBridge) mountEvents(r *gin.Engine) {
	r.POST("/integrations/sightcore/events", b.ready, b.callback)
	g := r.Group("/admin/sightcore", strictOpenAdmin(b.uc), b.ready)
	g.GET("/sync", func(c *gin.Context) {
		var row sc.SyncState
		e := b.store.DB.First(&row, 1).Error
		if errors.Is(e, gorm.ErrRecordNotFound) {
			row = sc.SyncState{ID: 1, Status: "not_started"}
		} else if e != nil {
			scError(c, 503, "同步状态读取失败")
			return
		}
		c.JSON(200, row)
	})
	g.GET("/evidence", func(c *gin.Context) {
		var rows []sc.Evidence
		if e := b.store.DB.Order("updated_at DESC").Limit(100).Find(&rows).Error; e != nil {
			scError(c, 503, "转存状态读取失败")
			return
		}
		c.JSON(200, gin.H{"items": rows})
	})
}
func (b *sightCoreBridge) callback(c *gin.Context) {
	key, e := b.store.CallbackKey(c.Request.Context())
	if e != nil || len(key) < 32 {
		scError(c, 503, "签名回调密钥尚未配置")
		return
	}
	for _, name := range []string{"X-SightCore-Timestamp", "X-SightCore-Transition", "X-SightCore-Signature"} {
		if len(c.Request.Header.Values(name)) != 1 {
			scError(c, 401, "签名头无效")
			return
		}
	}
	stamp := c.GetHeader("X-SightCore-Timestamp")
	seconds, e := strconv.ParseInt(stamp, 10, 64)
	if e != nil || seconds < time.Now().Unix()-300 || seconds > time.Now().Unix()+300 {
		scError(c, 401, "签名时间无效")
		return
	}
	raw, e := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 4<<20))
	if e != nil {
		scError(c, 413, "回调超过大小限额")
		return
	}
	transitionID := c.GetHeader("X-SightCore-Transition")
	if len(transitionID) != 36 {
		scError(c, 401, "变化身份无效")
		return
	}
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(stamp + "." + transitionID + "."))
	mac.Write(raw)
	expected := mac.Sum(nil)
	valid := false
	for _, candidate := range strings.Split(c.GetHeader("X-SightCore-Signature"), ",") {
		candidate = strings.TrimSpace(candidate)
		if !strings.HasPrefix(candidate, "v1=") {
			continue
		}
		value, e := hex.DecodeString(strings.TrimPrefix(candidate, "v1="))
		if e == nil && hmac.Equal(value, expected) {
			valid = true
		}
	}
	if !valid {
		scError(c, 401, "签名验证失败")
		return
	}
	var envelope struct {
		ContractVersion string          `json:"contract_version"`
		Transition      json.RawMessage `json:"transition"`
	}
	if e = json.Unmarshal(raw, &envelope); e != nil || envelope.ContractVersion != "v1" {
		scError(c, 400, "事件契约无效")
		return
	}
	var identity struct {
		ID string `json:"transition_id"`
	}
	if e = json.Unmarshal(envelope.Transition, &identity); e != nil || identity.ID != transitionID {
		scError(c, 400, "签名身份与负载不一致")
		return
	}
	if e = b.importEvent(envelope.Transition); e != nil {
		scError(c, 409, "事件尚未可靠入库，等待缺口补拉或检查宿主策略与事务结构")
		return
	}
	c.JSON(200, gin.H{"accepted": true})
}

func (b *sightCoreBridge) pullEvents(ctx context.Context) {
	var state sc.SyncState
	e := b.store.DB.First(&state, 1).Error
	if errors.Is(e, gorm.ErrRecordNotFound) {
		state = sc.SyncState{ID: 1, Status: "starting"}
		if e = b.store.DB.Create(&state).Error; e != nil {
			return
		}
	} else if e != nil {
		return
	}
	state.Status = "syncing"
	var page struct {
		Items []struct {
			ChangeSeq  int64           `json:"change_seq"`
			Transition json.RawMessage `json:"transition"`
		} `json:"items"`
		Cursor         string `json:"cursor"`
		AfterChangeSeq int64  `json:"after_change_seq"`
		HasMore        bool   `json:"has_more"`
	}
	path := "/v1/event-changes?limit=100"
	if state.Cursor != "" {
		path += "&cursor=" + url.QueryEscape(state.Cursor)
	} else {
		path += "&after_change_seq=" + strconv.FormatInt(state.LastChangeSeq, 10)
	}
	e = b.store.JSON(ctx, "GET", path, nil, &page, "", "owl:event-pull")
	var remote *sc.RemoteError
	if errors.As(e, &remote) && (remote.Status == 400 || remote.Status == 410) && state.Cursor != "" {
		// 签名游标会过期或随凭据轮换失效，只按已提交检查点重新签发；服务端仍检查保留缺口。
		e = b.store.JSON(ctx, "GET", "/v1/event-changes?limit=100&after_change_seq="+strconv.FormatInt(state.LastChangeSeq, 10), nil, &page, "", "owl:event-pull")
	}
	if e == nil {
		for _, item := range page.Items {
			if item.ChangeSeq <= state.LastChangeSeq {
				e = errors.New("变化提交顺序无效")
				break
			}
			if e = b.importEvent(item.Transition); e != nil {
				break
			}
		}
	}
	if e != nil {
		state.Status = "blocked"
		state.LastError = "EVENT_SYNC_PENDING"
		if errors.As(e, &remote) && remote.Status == 410 {
			state.LastError = "EVENT_RETENTION_GAP_REQUIRES_RECOVERY"
		}
	} else {
		if page.Cursor == "" || page.AfterChangeSeq < state.LastChangeSeq {
			state.Status = "blocked"
			state.LastError = "EVENT_CHECKPOINT_INVALID"
		} else {
			state.Cursor = page.Cursor
			state.LastChangeSeq = page.AfterChangeSeq
			state.Status = "ready"
			state.LastError = ""
			now := time.Now()
			state.LastSuccessAt = &now
		}
	}
	b.store.DB.Save(&state)
}

func (b *sightCoreBridge) copyEvidence(ctx context.Context) {
	var rows []sc.Evidence
	if e := b.store.DB.Where("status IN ?", []string{"pending", "stored", "retrying"}).Order("sequence, id").Limit(8).Find(&rows).Error; e != nil {
		return
	}
	for _, row := range rows {
		err := b.copyOne(ctx, &row)
		if err != nil {
			var remote *sc.RemoteError
			if errors.As(err, &remote) && (remote.Status == 404 || remote.Status == 410) {
				row.Status = "missing_or_expired"
				row.LastError = "REMOTE_EVIDENCE_UNAVAILABLE"
			} else {
				row.LastError = "EVIDENCE_COPY_PENDING"
				if row.Status != "stored" {
					row.Status = "retrying"
				}
			}
		} else {
			row.LastError = ""
		}
		b.store.DB.Model(&sc.Evidence{}).Where("id = ?", row.ID).Updates(map[string]any{"status": row.Status, "last_error": row.LastError, "updated_at": time.Now()})
	}
}
func (b *sightCoreBridge) copyOne(ctx context.Context, row *sc.Evidence) error {
	// 上轮落盘后可能尚未确认就崩溃；重试先核对文件，避免对已丢失的图片确认转存成功。
	if row.Status == "stored" {
		path := filepath.Join(system.Getwd(), "configs", "events", "sightcore", row.ID+".jpg")
		info, err := os.Lstat(path)
		valid := err == nil && info.Mode().IsRegular() && info.Size() == row.SizeBytes
		if valid {
			file, err := os.Open(path)
			if err != nil {
				valid = false
			} else {
				hash := sha256.New()
				_, err = io.Copy(hash, io.LimitReader(file, row.SizeBytes+1))
				file.Close()
				valid = err == nil && hex.EncodeToString(hash.Sum(nil)) == row.SHA256
			}
		}
		if !valid {
			row.Status = "retrying"
		}
	}
	if row.Status != "stored" {
		resp, e := b.store.Request(ctx, "GET", "/v1/artifacts/"+row.ID, nil, "application/json", "", "owl:evidence-copy", false)
		if e != nil {
			return e
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return &sc.RemoteError{Status: resp.StatusCode}
		}
		raw, e := io.ReadAll(io.LimitReader(resp.Body, row.SizeBytes+1))
		if e != nil {
			return e
		}
		sum := sha256.Sum256(raw)
		if int64(len(raw)) != row.SizeBytes || hex.EncodeToString(sum[:]) != row.SHA256 || len(raw) < 3 || !bytes.Equal(raw[:3], []byte{255, 216, 255}) {
			return errors.New("图片摘要、大小或格式不符")
		}
		root := filepath.Join(system.Getwd(), "configs", "events", "sightcore")
		if e = os.MkdirAll(root, 0700); e != nil {
			return e
		}
		info, e := os.Lstat(root)
		if e != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return errors.New("证据目录必须为实际目录")
		}
		temp, e := os.CreateTemp(root, ".copy-*")
		if e != nil {
			return e
		}
		name := temp.Name()
		defer os.Remove(name)
		if _, e = temp.Write(raw); e == nil {
			e = temp.Sync()
		}
		closeErr := temp.Close()
		if e != nil {
			return e
		}
		if closeErr != nil {
			return closeErr
		}
		final := filepath.Join(root, row.ID+".jpg")
		if e = os.Rename(name, final); e != nil {
			return e
		}
		if dir, e := os.Open(root); e == nil {
			e = dir.Sync()
			dir.Close()
			if e != nil {
				return e
			}
		} else {
			return e
		}
		e = b.store.DB.Transaction(func(tx *gorm.DB) error {
			var binding sc.Binding
			if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&binding, "source_id = ?", row.SourceID).Error; e != nil {
				return e
			}
			if binding.DeletedAt != nil {
				row.Status = "cancelled"
				return nil
			}
			var incident sc.Incident
			if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&incident, "id = ?", row.IncidentID).Error; e != nil {
				return e
			}
			rank := 1
			if row.Kind == "annotated" {
				rank = 2
			}
			if row.Kind != "crop" && row.Sequence == incident.Sequence && (row.Sequence > incident.ImageSequence || (row.Sequence == incident.ImageSequence && rank > incident.ImageRank)) {
				result := tx.Model(&event.Event{}).Where("id = ?", incident.EventID).Updates(map[string]any{"image_path": "sightcore/" + row.ID + ".jpg", "revision": gorm.Expr("revision + 1"), "updated_at": time.Now()})
				if result.Error != nil {
					return result.Error
				}
				if result.RowsAffected == 0 {
					row.Status = "cancelled"
					return nil
				}
				incident.ImageSequence = row.Sequence
				incident.ImageRank = rank
				if e := tx.Save(&incident).Error; e != nil {
					return e
				}
			}
			row.Status = "stored"
			return tx.Model(&sc.Evidence{}).Where("id = ?", row.ID).Updates(map[string]any{"status": "stored", "updated_at": time.Now()}).Error
		})
		if e != nil {
			return e
		}
		if row.Status == "cancelled" {
			return nil
		}
	}
	var out any
	if e := b.store.JSON(ctx, "POST", "/v1/artifacts/"+row.ID+"/transferred", gin.H{"sha256": row.SHA256, "size_bytes": row.SizeBytes}, &out, "", "owl:evidence-copy"); e != nil {
		return e
	}
	row.Status = "transferred"
	return nil
}
