package monitor

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestJournalQueryNeedsRoot(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/admin/monitor/logs/query?driver=journald", nil)
	(&handler{}).QueryLogs(c)
	require.Equal(t, http.StatusForbidden, w.Code)
}
