package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"fanapi/internal/db"
	"fanapi/internal/inputaudit"
	"fanapi/internal/model"
	"fanapi/internal/protocol"
	"fanapi/internal/service"

	"github.com/gin-gonic/gin"
)

var errInputReview = errors.New("MIDCODE input review unavailable")

// Call the existing MIDCODE Responses channel internally. A public gateway
// request would create another user input record and charge somebody's wallet.
func ReviewInputBatch(ctx context.Context, instructions, input string) (string, error) {
	var ch model.Channel
	found, err := db.Engine.Context(ctx).Where("model=? AND type='llm' AND is_active AND protocol='responses' AND base_url=? AND key_pool_id>0", inputaudit.AIModel, "https://pool.midcode.cc/v1").Get(&ch)
	if err != nil || !found || ch.Method != "POST" || ch.RequestScript != "" || ch.ResponseScript != "" {
		return "", errInputReview
	}
	key, err := service.GetOrAssignPoolKey(ctx, ch.KeyPoolID, 0)
	if err != nil || key == nil || key.BaseURLOverride != "" {
		return "", errInputReview
	}
	payload := map[string]any{
		"model": inputaudit.AIModel, "instructions": instructions, "input": []any{map[string]any{"role": "user", "content": []any{map[string]string{"type": "input_text", "text": input}}}},
		"stream": true, "store": false, "max_output_tokens": 2400,
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "/v1/responses", nil)
	if err != nil {
		return "", errInputReview
	}
	c := &gin.Context{Request: req}
	c.Set(llmRouteContextKey, "/v1/responses")
	c.Set("internal_input_review", true)
	_, resp, err := sendLLMRequest(c, &ch, payload, key, protocolResponses, inputaudit.AIModel, true)
	if err != nil {
		return "", errInputReview
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%w: HTTP %d", errInputReview, resp.StatusCode)
	}
	return readReviewResponse(resp.Body)
}

func readReviewResponse(body io.Reader) (string, error) {
	const limit = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil || len(raw) > limit {
		return "", errInputReview
	}
	// The general converter can synthesize a completion after a disconnect.
	if !json.Valid(raw) && !bytes.Contains(raw, []byte("response.completed")) {
		return "", errInputReview
	}
	raw, _, err = protocol.ConvertSSEToSyncResponse(raw, protocol.ProtocolResponses)
	var result struct {
		Status string `json:"status"`
		Output []struct {
			Type    string `json:"type"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"output"`
	}
	if err != nil || json.Unmarshal(raw, &result) != nil || result.Status != "completed" {
		return "", errInputReview
	}
	var text strings.Builder
	for _, o := range result.Output {
		if o.Type == "message" {
			for _, c := range o.Content {
				if c.Type == "output_text" {
					text.WriteString(c.Text)
				}
			}
		}
	}
	if text.Len() == 0 {
		return "", errInputReview
	}
	return text.String(), nil
}
