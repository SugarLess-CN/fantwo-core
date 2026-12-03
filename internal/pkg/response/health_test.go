package response

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

// 防的 bug（2026-12-03）：Health 丢掉 data 参数 → /health 返回空壳，
// 运维看不到依赖/WS/队列状态。
func TestHealthCarriesData(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("GET", "/health", nil)

	Health(c, gin.H{"status": "up", "websocket": gin.H{"connections": 3}})

	var got map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("非 JSON: %v", err)
	}
	if got["data"] == nil {
		t.Fatalf("data 丢失，实际响应: %s", w.Body.String())
	}
	ws, _ := got["data"].(map[string]interface{})["websocket"].(map[string]interface{})
	if ws == nil || ws["connections"] == nil {
		t.Fatalf("websocket 摘要缺失: %v", got["data"])
	}
	if got["timestamp"] == nil || got["timestamp"].(float64) == 0 {
		t.Errorf("timestamp 未填: %v", got["timestamp"])
	}
}
