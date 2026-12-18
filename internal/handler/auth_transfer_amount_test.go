package handler

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestUserTransferPrecision(t *testing.T) {
	mr := setupCreditLimiter(t)
	for _, amount := range []int64{-10000, 0, 1, 9999, 10000, 10001, 11000, 120000, 1000000, 1000001} {
		mr.FlushAll()
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Set("auth_type", "jwt")
		c.Set("user_id", int64(1))
		// Self-transfer stops valid amounts at the next check, before any DB access.
		body := fmt.Sprintf(`{"recipient_id":1,"credits":%d,"request_id":"transfer-amount-test"}`, amount)
		c.Request = httptest.NewRequest("POST", "/user/credits/transfer", strings.NewReader(body))
		new(AuthHandler).TransferCredits(c)
		want := "最少转赠 0.01"
		if amount == 10000 || amount == 120000 || amount == 1000000 {
			want = "转赠失败"
		}
		if w.Code != 400 || !strings.Contains(w.Body.String(), want) {
			t.Errorf("amount %d: unexpected response %d %s", amount, w.Code, w.Body.String())
		}
	}
}
