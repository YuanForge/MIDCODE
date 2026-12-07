package handler

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestBillingShanghaiDayBoundaries(t *testing.T) {
	for _, tc := range []struct{ instant, day string }{
		{"2026-09-25T15:59:59Z", "2026-09-25"},
		{"2026-09-25T16:00:00Z", "2026-09-26"},
		{"2026-09-30T16:00:00Z", "2026-10-01"},
	} {
		t.Run(tc.instant, func(t *testing.T) {
			now, err := time.Parse(time.RFC3339, tc.instant)
			if err != nil {
				t.Fatal(err)
			}
			start, end := shanghaiDayRange(now)
			if got := start.Format(time.RFC3339); got != tc.day+"T00:00:00+08:00" {
				t.Fatalf("Shanghai midnight: got %s", got)
			}
			if end.Sub(start) != 24*time.Hour || now.Before(start) || !now.Before(end) {
				t.Fatalf("invalid half-open billing day: %s <= %s < %s", start, now, end)
			}
		})
	}
}

func TestLLMAbortRefundKeepsAPIKeyID(t *testing.T) {
	billingSource, err := os.ReadFile("llm_billing.go")
	if err != nil {
		t.Fatal(err)
	}
	llmSource, err := os.ReadFile("llm.go")
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(string(billingSource), "func llmRefundAndAbort(c *gin.Context, corrID string, userID, apiKeyIDVal, credits") {
		t.Fatal("llmRefundAndAbort must receive the API key ID")
	}
	if !strings.Contains(string(billingSource), "recordLLMRefundTxDetached(c, userID, 0, apiKeyIDVal, poolKeyIDVal") {
		t.Fatal("aborted LLM refunds must retain the API key ID")
	}
	if strings.Contains(string(llmSource), "llmRefundAndAbort(c, corrID, userID, totalHold") {
		t.Fatal("all llmRefundAndAbort callers must pass the API key ID")
	}
}

func TestUserSpendStatsUseSharedConsumptionTypes(t *testing.T) {
	apiKeySource, err := os.ReadFile("auth_api_key.go")
	if err != nil {
		t.Fatal(err)
	}
	statsSource, err := os.ReadFile("auth_stats.go")
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(string(statsSource), `const consumptionTransactionTypes = "'charge','hold','settle'"`) {
		t.Fatal("consumption transaction types must be defined once for user statistics")
	}
	if !strings.Contains(string(apiKeySource), "type IN (`+consumptionTransactionTypes+`)") {
		t.Fatal("API key spend statistics must use the shared consumption transaction types")
	}
	if !strings.Contains(string(apiKeySource), "WITH corr_keys AS") ||
		!strings.Contains(string(apiKeySource), "WHEN bt.type = 'refund' THEN COALESCE(ck.api_key_id, 0)") {
		t.Fatal("legacy refunds without an API key must be attributed by correlation ID")
	}
	adminSource, err := os.ReadFile("admin_stats.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, source := range [][]byte{statsSource, adminSource} {
		if !strings.Contains(string(source), "FROM dashboard_credit_daily") {
			t.Fatal("user dashboard and administrative user ranking must use request-attributed daily credits")
		}
	}
}
