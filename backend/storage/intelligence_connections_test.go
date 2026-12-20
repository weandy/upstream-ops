package storage

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestProbeConnectionsReferencesAndLegacyTargets(t *testing.T) {
	db := openTestDB(t)
	repo := NewProbeConnections(db)
	targets := NewProbeTargets(db)
	old := &ProbeTarget{Name: "原目标", Slug: "legacy", APIKeyCipher: "legacy-cipher", Enabled: true, EmbedVisible: true}
	if err := targets.Create(old); err != nil {
		t.Fatal(err)
	}
	if err := AutoMigrate(db); err != nil {
		t.Fatal(err)
	}
	saved, err := targets.FindBySlug(old.Slug)
	if err != nil || saved.ID != old.ID || saved.ConnectionID != nil || saved.APIKeyCipher != old.APIKeyCipher || !saved.EmbedVisible {
		t.Fatalf("旧目标迁移异常：%v", err)
	}
	c := &ProbeConnection{Name: "共享站点", APIKeyCipher: "private-cipher", ExtraHeadersJSON: `{"X-Key":"private-header"}`}
	if err := repo.Create(c); err != nil {
		t.Fatal(err)
	}
	stale := *c
	c.ProxyEnabled = true
	if err := repo.Update(c); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(repo.Update(&stale), ErrConnectionChanged) {
		t.Fatal("旧版本覆盖了新配置")
	}
	found, err := repo.FindByIDs([]uint{c.ID})
	if err != nil || !found[c.ID].ProxyEnabled || found[c.ID].Version != 2 {
		t.Fatalf("批量读取失败：%v", err)
	}
	target := &ProbeTarget{Name: "已关联", Slug: "linked", ConnectionID: &c.ID}
	if err := targets.Create(target); err != nil {
		t.Fatal(err)
	}
	rows, err := repo.List()
	if err != nil || len(rows) != 1 || rows[0].TargetCount != 1 || rows[0].ID != c.ID {
		t.Fatalf("引用计数异常：%v", err)
	}
	raw, err := json.Marshal(rows)
	if err != nil || strings.Contains(string(raw), "private-") {
		t.Fatal("摘要包含敏感字段")
	}
	if err := repo.Delete(c.ID); !errors.Is(err, ErrConnectionInUse) {
		t.Fatalf("删除保护失效：%v", err)
	}
	if _, err := targets.FindByID(target.ID); err != nil {
		t.Fatal(err)
	}
	if err := targets.Delete(target.ID); err != nil {
		t.Fatal(err)
	}
	if err := repo.Delete(c.ID); err != nil {
		t.Fatal(err)
	}
}
