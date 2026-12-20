package intelligence

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/bejix/upstream-ops/backend/storage"
	"gorm.io/gorm"
)

type BatchCreateTargetsInput struct {
	Models           []string              `json:"models"`
	Family           string                `json:"family"`
	Protocol         string                `json:"protocol"`
	AuthStyle        string                `json:"auth_style"`
	PriceMultiplier  float64               `json:"price_multiplier"`
	RechargeRate     float64               `json:"recharge_rate"`
	RechargeRateMode string                `json:"recharge_rate_mode"`
	Tags             []string              `json:"tags"`
	Detectors        []DetectorConfigInput `json:"detectors"`
	IdempotencyKey   string                `json:"idempotency_key"`
}

func (s *Service) BatchCreateTargetsFromConnection(id uint, in BatchCreateTargetsInput) ([]storage.ProbeTarget, error) {
	models := make([]string, 0, len(in.Models))
	seen := make(map[string]bool)
	for _, raw := range in.Models {
		model := strings.TrimSpace(raw)
		if model != "" && !seen[model] {
			seen[model] = true
			models = append(models, model)
		}
	}
	if len(models) == 0 {
		return nil, errors.New("请至少选择一个模型")
	}
	key := strings.TrimSpace(in.IdempotencyKey)
	if len(key) > 128 {
		return nil, errors.New("幂等键过长")
	}
	c, err := s.resolveConnection(id)
	if err != nil {
		return nil, err
	}
	template := storage.ProbeTarget{ConnectionID: &id, Enabled: true}
	if err := applyTargetSettings(&template, TargetInput{
		Family: in.Family, Protocol: in.Protocol, AuthStyle: in.AuthStyle, PriceMultiplier: in.PriceMultiplier,
		RechargeRate: in.RechargeRate, RechargeRateMode: in.RechargeRateMode, Tags: in.Tags,
	}); err != nil {
		return nil, err
	}
	// 全批只探测一次公开汇率，网络请求在写事务外完成。
	effective := template
	applyConnection(&effective, c)
	s.refreshTargetRate(&effective)
	template.RechargeRate, template.RechargeRateSyncedAt = effective.RechargeRate, effective.RechargeRateSyncedAt
	detectors := slices.Clone(in.Detectors)
	if len(detectors) == 0 {
		detectors = []DetectorConfigInput{{DetectorKey: DetectorKeyLiveness}}
	}
	var targets []storage.ProbeTarget
	created := false
	err = s.db.Transaction(func(tx *gorm.DB) error {
		locked, err := storage.NewProbeConnections(tx).Lock(id)
		if err != nil {
			return err
		}
		if key != "" {
			var batch storage.ProbeConnectionBatch
			err := tx.Where("connection_id = ? AND idempotency_key = ?", id, key).First(&batch).Error
			if err == nil {
				var ids []uint
				if err := json.Unmarshal([]byte(batch.TargetIDsJSON), &ids); err != nil {
					return err
				}
				return tx.Where("id IN ?", ids).Order("id").Find(&targets).Error
			}
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
		}
		if locked.Version != c.Version {
			return storage.ErrConnectionChanged
		}
		var slugs []string
		if err := tx.Model(&storage.ProbeTarget{}).Pluck("slug", &slugs).Error; err != nil {
			return err
		}
		used := make(map[string]bool, len(slugs)+len(models))
		for _, slug := range slugs {
			used[slug] = true
		}
		now := time.Now().UTC()
		ids := make([]uint, 0, len(models))
		for _, model := range models {
			target := template
			name := []rune(c.Name + " · " + model)
			target.Name = string(name[:min(len(name), 128)])
			target.Slug = unusedTargetSlug(used, target.Name, c.BaseURL, "")
			if err := tx.Create(&target).Error; err != nil {
				return friendlyTargetSaveError(err, target.Slug)
			}
			used[target.Slug] = true
			for i := range detectors {
				detectors[i].ModelName = model
			}
			if err := s.saveTargetDetectors(tx, target.ID, detectors, now, nil); err != nil {
				return err
			}
			ids = append(ids, target.ID)
			targets = append(targets, target)
		}
		created = true
		if key == "" {
			return nil
		}
		raw, err := json.Marshal(ids)
		if err != nil {
			return err
		}
		return tx.Create(&storage.ProbeConnectionBatch{ConnectionID: id, IdempotencyKey: key, TargetIDsJSON: string(raw)}).Error
	})
	if err != nil {
		return nil, err
	}
	if created {
		s.rebalanceConnection(c)
		s.notifyPublicDataChanged()
	}
	return s.resolveEffectiveTargets(targets)
}
