package billing

import (
	"strings"
	"testing"
)

func TestInlineImageEstimateIndependentOfBase64Length(t *testing.T) {
	for _, shape := range []string{"messages", "input"} {
		for _, size := range []int{1 << 20, 10 << 20} {
			url := "data:image/png;base64," + strings.Repeat("A", size)
			part := map[string]interface{}{"type": "input_image", "image_url": url}
			if shape == "messages" {
				part = map[string]interface{}{"type": "image_url", "image_url": map[string]interface{}{"url": url}}
			}
			req := map[string]interface{}{shape: []interface{}{map[string]interface{}{"role": "user", "content": []interface{}{part}}}}
			got := EstimateTokensFromRequest(req)
			if got < 1500 || got > 1510 {
				t.Fatalf("%s %d: %d", shape, size, got)
			}
			part["type"] = "text"
			if EstimateTokensFromRequest(req) < int64(size/4) {
				t.Fatal("text was discounted")
			}
		}
	}
}
