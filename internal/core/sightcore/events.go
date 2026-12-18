package sightcore

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/gowvp/owl/internal/core/event"
	"github.com/ixugo/goddd/pkg/orm"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Inbox struct {
	ID         string `gorm:"primaryKey;size:36"`
	Digest     string `gorm:"size:64"`
	SourceID   string `gorm:"size:36;index"`
	IncidentID string `gorm:"size:36;index"`
	Sequence   int64
	Payload    string `gorm:"type:text"`
	CreatedAt  time.Time
}

func (Inbox) TableName() string { return "sightcore_inbox" }

type Incident struct {
	ID            string `gorm:"primaryKey;size:36"`
	SourceID      string `gorm:"size:36"`
	EventID       int64
	Sequence      int64
	LastFrame     string `gorm:"size:160"`
	ImageSequence int64
	ImageRank     int
}

func (Incident) TableName() string { return "sightcore_incidents" }

type Evidence struct {
	ID         string    `gorm:"primaryKey;size:36" json:"id"`
	IncidentID string    `gorm:"index;size:36" json:"incident_id"`
	SourceID   string    `gorm:"size:36" json:"source_id"`
	SHA256     string    `gorm:"size:64" json:"sha256"`
	SizeBytes  int64     `json:"size_bytes"`
	Kind       string    `gorm:"size:20" json:"kind"`
	Sequence   int64     `json:"sequence"`
	Status     string    `gorm:"index;size:32" json:"status"`
	LastError  string    `gorm:"size:80" json:"last_error"`
	UpdatedAt  time.Time `json:"updated_at"`
}

func (Evidence) TableName() string { return "sightcore_evidence" }

