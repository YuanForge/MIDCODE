package handler

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"strings"

	"fanapi/internal/model"
	"fanapi/internal/upstream"

	"github.com/gin-gonic/gin"
)

const alphaSearchRoute = "/v1/alpha/search"

// AlphaSearchProxy handles Codex standalone searches using the caller's authorized Responses routes.
// @Summary 独立网页搜索
// @Description 按成功的搜索请求计费，每次 0.01 元。仅支持已接入搜索的 Responses 模型，返回原始搜索结果。
// @Tags LLM
// @Accept json
// @Produce json
// @Security ApiKeyAuth
// @Param body body model.AlphaSearchRequest true "搜索请求，必须包含字符串 model，可包含 id、input、commands 和 settings"
// @Success 200 {object} model.AlphaSearchResponse "搜索结果"
// @Failure 400 {object} model.APIErrorResponse "搜索参数错误"
// @Failure 402 {object} model.APIErrorResponse "余额不足"
// @Failure 404 {object} model.APIErrorResponse "该模型没有可用的搜索渠道"
// @Router /v1/alpha/search [post]
// @Router /alpha/search [post]
func AlphaSearchProxy(c *gin.Context) {
	if c.GetInt64("api_key_id") <= 0 {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "API key required"})
		return
	}
	if c.Query("channel_id") != "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请使用公开模型名，不支持 channel_id"})
		return
	}
	c.Set("client_proto", protocolResponses)
	c.Set(llmRouteContextKey, alphaSearchRoute)
	llmProxy(c)
}

// Standalone search has its own wire schema. Preserve arbitrary fields and exact
// numbers, but reject streaming and channel selection before billing.
func decodeAlphaSearch(body []byte) (map[string]any, error) {
	var req map[string]any
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if !json.Valid(body) || dec.Decode(&req) != nil || req == nil {
		return nil, errors.New("搜索请求必须为 JSON 对象")
	}
	name, _ := req["model"].(string)
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, errors.New("model 必须为非空字符串")
	}
	if _, ok := req["channel_id"]; ok {
		return nil, errors.New("请使用公开模型名，不支持 channel_id")
	}
	if v, ok := req["stream"]; ok && v != false {
		return nil, errors.New("独立搜索不支持流式响应")
	}
	delete(req, "stream")
	req["model"] = name
	return req, nil
}

// An explicit HTTPS origin opts the Sub2API pool in. Never send a search to a
// different Responses provider, including on a per-key URL override or retry.
func alphaSearchURL(base string) string {
	origin := strings.TrimRight(strings.TrimSpace(os.Getenv("ALPHA_SEARCH_ORIGIN")), "/")
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" ||
		!strings.EqualFold(u.Scheme+"://"+u.Host, origin) {
		return ""
	}
	switch strings.TrimRight(u.Path, "/") {
	case "", "/v1", "/v1/responses", "/responses", "/alpha/search", alphaSearchRoute:
		u.Path, u.RawPath = alphaSearchRoute, ""
		return u.String()
	default:
		return ""
	}
}

func alphaSearchChannels(channels []model.Channel) []model.Channel {
	allowed := make([]model.Channel, 0, len(channels))
	for _, ch := range channels {
		if !ch.IsActive || effectiveProtocol(&ch) != protocolResponses || ch.KeyPoolID <= 0 ||
			(ch.Method != "" && ch.Method != http.MethodPost) || alphaSearchURL(ch.BaseURL) == "" ||
			ch.RequestScript != "" || ch.ResponseScript != "" {
			continue
		}
		// Mutate a private copy only. The same channel still handles token-priced
		// Responses traffic and may have passthrough enabled for those requests.
		ch.PassthroughBody, ch.PassthroughHeaders = false, false
		ch.BillingType = "count"
		ch.BillingConfig = model.JSON{"price_per_call": int64(creditsPerYuan / 100), "cost_per_call": ch.BillingConfig["alpha_search_cost_per_call"]}
		allowed = append(allowed, ch)
	}
	return allowed
}

func prepareAlphaSearchAttempt(ch *model.Channel, key *model.PoolKey, source map[string]any, resolvedModel string) (llmUpstreamAttempt, error) {
	if key == nil || strings.TrimSpace(key.Value) == "" || effectiveProtocol(ch) != protocolResponses {
		return llmUpstreamAttempt{}, newLLMUpstreamPreparationError(http.StatusServiceUnavailable, errors.New("搜索号池不可用"))
	}
	target := alphaSearchURL(upstream.BaseURLForPoolKey(ch.BaseURL, key.BaseURLOverride))
	if target == "" {
		return llmUpstreamAttempt{}, newLLMUpstreamPreparationError(http.StatusServiceUnavailable, errors.New("当前号池不支持独立搜索"))
	}
	request := maps.Clone(source)
	request["model"] = resolvedModel
	return llmUpstreamAttempt{
		Target:   llmUpstreamTarget{URL: target, Protocol: protocolResponses, Dynamic: true},
		Protocol: protocolResponses, Request: request,
	}, nil
}

func setAlphaSearchHeaders(dst, src *http.Request) {
	dst.Header.Set("Content-Type", "application/json")
	dst.Header.Set("Accept", "application/json")
	for _, name := range []string{"User-Agent", "Originator", "Version", "X-Codex-Turn-Metadata"} {
		if value := src.Header.Get(name); value != "" {
			dst.Header.Set(name, value)
		}
	}
	if feature := src.URL.Query().Get("feature"); feature != "" {
		q := dst.URL.Query()
		q.Set("feature", feature)
		dst.URL.RawQuery = q.Encode()
	}
}

func readAlphaSearchResult(reader io.Reader) ([]byte, error) {
	const limit = 32 << 20
	body, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil || len(body) > limit {
		return nil, errors.New("读取上游搜索结果失败")
	}
	var result struct {
		Output          string `json:"output"`
		EncryptedOutput string `json:"encrypted_output"`
		Error           any    `json:"error"`
		Success         *bool  `json:"success"`
		Status          string `json:"status"`
	}
	if json.Unmarshal(body, &result) != nil || result.Error != nil ||
		(result.Success != nil && !*result.Success) ||
		(result.Status != "" && result.Status != "completed" && result.Status != "success" && result.Status != "ok") ||
		(strings.TrimSpace(result.Output) == "" && strings.TrimSpace(result.EncryptedOutput) == "") {
		return nil, errors.New("上游未返回有效搜索结果")
	}
	return body, nil
}
