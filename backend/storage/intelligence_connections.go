package storage

import (
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrConnectionInUse   = errors.New("仍有监测目标使用此共享连接，请先解除关联")
	ErrConnectionChanged = errors.New("共享连接已变更，请刷新后重试")
)

// ProbeConnection 只保存可共享的上游参数，协议、价格和展示设置由目标管理。
type ProbeConnection struct {
	ID               uint      `gorm:"primaryKey" json:"id"`
	Name             string    `gorm:"size:128;not null" json:"name"`
	SourceKind       string    `gorm:"size:16;not null;default:'direct'" json:"source_kind"`
	ChannelID        uint      `json:"channel_id"`
	SourceGroupID    *int64    `json:"source_group_id,omitempty"`
	SourceGroupName  string    `gorm:"size:256" json:"source_group_name,omitempty"`
	BaseURL          string    `gorm:"size:512" json:"base_url"`
	APIKeySource     string    `gorm:"size:32;not null;default:'manual'" json:"api_key_source"`
	APIKeyID         int64     `json:"api_key_id,omitempty"`
	APIKeyName       string    `gorm:"size:256" json:"api_key_name,omitempty"`
	APIKeyCipher     string    `gorm:"type:text" json:"-"`
	APIKeyHint       string    `gorm:"size:64" json:"api_key_hint"`
	UserAgent        string    `gorm:"size:512" json:"user_agent"`
	ProxyEnabled     bool      `json:"proxy_enabled"`
	ExtraHeadersJSON string    `gorm:"type:text" json:"-"`
	Version          uint      `gorm:"not null;default:1" json:"version"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

func (ProbeConnection) TableName() string { return "probe_connections" }

func (c *ProbeConnection) BeforeSave(_ *gorm.DB) error {
	c.Name = strings.TrimSpace(c.Name)
	if c.Name == "" {
		return errors.New("请填写共享连接名称")
	}
	return nil
}

// 幂等记录与目标在同一事务内提交，只记录目标编号。
type ProbeConnectionBatch struct {
	ConnectionID   uint   `gorm:"primaryKey;autoIncrement:false"`
	IdempotencyKey string `gorm:"primaryKey;size:128"`
	TargetIDsJSON  string `gorm:"type:text;not null"`
}

type ProbeConnectionSummary struct {
	ProbeConnection
	TargetCount int64 `json:"target_count"`
}

type ProbeConnections struct{ db *gorm.DB }

func NewProbeConnections(db *gorm.DB) *ProbeConnections { return &ProbeConnections{db: db} }

func (r *ProbeConnections) Create(c *ProbeConnection) error {
	return r.db.Create(c).Error
}

func (r *ProbeConnections) FindByID(id uint) (*ProbeConnection, error) {
	var c ProbeConnection
	if err := r.db.First(&c, id).Error; err != nil {
		return nil, err
	}
	return &c, nil
}

// 在事务中与删除、批量创建互斥。
func (r *ProbeConnections) Lock(id uint) (*ProbeConnection, error) {
	return NewProbeConnections(r.db.Clauses(clause.Locking{Strength: "UPDATE"})).FindByID(id)
}

func (r *ProbeConnections) FindByIDs(ids []uint) (map[uint]ProbeConnection, error) {
	result := make(map[uint]ProbeConnection, len(ids))
	if len(ids) == 0 {
		return result, nil
	}
	var rows []ProbeConnection
	if err := r.db.Where("id IN ?", ids).Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, c := range rows {
		result[c.ID] = c
	}
	return result, nil
}

func (r *ProbeConnections) List() ([]ProbeConnectionSummary, error) {
	var rows []ProbeConnectionSummary
	err := r.db.Model(&ProbeConnection{}).Select("probe_connections.*, (SELECT COUNT(*) FROM probe_targets WHERE connection_id = probe_connections.id) AS target_count").Order("id").Find(&rows).Error
	return rows, err
}

func (r *ProbeConnections) Update(c *ProbeConnection) error {
	next := *c
	next.Version++
	result := r.db.Model(&next).Where("version = ?", c.Version).Select("*").Omit("id", "created_at").Updates(&next)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrConnectionChanged
	}
	*c = next
	return nil
}

func (r *ProbeConnections) Delete(id uint) error {
	return r.db.Transaction(func(tx *gorm.DB) error {
		if _, err := NewProbeConnections(tx).Lock(id); err != nil {
			return err
		}
		var count int64
		if err := tx.Model(&ProbeTarget{}).Where("connection_id = ?", id).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrConnectionInUse
		}
		if err := tx.Where("connection_id = ?", id).Delete(&ProbeConnectionBatch{}).Error; err != nil {
			return err
		}
		return tx.Delete(&ProbeConnection{}, id).Error
	})
}
