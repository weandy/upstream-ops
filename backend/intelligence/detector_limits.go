package intelligence

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	maxDetectorOutputTokens = 65536
	minDetectorTimeoutSec   = 5
	maxDetectorTimeoutSec   = 600
	maxDurationSeconds      = int64(1<<63-1) / int64(time.Second)

	defaultLivenessMaxTokens     = 1024
	defaultSpeedMaxTokens        = 2048
	defaultCandyMaxTokens        = 16384
	defaultLMFPDMaxTokens        = 16384
	defaultPelicanMaxTokens      = 32768
	defaultCustomPromptMaxTokens = 4096

	defaultCandyTimeoutSec        = 300
	defaultLMFPDTimeoutSec        = 300
	defaultPelicanTimeoutSec      = 600
	defaultCustomPromptTimeoutSec = 90
	defaultPromptCacheTimeoutSec  = 120
)

type DetectorTimeoutRange struct {
	Min         int    `json:"min"`
	Max         int    `json:"max"`
	Description string `json:"description"`
}

type detectorBudget struct {
	MaxTokens int `json:"max_tokens,omitempty"`
}

func detectorBudgetField(label string, defaultValue int, description string) ParamField {
	min, max, step := 0, maxDetectorOutputTokens, 1
	return ParamField{
		Key: "max_tokens", Label: label, Type: "number", Default: defaultValue,
		Min: &min, Max: &max, Step: &step, Unit: "Token", Description: description,
	}
}

func detectorTimeoutRange(description string) *DetectorTimeoutRange {
	return &DetectorTimeoutRange{Min: minDetectorTimeoutSec, Max: maxDetectorTimeoutSec, Description: description}
}

func decodeDetectorParams(key, raw string, dst any) error {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	if err := json.Unmarshal([]byte(raw), dst); err != nil {
		var typeErr *json.UnmarshalTypeError
		if errors.As(err, &typeErr) && typeErr.Field == "max_tokens" {
			return fmt.Errorf("插件 %q 的 max_tokens 须为 JSON 整数", key)
		}
		return fmt.Errorf("invalid %s params: %w", key, err)
	}
	return nil
}

func readDetectorBudget(key, raw string) (int, error) {
	var budget detectorBudget
	err := decodeDetectorParams(key, raw, &budget)
	return budget.MaxTokens, err
}

func storedDetectorParams(key, raw string) string {
	params := strings.TrimSpace(raw)
	// Older Candy versions accepted and ignored any opaque params_json value.
	if key == DetectorKeyCandy && (!strings.HasPrefix(params, "{") || !json.Valid([]byte(params))) {
		return ""
	}
	return params
}

func validateDetectorBudget(key string, budget int) error {
	if budget < 0 || budget > maxDetectorOutputTokens {
		return fmt.Errorf("插件 %q 的 max_tokens 必须为 0（默认）或 1–%d 的整数", key, maxDetectorOutputTokens)
	}
	return nil
}

func effectiveDetectorBudget(configured, requested, defaultValue int) int {
	if configured > 0 {
		return configured
	}
	if requested > 0 {
		return requested
	}
	return defaultValue
}

func effectiveDetectorTimeout(meta DetectorMeta, seconds int, allowLegacy bool) (int, error) {
	if int64(seconds) > maxDurationSeconds {
		return 0, fmt.Errorf("插件 %q 的 timeout_seconds 超出可表示范围，请改为 %d–%d 秒或 0（默认）", meta.Key, minDetectorTimeoutSec, maxDetectorTimeoutSec)
	}
	if limits := meta.TimeoutRange; limits != nil && !allowLegacy && seconds != 0 && (seconds < limits.Min || seconds > limits.Max) {
		return 0, fmt.Errorf("插件 %q 的 timeout_seconds 必须为 0（默认）或 %d–%d 的整数秒", meta.Key, limits.Min, limits.Max)
	}
	if seconds <= 0 {
		return meta.DefaultTimeoutSec, nil
	}
	return seconds, nil
}

func validateDetectorConfigParams(det Detector, meta DetectorMeta, raw string, enabled, allowLegacyBudget bool) error {
	if enabled || meta.Key == DetectorKeyPromptCache {
		if meta.Key == DetectorKeyCustomPrompt && allowLegacyBudget {
			return validateCustomPrompt(raw, true)
		}
		return det.ValidateParams(raw)
	}
	for _, field := range meta.ParamsSchema {
		if field.Key != "max_tokens" || field.Max == nil {
			continue
		}
		budget, err := readDetectorBudget(meta.Key, raw)
		if err != nil {
			return err
		}
		if meta.Key == DetectorKeyCustomPrompt && allowLegacyBudget {
			return nil
		}
		return validateDetectorBudget(meta.Key, budget)
	}
	return nil
}
