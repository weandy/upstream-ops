package intelligence

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bejix/upstream-ops/backend/connector"
	"github.com/bejix/upstream-ops/backend/crypto"
	"github.com/bejix/upstream-ops/backend/intelligence/llmclient"
	"github.com/bejix/upstream-ops/backend/storage"
	"gorm.io/gorm"
)

func openIntelTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := storage.Open(storage.DBConfig{
		Driver: storage.DBDriverSQLite,
		Path:   filepath.Join(t.TempDir(), "intel.db"),
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := storage.AutoMigrate(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	sqlDB, _ := db.DB()
	t.Cleanup(func() { _ = sqlDB.Close() })
	return db
}

type stubChannelKeyAPI struct {
	keys    []connector.APIKey
	secrets map[int64]string
	created int
	updated int
}

func (s *stubChannelKeyAPI) ListAPIKeys(_ context.Context, _ uint, _ connector.APIKeyQuery) (*connector.APIKeyPage, error) {
	return &connector.APIKeyPage{Items: append([]connector.APIKey(nil), s.keys...), Total: int64(len(s.keys))}, nil
}

func (s *stubChannelKeyAPI) CreateAPIKey(_ context.Context, _ uint, req connector.APIKeyCreateRequest) (*connector.APIKey, error) {
	s.created++
	id := int64(100 + s.created)
	k := connector.APIKey{ID: id, Name: req.Name, Group: req.Group, GroupID: req.GroupID}
	s.keys = append(s.keys, k)
	if s.secrets == nil {
		s.secrets = map[int64]string{}
	}
	s.secrets[id] = "sk-generated-secret-9999"
	return &k, nil
}

func (s *stubChannelKeyAPI) UpdateAPIKey(_ context.Context, _ uint, keyID int64, req connector.APIKeyUpdateRequest) (*connector.APIKey, error) {
	s.updated++
	for i := range s.keys {
		if s.keys[i].ID == keyID {
			if req.Name != nil {
				s.keys[i].Name = *req.Name
			}
			return &s.keys[i], nil
		}
	}
	return &connector.APIKey{ID: keyID}, nil
}

func (s *stubChannelKeyAPI) RevealAPIKey(_ context.Context, _ uint, keyID int64) (string, error) {
	return s.secrets[keyID], nil
}

func TestServiceTargetCRUDAndKeyPreservation(t *testing.T) {
	db := openIntelTestDB(t)
	cipher, err := crypto.NewCipher("test-secret-key-32-bytes-minimum!!")
	if err != nil {
		t.Fatalf("new cipher: %v", err)
	}
	stubClient := &stubLLMClient{
		resp: &llmclient.Response{
			Content:      "A calm ocean sunrise glows over gentle waves.",
			Complete:     true,
			HTTPStatus:   200,
			FirstTokenMS: 600,
			LatencyMS:    1600,
			OutputTokens: 20,
			TPS:          20,
			ErrorClass:   llmclient.ErrorClassOK,
		},
	}

	svc := NewService(db, cipher, nil, stubClient, nil)
	target, err := svc.CreateTarget(TargetInput{
		Name:         "shengqian-codex",
		Family:       storage.ProbeFamilyCodex,
		SourceKind:   storage.ProbeSourceDirect,
		BaseURL:      "https://api.example.com",
		APIKey:       "sk-abcdef1234567890",
		Protocol:     storage.ProbeProtocolOpenAIChat,
		Enabled:      true,
		EmbedVisible: true,
	})
	if err != nil {
		t.Fatalf("CreateTarget: %v", err)
	}
	if target.Slug != "shengqian-codex" {
		t.Fatalf("unexpected slug: %q", target.Slug)
	}
	if target.APIKeyHint == "" || strings.Contains(target.APIKeyHint, "123456") {
		t.Fatalf("expected masked api key hint, got %q", target.APIKeyHint)
	}

	// 新建目标默认不开启定时测活。
	cfgs, err := svc.Configs.ListByTarget(target.ID)
	if err != nil {
		t.Fatalf("list configs: %v", err)
	}
	for _, c := range cfgs {
		if c.Enabled {
			t.Fatalf("expected newly created target detectors disabled by default, got %+v", c)
		}
	}

	// 更新目标时不传 APIKey 应保留旧密文。
	updated, err := svc.UpdateTarget(target.ID, TargetInput{
		Name:         "shengqian-codex-v2",
		Slug:         target.Slug,
		Family:       storage.ProbeFamilyCodex,
		SourceKind:   storage.ProbeSourceDirect,
		BaseURL:      "https://api.example.com",
		Protocol:     storage.ProbeProtocolOpenAIResponses,
		Enabled:      true,
		EmbedVisible: true,
	})
	if err != nil {
		t.Fatalf("UpdateTarget: %v", err)
	}
	if updated.APIKeyCipher == "" || updated.APIKeyCipher != target.APIKeyCipher {
		t.Fatal("expected UpdateTarget with blank APIKey to preserve existing encrypted key")
	}

	// 执行一次手动主动测活并读取 Overview。
	sample, err := svc.RunLivenessNow(context.Background(), target.ID, "gpt-6.2-sol")
	if err != nil {
		t.Fatalf("RunLivenessNow: %v", err)
	}
	if !sample.Success || sample.FirstTokenMS != 600 {
		t.Fatalf("unexpected sample: %+v", sample)
	}

	ov, err := svc.GetTargetOverview(target.ID)
	if err != nil {
		t.Fatalf("GetTargetOverview: %v", err)
	}
	if ov.Performance.SampleCount != 1 || ov.Performance.SuccessRate != 100 || len(ov.Trend) != TrendBucketCount {
		t.Fatalf("unexpected overview: %+v", ov)
	}
}

func TestServiceEnsureChannelAPIKey(t *testing.T) {
	db := openIntelTestDB(t)
	cipher, _ := crypto.NewCipher("test-secret-key-32-bytes-minimum!!")
	chRepo := storage.NewChannels(db)
	ch := &storage.Channel{
		Name:           "my-newapi",
		Type:           storage.ChannelTypeNewAPI,
		SiteURL:        "https://relay.example.com",
		Username:       "admin",
		PasswordCipher: "enc",
		MonitorEnabled: true,
	}
	if err := chRepo.Create(ch); err != nil {
		t.Fatalf("create channel: %v", err)
	}

	keyAPI := &stubChannelKeyAPI{}
	svc := NewService(db, cipher, keyAPI, &stubLLMClient{}, nil)
	target, err := svc.CreateTarget(TargetInput{
		Name:            "relay-default",
		SourceKind:      storage.ProbeSourceChannel,
		ChannelID:       ch.ID,
		SourceGroupName: "codex-plus",
		APIKeySource:    storage.ProbeAPIKeyAutoChannelKey,
		Protocol:        storage.ProbeProtocolOpenAIChat,
		Enabled:         true,
	})
	if err != nil {
		t.Fatalf("create channel target: %v", err)
	}

	ensured, err := svc.EnsureChannelKey(context.Background(), target.ID)
	if err != nil {
		t.Fatalf("EnsureChannelKey: %v", err)
	}
	if keyAPI.created != 1 || ensured.APIKeyID == 0 || ensured.APIKeyCipher == "" {
		t.Fatalf("expected created key stored encrypted, created=%d target=%+v", keyAPI.created, ensured)
	}
	plain, err := cipher.Decrypt(ensured.APIKeyCipher)
	if err != nil || plain != "sk-generated-secret-9999" {
		t.Fatalf("unexpected decrypted key: %q err=%v", plain, err)
	}

	// 再次调用应复用已有 Key，不重复创建。
	if _, err := svc.EnsureChannelKey(context.Background(), target.ID); err != nil {
		t.Fatalf("second EnsureChannelKey: %v", err)
	}
	if keyAPI.created != 1 || keyAPI.updated != 1 {
		t.Fatalf("expected reuse existing key (created=1 updated=1), got created=%d updated=%d", keyAPI.created, keyAPI.updated)
	}
}

func TestServiceSetTargetEnabled(t *testing.T) {
	db := openIntelTestDB(t)
	cipher, err := crypto.NewCipher("test-secret-key-32-bytes-minimum!!")
	if err != nil {
		t.Fatalf("new cipher: %v", err)
	}

	svc := NewService(db, cipher, nil, &stubLLMClient{}, nil)
	changedCount := 0
	svc.SetOnPublicDataChanged(func() { changedCount++ })

	target, err := svc.CreateTarget(TargetInput{
		Name:         "toggle-target",
		Family:       storage.ProbeFamilyCodex,
		SourceKind:   storage.ProbeSourceDirect,
		BaseURL:      "https://api.example.com",
		APIKey:       "sk-toggle-12345678",
		Protocol:     storage.ProbeProtocolOpenAIChat,
		Enabled:      true,
		EmbedVisible: true,
	})
	if err != nil {
		t.Fatalf("CreateTarget: %v", err)
	}

	cfgs, err := svc.SaveTargetDetectors(target.ID, []DetectorConfigInput{
		{
			DetectorKey:     DetectorKeyLiveness,
			Enabled:         true,
			ModelName:       "gpt-6.2-sol",
			IntervalSeconds: 60,
			EmbedVisible:    true,
		},
	})
	if err != nil || len(cfgs) == 0 {
		t.Fatalf("SaveTargetDetectors: cfgs=%v err=%v", cfgs, err)
	}

	// 模拟已处于退避状态，停用不应改写该退避记录。
	futureBackoff := time.Now().UTC().Add(30 * time.Minute).Truncate(time.Second)
	if err := svc.Configs.UpdateScheduleWithBackoff(
		cfgs[0].ID,
		time.Now().UTC().Add(-time.Minute),
		futureBackoff,
		3,
		llmclient.ErrorClassTimeout,
		&futureBackoff,
	); err != nil {
		t.Fatalf("UpdateScheduleWithBackoff: %v", err)
	}

	beforeDisableNotify := changedCount
	disabled, err := svc.SetTargetEnabled(target.ID, false)
	if err != nil {
		t.Fatalf("SetTargetEnabled(false): %v", err)
	}
	if disabled.Enabled {
		t.Fatal("expected target.Enabled=false after disable")
	}
	if disabled.APIKeyCipher != target.APIKeyCipher {
		t.Fatal("expected disable to preserve encrypted API key")
	}
	if changedCount != beforeDisableNotify+1 {
		t.Fatalf("expected public data changed callback once on disable, got delta=%d", changedCount-beforeDisableNotify)
	}

	// 重复停用保持幂等，不重复失效缓存。
	if _, err := svc.SetTargetEnabled(target.ID, false); err != nil {
		t.Fatalf("idempotent disable: %v", err)
	}
	if changedCount != beforeDisableNotify+1 {
		t.Fatalf("expected idempotent disable not to re-trigger callback, got delta=%d", changedCount-beforeDisableNotify)
	}

	// 停用后：不进入到期调度、不对外 Embed 公开、原有退避状态不被清零。
	due, err := svc.Configs.ListDue(futureBackoff.Add(time.Minute))
	if err != nil {
		t.Fatalf("ListDue while disabled: %v", err)
	}
	if len(due) != 0 {
		t.Fatalf("expected 0 due configs for disabled target, got %d", len(due))
	}
	visible, err := svc.Targets.ListEmbedVisible()
	if err != nil {
		t.Fatalf("ListEmbedVisible while disabled: %v", err)
	}
	if len(visible) != 0 {
		t.Fatalf("expected 0 embed-visible targets while disabled, got %d", len(visible))
	}
	cfgAfterDisable, err := svc.Configs.Find(target.ID, DetectorKeyLiveness)
	if err != nil {
		t.Fatalf("find config after disable: %v", err)
	}
	if cfgAfterDisable.ConsecutiveErrors != 3 || cfgAfterDisable.BackoffUntil == nil {
		t.Fatalf("expected disable not to reset backoff, got errs=%d backoff=%v", cfgAfterDisable.ConsecutiveErrors, cfgAfterDisable.BackoffUntil)
	}

	// 重新启用后：恢复可见、清零退避、立即进入到期调度。
	reEnabled, err := svc.SetTargetEnabled(target.ID, true)
	if err != nil {
		t.Fatalf("SetTargetEnabled(true): %v", err)
	}
	if !reEnabled.Enabled {
		t.Fatal("expected target.Enabled=true after enable")
	}
	if changedCount != beforeDisableNotify+2 {
		t.Fatalf("expected public data changed callback on enable, got delta=%d", changedCount-beforeDisableNotify)
	}
	visible, err = svc.Targets.ListEmbedVisible()
	if err != nil || len(visible) != 1 {
		t.Fatalf("expected target embed-visible after enable, len=%d err=%v", len(visible), err)
	}
	cfgAfterEnable, err := svc.Configs.Find(target.ID, DetectorKeyLiveness)
	if err != nil {
		t.Fatalf("find config after enable: %v", err)
	}
	if cfgAfterEnable.ConsecutiveErrors != 0 || cfgAfterEnable.BackoffUntil != nil {
		t.Fatalf("expected enable to clear backoff, got errs=%d backoff=%v", cfgAfterEnable.ConsecutiveErrors, cfgAfterEnable.BackoffUntil)
	}
	due, err = svc.Configs.ListDue(time.Now().UTC().Add(time.Second))
	if err != nil || len(due) != 1 {
		t.Fatalf("expected 1 due config immediately after re-enable, len=%d err=%v", len(due), err)
	}

	// 不存在的目标应返回 gorm.ErrRecordNotFound。
	if _, err := svc.SetTargetEnabled(99999, false); err != gorm.ErrRecordNotFound {
		t.Fatalf("expected ErrRecordNotFound for missing target, got %v", err)
	}
}

func TestServiceLiveLivenessEndToEnd(t *testing.T) {
	baseURL := strings.TrimSpace(os.Getenv("LIVE_TEST_BASE_URL"))
	apiKey := strings.TrimSpace(os.Getenv("LIVE_TEST_API_KEY"))
	model := strings.TrimSpace(os.Getenv("LIVE_TEST_MODEL"))
	if baseURL == "" || apiKey == "" || model == "" {
		t.Skip("live test env vars not set")
	}

	db := openIntelTestDB(t)
	cipher, _ := crypto.NewCipher("live-test-secret-key-32-bytes!!!!")
	svc := NewService(db, cipher, nil, llmclient.New(), nil)

	target, err := svc.CreateTarget(TargetInput{
		Name:         "live-shengqian",
		Family:       storage.ProbeFamilyCodex,
		SourceKind:   storage.ProbeSourceDirect,
		BaseURL:      baseURL,
		APIKey:       apiKey,
		Protocol:     storage.ProbeProtocolOpenAIChat,
		Enabled:      true,
		EmbedVisible: true,
	})
	if err != nil {
		t.Fatalf("create live target: %v", err)
	}

	models, err := svc.FetchTargetModels(context.Background(), target.ID)
	if err != nil || len(models) == 0 {
		t.Fatalf("FetchTargetModels failed: models=%v err=%v", models, err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	sample, err := svc.RunLivenessNow(ctx, target.ID, model)
	if err != nil {
		t.Fatalf("RunLivenessNow failed: %v", err)
	}
	if !sample.Success {
		t.Fatalf("expected live liveness success, got %+v", sample)
	}
	ov, err := svc.GetTargetOverview(target.ID)
	if err != nil {
		t.Fatalf("GetTargetOverview failed: %v", err)
	}
	t.Logf("live overview: samples=%d success_rate=%.1f%% ttft=%dms latency=%dms tps=%.1f",
		ov.Performance.SampleCount, ov.Performance.SuccessRate, ov.Performance.AvgFirstTokenMS, ov.Performance.AvgLatencyMS, ov.Performance.TPS)
}

func TestRunLivenessNowAppliesPersistedBudgetAndTimeout(t *testing.T) {
	cipher, err := crypto.NewCipher("detector-limit-test-key-32-bytes")
	if err != nil {
		t.Fatal(err)
	}
	stub := &stubLLMClient{resp: &llmclient.Response{Content: "test", Complete: true}}
	svc := NewService(openIntelTestDB(t), cipher, nil, stub, nil)
	target := createLimitTestTarget(t, svc, "legacy-liveness")
	var invalidations int
	svc.SetOnPublicDataChanged(func() { invalidations++ })
	check := func(model string, tokens int, timeout time.Duration, wantCalls int) {
		t.Helper()
		sample, err := svc.RunLivenessNow(context.Background(), target.ID, model)
		if err != nil || sample == nil || !sample.Success || len(stub.reqs) != wantCalls {
			t.Fatalf("RunLivenessNow: sample=%+v err=%v calls=%d", sample, err, len(stub.reqs))
		}
		req := stub.reqs[len(stub.reqs)-1]
		if req.Model != model || req.MaxTokens != tokens || req.Timeout != timeout || req.Prompt != DefaultLivenessPrompt {
			t.Fatalf("legacy request model=%q tokens=%d timeout=%v prompt=%q", req.Model, req.MaxTokens, req.Timeout, req.Prompt)
		}
		samples, err := svc.Liveness.ListRecentByTarget(target.ID, 10)
		if err != nil || len(samples) != wantCalls {
			t.Fatalf("persisted samples=%d, want %d: %v", len(samples), wantCalls, err)
		}
	}
	check("default-model", 1024, 30*time.Second, 1)
	if _, err := svc.SaveTargetDetectors(target.ID, []DetectorConfigInput{{
		DetectorKey: DetectorKeyLiveness, ModelName: "saved-model", Enabled: true,
		TimeoutSeconds: 210, ParamsJSON: `{"prompt":"saved custom prompt","max_tokens":12000}`,
	}}); err != nil {
		t.Fatal(err)
	}
	check("override-model", 12000, 210*time.Second, 2)
	if invalidations != 3 {
		t.Fatalf("expected invalidation after each probe and the config save, got %d", invalidations)
	}
}

func TestServiceCreateMultipleTargetsSameSiteAndAutoUniqueSlug(t *testing.T) {
	db := openIntelTestDB(t)
	cipher, err := crypto.NewCipher("multi-target-secret-32-bytes!!!!!")
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(db, cipher, nil, &stubLLMClient{}, nil)

	// 1. 同一目标站纯中文名称连续创建两个同名目标：应成功保存并自动分配可读且唯一的 slug。
	first, err := svc.CreateTarget(TargetInput{
		Name:       "站内监测",
		SourceKind: storage.ProbeSourceDirect,
		BaseURL:    "https://api.portal.example.com",
		Protocol:   storage.ProbeProtocolOpenAIChat,
		Enabled:    true,
	})
	if err != nil {
		t.Fatalf("create first target: %v", err)
	}
	if first.Slug == "" || strings.HasPrefix(first.Slug, "target-") {
		t.Fatalf("expected readable host-based slug instead of timestamp fallback, got %q", first.Slug)
	}

	second, err := svc.CreateTarget(TargetInput{
		Name:       "站内监测",
		SourceKind: storage.ProbeSourceDirect,
		BaseURL:    "https://api.portal.example.com",
		Protocol:   storage.ProbeProtocolOpenAIResponses,
		Enabled:    true,
	})
	if err != nil {
		t.Fatalf("create second same-name target on same site failed: %v", err)
	}
	if second.ID == first.ID || second.Slug == first.Slug || !strings.HasSuffix(second.Slug, "-2") {
		t.Fatalf("expected unique suffixed slug, first=%q second=%q", first.Slug, second.Slug)
	}

	// 2. 带相同英文后缀的中文名称留空 slug，自动去重。
	third, err := svc.CreateTarget(TargetInput{
		Name:       "主站 gpt-6-2-sol",
		SourceKind: storage.ProbeSourceDirect,
		BaseURL:    "https://api.portal.example.com",
		Protocol:   storage.ProbeProtocolOpenAIChat,
	})
	if err != nil {
		t.Fatalf("create third target: %v", err)
	}
	fourth, err := svc.CreateTarget(TargetInput{
		Name:       "备用 gpt-6-2-sol",
		SourceKind: storage.ProbeSourceDirect,
		BaseURL:    "https://api.portal.example.com",
		Protocol:   storage.ProbeProtocolOpenAIChat,
	})
	if err != nil {
		t.Fatalf("create fourth target with colliding auto slug: %v", err)
	}
	if third.Slug != "gpt-6-2-sol" || fourth.Slug != "gpt-6-2-sol-2" {
		t.Fatalf("unexpected auto slugs: third=%q fourth=%q", third.Slug, fourth.Slug)
	}

	// 3. 手动填写重复 slug 返回清晰中文错误。
	_, err = svc.CreateTarget(TargetInput{
		Name:       "冲突测试",
		Slug:       third.Slug,
		SourceKind: storage.ProbeSourceDirect,
		BaseURL:    "https://api.portal.example.com",
		Protocol:   storage.ProbeProtocolOpenAIChat,
	})
	if err == nil || !strings.Contains(err.Error(), "Slug") || strings.Contains(err.Error(), "UNIQUE constraint") {
		t.Fatalf("expected friendly duplicate slug error, got %v", err)
	}

	// 4. 更新已有目标且留空 slug 时，保留原 slug 不变。
	updated, err := svc.UpdateTarget(first.ID, TargetInput{
		Name:       "站内监测-更新名",
		Slug:       "",
		SourceKind: storage.ProbeSourceDirect,
		BaseURL:    "https://api.portal.example.com",
		Protocol:   storage.ProbeProtocolOpenAIChat,
		Enabled:    true,
	})
	if err != nil {
		t.Fatalf("update target: %v", err)
	}
	if updated.Slug != first.Slug {
		t.Fatalf("expected update with blank slug to preserve %q, got %q", first.Slug, updated.Slug)
	}
}