type SyncState struct {
	ID            int        `gorm:"primaryKey" json:"-"`
	Cursor        string     `gorm:"type:text" json:"-"`
	LastChangeSeq int64      `json:"last_change_seq"`
	IntegrationID string     `gorm:"size:36" json:"integration_id"`
	CredentialID  string     `gorm:"size:36" json:"credential_id"`
	Status        string     `gorm:"size:32" json:"status"`
	LastError     string     `gorm:"size:80" json:"last_error"`
	LastSuccessAt *time.Time `json:"last_success_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

func (SyncState) TableName() string { return "sightcore_sync_state" }

type HostPolicy struct {
	NotifyOpen   bool `json:"notify_open"`
	NotifyActive bool `json:"notify_active"`
	NotifyClosed bool `json:"notify_closed"`
	CopyImages   bool `json:"copy_images"`
}

type Transition struct {
	TransitionID     string    `json:"transition_id"`
	IncidentID       string    `json:"incident_id"`
	SourceID         string    `json:"source_id"`
	Sequence         int64     `json:"sequence"`
	Status           string    `json:"status"`
	TargetCode       string    `json:"target_code"`
	ModelVersionID   string    `json:"model_version_id"`
	ClientReleaseRef string    `json:"client_release_ref"`
	OccurredAt       time.Time `json:"occurred_at"`
	Frame            struct {
		FrameID string `json:"frame_id"`
	} `json:"frame"`
	Objects []struct {
		Confidence float32 `json:"confidence"`
	} `json:"objects"`
	Evidence []struct {
		ArtifactID string `json:"artifact_id"`
		SHA256     string `json:"sha256"`
		SizeBytes  int64  `json:"size_bytes"`
		Kind       string `json:"kind"`
		State      string `json:"state"`
	} `json:"evidence"`
}

// Ingest 的调用方先完成签名校验；inbox、事件和宿主通知 outbox 必须同事务提交后才 ACK。
func (s *Store) Ingest(raw []byte, notify func(*gorm.DB, int64, string) error) error {
	var in Transition
	if e := json.Unmarshal(raw, &in); e != nil {
		return errors.New("事件格式无效")
	}
	if len(in.TransitionID) != 36 || len(in.IncidentID) != 36 || len(in.SourceID) != 36 || in.Sequence < 1 || in.OccurredAt.IsZero() {
		return errors.New("事件身份或时间无效")
	}
	if in.Status != "open" && in.Status != "active" && in.Status != "closed" {
		return errors.New("事件状态无效")
	}
	var normalized any
	if e := json.Unmarshal(raw, &normalized); e != nil {
		return e
	}
	canonical, e := json.Marshal(normalized)
	if e != nil {
		return e
	}
	sum := sha256.Sum256(canonical)
	digest := hex.EncodeToString(sum[:])
	return s.DB.Transaction(func(tx *gorm.DB) error {
		var previous Inbox
		if e := tx.First(&previous, "id = ?", in.TransitionID).Error; e == nil {
			if previous.Digest != digest {
				return errors.New("变化 ID 内容冲突")
			}
			return nil
		} else if !errors.Is(e, gorm.ErrRecordNotFound) {
			return e
		}
		var binding Binding
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&binding, "source_id = ?", in.SourceID).Error; e != nil {
			return e
		}
		// 同源并发回调在映射行串行后重新查重，避免把已提交重复当序号缺口。
		if e := tx.First(&previous, "id = ?", in.TransitionID).Error; e == nil {
			if previous.Digest != digest {
				return errors.New("变化 ID 内容冲突")
			}
			return nil
		} else if !errors.Is(e, gorm.ErrRecordNotFound) {
			return e
		}
		var release Release
		if e := tx.First(&release, "id = ? AND source_id = ?", in.ClientReleaseRef, in.SourceID).Error; e != nil {
			return errors.New("缺少匹配的不可变宿主发布策略")
		}
		var policy HostPolicy
		if e := json.Unmarshal([]byte(release.Policy), &policy); e != nil {
			return errors.New("宿主策略不可解析")
		}
		var incident Incident
		e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&incident, "id = ?", in.IncidentID).Error
		received := time.Now()
		historical := received.Sub(in.OccurredAt) > time.Minute || binding.DeletedAt != nil || !binding.Fence
		if errors.Is(e, gorm.ErrRecordNotFound) {
			if in.Sequence != 1 || in.Status != "open" {
				return errors.New("事件序号缺口，须先补拉激活变化")
			}
			var channel struct{ DID string }
			if e := tx.Table("channels").Select("did").Where("id = ?", binding.ChannelID).Take(&channel).Error; e != nil && binding.DeletedAt == nil {
				return e
			}
			sourceKey := "sightcore:" + in.IncidentID
			row := event.Event{DID: channel.DID, CID: binding.ChannelID, StartedAt: orm.Time{Time: in.OccurredAt}, EndedAt: orm.Time{Time: in.OccurredAt}, Label: in.TargetCode, Model: in.ModelVersionID, SourceKey: &sourceKey, Historical: historical, ReceivedAt: &received, Status: "pending", Revision: 1, OccurrenceCount: 1, Zones: string(canonical)}
			for _, obj := range in.Objects {
				row.Score = max(row.Score, obj.Confidence)
			}
			if e := tx.Set("sightcore:manual_notify", true).Create(&row).Error; e != nil {
				return e
			}
			incident = Incident{ID: in.IncidentID, SourceID: in.SourceID, EventID: row.ID}
			if e := tx.Create(&incident).Error; e != nil {
				return e
			}
		} else if e != nil {
			return e
		}
		if incident.SourceID != in.SourceID || in.Sequence != incident.Sequence+1 {
			return errors.New("事件序号缺口或作用域冲突")
		}
		exists := true
		if in.Sequence > 1 {
			updates := map[string]any{"ended_at": orm.Time{Time: in.OccurredAt}, "zones": string(canonical), "image_path": "", "revision": gorm.Expr("revision + 1"), "updated_at": orm.Now()}
			result := tx.Model(&event.Event{}).Where("id = ?", incident.EventID).Updates(updates)
			if result.Error != nil {
				return result.Error
			}
			exists = result.RowsAffected > 0
		}
		shouldNotify := exists && !historical && ((in.Status == "open" && policy.NotifyOpen) || (in.Status == "active" && policy.NotifyActive) || (in.Status == "closed" && policy.NotifyClosed))
		if shouldNotify && notify != nil {
			kind := "event.status.changed"
			if in.Status == "open" {
				kind = "event.created"
			}
			if e := notify(tx, incident.EventID, kind); e != nil {
				return e
			}
		}
		incident.Sequence = in.Sequence
		incident.LastFrame = in.Frame.FrameID
		if e := tx.Save(&incident).Error; e != nil {
			return e
		}
		for _, ref := range in.Evidence {
			if !policy.CopyImages || binding.DeletedAt != nil {
				continue
			}
			if ref.State != "ready" {
				continue
			}
			if len(ref.ArtifactID) != 36 || len(ref.SHA256) != 64 || ref.SizeBytes < 1 || ref.SizeBytes > 1<<20 {
				return errors.New("图片描述无效")
			}
			row := Evidence{ID: ref.ArtifactID, IncidentID: in.IncidentID, SourceID: in.SourceID, SHA256: ref.SHA256, SizeBytes: ref.SizeBytes, Kind: ref.Kind, Sequence: in.Sequence, Status: "pending"}
			if e := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; e != nil {
				return e
			}
		}
		return tx.Create(&Inbox{ID: in.TransitionID, Digest: digest, IncidentID: in.IncidentID, SourceID: in.SourceID, Sequence: in.Sequence, Payload: string(canonical)}).Error
	})
}
