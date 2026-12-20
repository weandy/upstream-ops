package intelligence

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/bejix/upstream-ops/backend/storage"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type ConnectionInput struct {
	TargetInput
	Version uint `json:"version"`
}

func connectionFromTarget(t *storage.ProbeTarget) storage.ProbeConnection {
	return storage.ProbeConnection{
		SourceKind: t.SourceKind, ChannelID: t.ChannelID, SourceGroupID: t.SourceGroupID, SourceGroupName: t.SourceGroupName,
		BaseURL: t.BaseURL, APIKeySource: t.APIKeySource, APIKeyID: t.APIKeyID, APIKeyName: t.APIKeyName,
		APIKeyCipher: t.APIKeyCipher, APIKeyHint: t.APIKeyHint, UserAgent: t.UserAgent,
		ProxyEnabled: t.ProxyEnabled, ExtraHeadersJSON: t.ExtraHeadersJSON,
	}
}

func applyConnection(t *storage.ProbeTarget, c *storage.ProbeConnection) {
	t.ConnectionName = c.Name
	t.SourceKind, t.ChannelID = c.SourceKind, c.ChannelID
	t.SourceGroupID, t.SourceGroupName = c.SourceGroupID, c.SourceGroupName
	t.BaseURL, t.APIKeySource = c.BaseURL, c.APIKeySource
	t.APIKeyID, t.APIKeyName = c.APIKeyID, c.APIKeyName
	t.APIKeyCipher, t.APIKeyHint = c.APIKeyCipher, c.APIKeyHint
	t.UserAgent, t.ProxyEnabled, t.ExtraHeadersJSON = c.UserAgent, c.ProxyEnabled, c.ExtraHeadersJSON
}

func (s *Service) resolveConnection(id uint) (*storage.ProbeConnection, error) {
	c, err := s.Connections.FindByID(id)
	if err != nil {
		return nil, fmt.Errorf("无法读取共享连接 #%d：%w", id, err)
	}
	return c, nil
}

// 只覆盖副本，防止保存目标设置时复制共享密钥。
func (s *Service) resolveEffectiveTarget(t *storage.ProbeTarget) (*storage.ProbeTarget, error) {
	if t == nil {
		return nil, errors.New("监测目标为空")
	}
	if t.ConnectionID == nil {
		return t, nil
	}
	c, err := s.resolveConnection(*t.ConnectionID)
	if err != nil {
		return nil, err
	}
	effective := *t
	applyConnection(&effective, c)
	return &effective, nil
}

func (s *Service) resolveEffectiveTargets(targets []storage.ProbeTarget) ([]storage.ProbeTarget, error) {
	seen := make(map[uint]bool)
	var ids []uint
	for _, t := range targets {
		if t.ConnectionID != nil && !seen[*t.ConnectionID] {
			ids = append(ids, *t.ConnectionID)
			seen[*t.ConnectionID] = true
		}
	}
	if len(ids) == 0 {
		return targets, nil
	}
	connections, err := s.Connections.FindByIDs(ids)
	if err != nil {
		return nil, err
	}
	effective := make([]storage.ProbeTarget, len(targets))
	copy(effective, targets)
	for i, t := range effective {
		if t.ConnectionID == nil {
			continue
		}
		c, ok := connections[*t.ConnectionID]
		if !ok {
			return nil, fmt.Errorf("目标 #%d 的共享连接 #%d 不存在：%w", t.ID, *t.ConnectionID, gorm.ErrRecordNotFound)
		}
		applyConnection(&effective[i], &c)
	}
	return effective, nil
}

func (s *Service) applyConnectionInput(conn *storage.ProbeConnection, in TargetInput) (string, error) {
	sourceKind := normalizeSourceKind(in.SourceKind)
	baseURL := strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
	var channelHint string
	if sourceKind == storage.ProbeSourceChannel {
		if in.ChannelID == 0 {
			return "", errors.New("绑定监控渠道模式必须选择监控渠道")
		}
		if s.Channels != nil {
			ch, err := s.Channels.FindByID(in.ChannelID)
			if err != nil {
				return "", fmt.Errorf("未找到监控渠道 #%d: %w", in.ChannelID, err)
			}
			channelHint = ch.Name
			if baseURL == "" {
				channelHint = ch.SiteURL
			}
		}
	} else {
		if baseURL == "" {
			return "", errors.New("直连模式必须填写 Base URL")
		}
	}

	if baseURL != "" {
		if err := validateTargetBaseURL(baseURL); err != nil {
			return "", err
		}
	}
	if extra := strings.TrimSpace(in.ExtraHeadersJSON); extra != "" {
		var m map[string]string
		if err := json.Unmarshal([]byte(extra), &m); err != nil {
			return "", fmt.Errorf("自定义请求头格式有误：%w", err)
		}
	}

	conn.SourceKind = sourceKind
	conn.ChannelID = in.ChannelID
	conn.SourceGroupID = in.SourceGroupID
	conn.SourceGroupName = strings.TrimSpace(in.SourceGroupName)
	conn.BaseURL = baseURL
	conn.APIKeySource = normalizeAPIKeySource(in.APIKeySource, sourceKind)
	conn.ProxyEnabled = in.ProxyEnabled
	conn.UserAgent = strings.TrimSpace(in.UserAgent)
	conn.ExtraHeadersJSON = strings.TrimSpace(in.ExtraHeadersJSON)
	if plainKey := strings.TrimSpace(in.APIKey); plainKey != "" {
		if s.Cipher == nil {
			return "", errors.New("密钥加密服务未初始化")
		}
		enc, err := s.Cipher.Encrypt(plainKey)
		if err != nil {
			return "", fmt.Errorf("加密密钥失败：%w", err)
		}
		conn.APIKeyCipher = enc
		conn.APIKeyHint = maskSecret(plainKey)
	}

	return channelHint, nil
}

