package intelligence

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"
)

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func TestBuiltinPromptIntegrity(t *testing.T) {
	// 锁定内置糖果题与鹈鹕题面原文 SHA-256，防止误改题面导致判定口径漂移。
	const (
		expectedCandySHA256   = "7085728fff24fa2a869b126bf9fb45d4a4e4920244c56316d600144d5009e9f1"
		expectedPelicanSHA256 = "c5b71ff6c84b55337c7e09b12caa5f53b0df904841c265bfe3ae35d1da5e9039"
	)

	if got := sha256Hex(CandyPrompt); got != expectedCandySHA256 {
		t.Fatalf("CandyPrompt SHA-256 发生变化: got %s want %s", got, expectedCandySHA256)
	}
	if got := sha256Hex(pelicanPromptOriginal); got != expectedPelicanSHA256 {
		t.Fatalf("pelicanPromptOriginal SHA-256 发生变化: got %s want %s", got, expectedPelicanSHA256)
	}
}

func TestCandyPromptGradingRegression(t *testing.T) {
	passCases := []string{
		"21",
		"  **21**  ",
		"经过推导，最终答案为：\n21",
		"结论：21个",
	}
	for _, tc := range passCases {
		if !GradeCandyAnswer(tc) {
			t.Errorf("GradeCandyAnswer(%q) = false, want true", tc)
		}
	}

	failCases := []string{
		"",
		"29",
		"121",
		"210",
		"21.0",
		"21.5",
		"21 或 22",
		"21/29",
	}
	for _, tc := range failCases {
		if GradeCandyAnswer(tc) {
			t.Errorf("GradeCandyAnswer(%q) = true, want false", tc)
		}
	}
}
