package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
)

func TestAPIKeyOptionsPreserveIDs(t *testing.T) {
	mock := preferenceTestDB(t)
	rows := sqlmock.NewRows([]string{"id", "name"}).AddRow(42, "A").AddRow(17, "B")
	mock.ExpectQuery("SELECT .* FROM .*api_keys.* WHERE .*user_id.*").WithArgs(int64(7)).WillReturnRows(rows)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/user/apikeys?view=options", nil)
	c.Set("user_id", int64(7))
	(&AuthHandler{}).ListAPIKeys(c)
	if w.Code != http.StatusOK || w.Body.String() != `{"api_keys":[{"id":42,"name":"A"},{"id":17,"name":"B"}]}` {
		t.Fatalf("unexpected key options: %d %s", w.Code, w.Body.String())
	}
}