func (s *Service) SaveConnection(id uint, in ConnectionInput) (*storage.ProbeConnection, error) {
	c := &storage.ProbeConnection{}
	if id != 0 {
		var err error
		c, err = s.resolveConnection(id)
		if err != nil {
			return nil, err
		}
		if in.Version != 0 && in.Version != c.Version {
			return nil, storage.ErrConnectionChanged
		}
		// 自定义请求头只写，留空保留原值，提交空对象可清除。
		if in.ExtraHeadersJSON == "" {
			in.ExtraHeadersJSON = c.ExtraHeadersJSON
		}
	}
	c.Name = in.Name
	if in.SourceKind != "" && in.SourceKind != storage.ProbeSourceChannel && in.SourceKind != storage.ProbeSourceDirect {
		return nil, errors.New("共享连接来源无效")
	}
	if _, err := s.applyConnectionInput(c, in.TargetInput); err != nil {
		return nil, err
	}
	if id == 0 {
		if err := s.Connections.Create(c); err != nil {
			return nil, err
		}
	} else {
		if err := s.Connections.Update(c); err != nil {
			return nil, err
		}
		s.rebalanceConnection(c)
	}
	return c, nil
}

func (s *Service) EnsureConnectionKey(ctx context.Context, id uint) (*storage.ProbeConnection, error) {
	c, err := s.resolveConnection(id)
	if err != nil {
		return nil, err
	}
	if err := s.ensureChannelKey(ctx, c); err != nil {
		return nil, err
	}
	if err := s.Connections.Update(c); err != nil {
		return nil, err
	}
	return c, nil
}

func (s *Service) FetchConnectionModels(ctx context.Context, id uint, protocol, authStyle string) ([]string, error) {
	return s.fetchModels(ctx, &storage.ProbeTarget{ConnectionID: &id, Protocol: protocol, AuthStyle: authStyle})
}

func (s *Service) rebalanceConnection(c *storage.ProbeConnection) {
	var t storage.ProbeTarget
	applyConnection(&t, c)
	site := s.siteKeyForEffectiveTarget(&t, nil)
	mu := s.siteScheduleMutex(site)
	mu.Lock()
	defer mu.Unlock()
	if _, err := s.rebalanceHeavySchedules(time.Now().UTC(), site); err != nil && s.Log != nil {
		s.Log.Warn("共享连接错峰排期失败", "connection_id", c.ID, "err", err)
	}
}

func (s *Service) DetachTargetConnection(id uint) (*storage.ProbeTarget, error) {
	var target storage.ProbeTarget
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&target, id).Error; err != nil {
			return err
		}
		if target.ConnectionID == nil {
			return nil
		}
		c, err := storage.NewProbeConnections(tx).Lock(*target.ConnectionID)
		if err != nil {
			return fmt.Errorf("无法读取共享连接 #%d：%w", *target.ConnectionID, err)
		}
		applyConnection(&target, c)
		target.ConnectionID = nil
		target.ConnectionName = ""
		return tx.Save(&target).Error
	})
	if err != nil {
		return nil, err
	}
	s.notifyPublicDataChanged()
	return &target, nil
}

// 独立加密的相同密钥会产生不同密文，只在服务端核对。
func (s *Service) sameConnection(a, b storage.ProbeConnection) bool {
	if a.APIKeyCipher != b.APIKeyCipher {
		if s.Cipher == nil {
			return false
		}
		left, err := s.Cipher.Decrypt(a.APIKeyCipher)
		if err != nil {
			return false
		}
		right, err := s.Cipher.Decrypt(b.APIKeyCipher)
		if err != nil || left != right {
			return false
		}
		b.APIKeyCipher = a.APIKeyCipher
	}
	return reflect.DeepEqual(a, b)
}

func (s *Service) ExtractTargetsToConnection(name string, ids []uint) (*storage.ProbeConnection, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(ids) == 0 {
		return nil, errors.New("请填写连接名称并选择监测目标")
	}
	var c storage.ProbeConnection
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var targets []storage.ProbeTarget
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id IN ?", ids).Order("id").Find(&targets).Error; err != nil {
			return err
		}
		if len(targets) != len(ids) {
			return errors.New("目标不存在或编号重复")
		}
		c = connectionFromTarget(&targets[0])
		for i := range targets {
			if targets[i].ConnectionID != nil {
				return errors.New("所选目标已关联共享连接")
			}
			if !s.sameConnection(c, connectionFromTarget(&targets[i])) {
				return errors.New("所选目标的连接配置或密钥不同，请分别提取")
			}
		}
		c.Name = name
		if err := storage.NewProbeConnections(tx).Create(&c); err != nil {
			return err
		}
		for i := range targets {
			applyConnection(&targets[i], &storage.ProbeConnection{})
			targets[i].ConnectionID = &c.ID
			if err := tx.Save(&targets[i]).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.notifyPublicDataChanged()
	return &c, nil
}
