package billing

import (
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"sync"

	"fanapi/internal/model"
)

const (
	TierStandard = "standard"
	TierFast     = "fast"
)

var (
	vipDiscountLookupMu sync.RWMutex
	vipDiscountLookup   func(string) int64
)

func RegisterVIPDiscountLookup(fn func(string) int64) {
	vipDiscountLookupMu.Lock()
	defer vipDiscountLookupMu.Unlock()
	vipDiscountLookup = fn
}

// Calc 根据请求参数计算预扣费用。
//
// 返回值：
//   - inputHold：输入部分的预扣金额（credits）
//   - outputHold：输出部分的预扣金额（credits）
//
// 对于 token 类型：
//   - 若 billing_config.input_from_response = true，则输入费由响应 usage 字段结算，
//     inputHold 为基于消息内容长度的估算值（防止余额耗尽）；
//   - 否则从请求中精确计算输入 token 数。
//
// 对于其他类型（image/video/audio/count/custom）：
//   - 在请求时即可精确计算全部费用，outputHold 始终为 0，无需结算退差。
func Calc(ch *model.Channel, req map[string]interface{}) (inputHold int64, outputHold int64, err error) {
	return CalcForUser(ch, req, "")
}

// CalcForUser 与 Calc 相同，但支持用户分组定价。
// userGroup 为空时使用渠道默认价。billing_config 中可通过 "pricing_groups" 字段覆盖：
//
//	{
//	  "input_price_per_1m_tokens": 15,
//	  "output_price_per_1m_tokens": 60,
//	  "pricing_groups": {
//	    "vip": {"input_price_per_1m_tokens": 8, "output_price_per_1m_tokens": 32}
//	  }
//	}
func CalcForUser(ch *model.Channel, req map[string]interface{}, userGroup string) (inputHold int64, outputHold int64, err error) {
	return CalcForUserWithTier(ch, req, userGroup, TierStandard)
}

// CalcForUserWithTier calculates the pre-consume amount using the effective
// user price for the requested service tier.
func CalcForUserWithTier(ch *model.Channel, req map[string]interface{}, userGroup, tier string) (inputHold int64, outputHold int64, err error) {
	cfg := EffectivePricingConfigForTier(ChannelContextConfig(ch), userGroup, tier)
	data := map[string]map[string]interface{}{"request": req}

	switch ch.BillingType {
	case "token":
		return calcToken(cfg, data)
	case "image":
		cost, e := calcImage(cfg, data)
		return cost, 0, e
	case "video":
		cost, e := calcVideo(cfg, data)
		return cost, 0, e
	case "audio":
		cost, e := calcAudio(cfg, data)
		return cost, 0, e
	case "count":
		cost, e := calcCount(cfg)
		return cost, 0, e
	default:
		return 0, 0, fmt.Errorf("未知计费类型: %s", ch.BillingType)
	}
}

// applyGroupPricing merges group-specific pricing fields on top of the base cfg.
func applyGroupPricing(cfg map[string]interface{}, group string) map[string]interface{} {
	if group == "" {
		return cfg
	}
	pgs, ok := cfg["pricing_groups"].(map[string]interface{})
	if !ok {
		return cfg
	}
	overrides, ok := pgs[group].(map[string]interface{})
	if !ok {
		return cfg
	}
	// shallow merge: override only the pricing keys present in the group config
	merged := make(map[string]interface{}, len(cfg))
	for k, v := range cfg {
		merged[k] = v
	}
	for k, v := range overrides {
		merged[k] = v
	}
	return merged
}

func EffectivePricingConfig(cfg map[string]interface{}, group string) map[string]interface{} {
	return applyVIPDiscount(applyGroupPricing(cfg, group), group)
}

// EffectivePricingConfigForTier resolves group/VIP pricing first, then applies
// the channel-specific fast multiplier. This preserves the same discount and
// margin relationship for standard and fast requests.
func EffectivePricingConfigForTier(cfg map[string]interface{}, group, tier string) map[string]interface{} {
	effective := EffectivePricingConfig(cfg, group)
	if NormalizeTier(tier) != TierFast {
		return effective
	}
	return applyFastRatio(effective, priceRatioKeys)
}

var priceRatioKeys = []string{
	"input_price_per_1m_tokens",
	"output_price_per_1m_tokens",
	"cache_creation_price_per_1m_tokens",
	"cache_read_price_per_1m_tokens",
}

var costRatioKeys = []string{
	"input_cost_per_1m_tokens",
	"output_cost_per_1m_tokens",
	"cache_creation_cost_per_1m_tokens",
	"cache_read_cost_per_1m_tokens",
}

func NormalizeTier(tier string) string {
	if strings.EqualFold(strings.TrimSpace(tier), TierFast) {
		return TierFast
	}
	return TierStandard
}

func RequestedTier(req map[string]interface{}) string {
	if req == nil {
		return TierStandard
	}
	if value, _ := req["speed"].(string); strings.EqualFold(strings.TrimSpace(value), TierFast) {
		return TierFast
	}
	if value, _ := req["service_tier"].(string); strings.EqualFold(strings.TrimSpace(value), "priority") || strings.EqualFold(strings.TrimSpace(value), TierFast) {
		return TierFast
	}
	return TierStandard
}

// ActualTier resolves the upstream tier reported in normalized usage. When the
// upstream omits the field (for example after an interrupted stream), it falls
// back to the requested tier and reports confirmed=false.
func ActualTier(requested string, usage map[string]interface{}) (tier string, confirmed bool) {
	if usage != nil {
		if speed, _ := usage["actual_speed"].(string); speed != "" {
			switch strings.ToLower(strings.TrimSpace(speed)) {
			case TierFast:
				return TierFast, true
			case TierStandard:
				return TierStandard, true
			}
		}
		if serviceTier, _ := usage["actual_service_tier"].(string); serviceTier != "" {
			switch strings.ToLower(strings.TrimSpace(serviceTier)) {
			case "priority", TierFast:
				return TierFast, true
			case "default", TierStandard:
				return TierStandard, true
			}
		}
	}
	return NormalizeTier(requested), false
}

func FastRatio(ch *model.Channel) (float64, bool) {
	if ch == nil || ch.BillingConfig == nil {
		return 0, false
	}
	ratio, ok := configNumberFloat64(ch.BillingConfig["fast_ratio"])
	if !ok || math.IsNaN(ratio) || math.IsInf(ratio, 0) || ratio <= 0 || ratio > 100 {
		return 0, false
	}
	return ratio, true
}

func applyFastRatio(cfg map[string]interface{}, keys []string) map[string]interface{} {
	ratio, ok := configNumberFloat64(cfg["fast_ratio"])
	if !ok || math.IsNaN(ratio) || math.IsInf(ratio, 0) || ratio <= 0 || ratio > 100 {
		return cfg
	}
	merged := cloneConfigMap(cfg)
	for _, key := range keys {
		value, exists := merged[key]
		if !exists {
			continue
		}
		n, ok := configNumberInt64(value)
		if !ok || n <= 0 {
			continue
		}
		merged[key] = multiplyCreditsByRatioCeil(n, ratio)
	}
	return merged
}

func configNumberFloat64(value interface{}) (float64, bool) {
	switch n := value.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case int32:
		return float64(n), true
	case uint:
		return float64(n), true
	case uint64:
		return float64(n), true
	case json.Number:
		parsed, err := n.Float64()
		return parsed, err == nil
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(n), 64)
		return parsed, err == nil
	default:
		return 0, false
	}
}

func multiplyCreditsByRatioCeil(credits int64, ratio float64) int64 {
	if credits <= 0 || ratio <= 0 {
		return 0
	}
	value := math.Ceil(float64(credits) * ratio)
	if value >= float64(math.MaxInt64) {
		return math.MaxInt64
	}
	return int64(value)
}

func modelNameForPricing(ch *model.Channel, req map[string]interface{}) string {
	if req != nil {
		if v, ok := req["model"].(string); ok && strings.TrimSpace(v) != "" {
			return v
		}
	}
	if ch == nil {
		return ""
	}
	if strings.TrimSpace(ch.Model) != "" {
		return ch.Model
	}
	return ch.DisplayName
}

func defaultCacheReadRatio(proto, modelName string) float64 {
	switch strings.ToLower(strings.TrimSpace(proto)) {
	case "claude":
		return 0.10
	case "gemini":
		return 0.10
	}

	modelName = strings.ToLower(strings.TrimSpace(modelName))
	switch {
	case strings.Contains(modelName, "gpt-5"):
		return 0.10
	case strings.Contains(modelName, "gpt-4.1"):
		return 0.25
	default:
		return 0.50
	}
}

func applyVIPDiscount(cfg map[string]interface{}, group string) map[string]interface{} {
	if group == "" || cfg == nil {
		return cfg
	}
	return discountedConfig(cfg, lookupVIPDiscountBps(group))
}

// EffectivePricingConfigWithDiscount uses the active VIP rate already loaded by the catalog.
func EffectivePricingConfigWithDiscount(cfg map[string]interface{}, group string, bps int64) map[string]interface{} {
	if group == "" || cfg == nil {
		return cfg
	}
	return discountedConfig(applyGroupPricing(cfg, group), bps)
}

func discountedConfig(cfg map[string]interface{}, discountBps int64) map[string]interface{} {
	if discountBps <= 0 || discountBps >= 10000 {
		return cfg
	}
	merged := cloneConfigMap(cfg)
	discountPriceFields(merged, discountBps)
	return merged
}

func lookupVIPDiscountBps(group string) int64 {
	vipDiscountLookupMu.RLock()
	fn := vipDiscountLookup
	vipDiscountLookupMu.RUnlock()
	if fn == nil {
		return 10000
	}
	return fn(group)
}

func cloneConfigMap(cfg map[string]interface{}) map[string]interface{} {
	merged := make(map[string]interface{}, len(cfg))
	for key, value := range cfg {
		merged[key] = value
	}
	return merged
}

func discountPriceFields(cfg map[string]interface{}, discountBps int64) {
	for _, key := range []string{
		"input_price_per_1m_tokens",
		"output_price_per_1m_tokens",
		"cache_creation_price_per_1m_tokens",
		"cache_read_price_per_1m_tokens",
		"base_price",
		"default_size_price",
		"price_per_second",
		"price_per_call",
		"price_per_count",
	} {
		discountConfigNumber(cfg, key, discountBps)
	}
	if raw, ok := cfg["size_prices"]; ok {
		if discounted, changed := discountNumericMap(raw, discountBps); changed {
			cfg["size_prices"] = discounted
		}
	}
}

func discountConfigNumber(cfg map[string]interface{}, key string, discountBps int64) {
	value, ok := cfg[key]
	if !ok {
		return
	}
	n, ok := configNumberInt64(value)
	if !ok || n <= 0 {
		return
	}
	cfg[key] = multiplyCreditsByBpsCeil(n, discountBps)
}

func discountNumericMap(raw interface{}, discountBps int64) (map[string]interface{}, bool) {
	values, ok := raw.(map[string]interface{})
	if !ok {
		if typed, ok := raw.(model.JSON); ok {
			values = map[string]interface{}(typed)
		} else {
			return nil, false
		}
	}
	changed := false
	out := make(map[string]interface{}, len(values))
	for key, value := range values {
		n, ok := configNumberInt64(value)
		if ok && n > 0 {
			out[key] = multiplyCreditsByBpsCeil(n, discountBps)
			changed = true
			continue
		}
		out[key] = value
	}
	return out, changed
}

func configNumberInt64(value interface{}) (int64, bool) {
	n, err := ToInt64(value)
	return n, err == nil
}

func multiplyCreditsByBpsCeil(credits int64, bps int64) int64 {
	if credits <= 0 || bps <= 0 {
		return 0
	}
	product := credits * bps
	if product/credits == bps {
		return (product + 9999) / 10000
	}
	productBig := new(big.Int).Mul(big.NewInt(credits), big.NewInt(bps))
	productBig.Add(productBig, big.NewInt(9999))
	productBig.Div(productBig, big.NewInt(10000))
	if !productBig.IsInt64() {
		return math.MaxInt64
	}
	return productBig.Int64()
}

// CalcActualCost 根据请求 + SSE 响应中的实际用量计算真实总费用（仅用于 LLM token 类型结算）。
//
// 无论 input_from_response 如何，结算值始终包含输入 + 输出两部分：
//   - input_from_response=false：优先从 metric_paths.input_tokens 配置路径获取请求侧 token 数；
//     若路径不存在（GPT / Claude / Gemini 等标准 API 均无请求侧 token 字段），则自动降级到
//     响应 usage.prompt_tokens（实际值），最后才使用字符估算兜底。
//   - input_from_response=true：直接从响应 usage 字段读取实际输入 token 数。
func CalcActualCost(ch *model.Channel, req, resp map[string]interface{}) (int64, error) {
	return CalcActualCostForUser(ch, req, resp, "")
}

func CalcActualCostForUser(ch *model.Channel, req, resp map[string]interface{}, userGroup string) (int64, error) {
	return CalcActualCostForUserWithTier(ch, req, resp, userGroup, TierStandard)
}

func CalcActualCostForUserWithTier(ch *model.Channel, req, resp map[string]interface{}, userGroup, tier string) (int64, error) {
	if ch.BillingType != "token" {
		return 0, nil
	}
	cfg := EffectivePricingConfigForTier(ChannelContextConfig(ch), userGroup, tier)
	if getBool(cfg, "gpt_context_pricing") {
		return calcGPTContextCost(cfg, resp, false)
	}
	data := map[string]map[string]interface{}{"request": req, "response": resp}

	outputPricePer1m := getInt64Val(cfg, "output_price_per_1m_tokens")
	inputPricePer1m := getInt64Val(cfg, "input_price_per_1m_tokens")

	// 从响应获取实际输出 token 数
	outputPath := getStr(cfg, "metric_paths.output_tokens", "response.usage.completion_tokens")
	outputTokens, _ := getInt64FromData(data, outputPath)
	outputCost := int64(math.Ceil(float64(outputTokens) * float64(outputPricePer1m) / 1000000))

	// 缓存计费说明：
	//
	// OpenAI / Gemini 协议：
	//   - prompt_tokens（或 promptTokenCount）**包含**缓存命中的 token（cached 是其子集）。
	//   - 正确做法：先从 inputTokens 中扣除 cacheReadTokens，再按常规价计算；
	//     cacheReadTokens 单独按折扣价（默认 0.5x）计算。
	//   - 若不扣除，缓存 token 会被按"1.0x + 0.5x = 1.5x"收费，严重超收。
	//
	// Claude 协议：
	//   - input_tokens **不含**缓存 token（cache_creation / cache_read 是独立字段）。
	//   - 正确做法：inputTokens 按常规价，cacheCreateTokens 按 1.25x，cacheReadTokens 按 0.1x，
	//     三者互不重叠，无需扣除。
	//
	// 结论：只有 OpenAI / Gemini 协议需要先扣除 cacheReadTokens 再计算基础输入费用。
	proto := ch.Protocol
	if proto == "" {
		proto = "openai"
	}
	pricingModel := modelNameForPricing(ch, req)
	// openaiStyleCache 表示输入 token 已将缓存命中计入其中，需先扣除 cacheReadTokens
	// 再计算基础输入费用。
	// OpenAI Chat Completions: prompt_tokens 包含 cached_tokens
	// OpenAI Responses: input_tokens 包含 input_tokens_details.cached_tokens
	// Gemini: promptTokenCount 包含 cachedContentTokenCount
	openaiStyleCache := proto == "openai" || proto == "gemini" || proto == "responses"

	cacheCreatePricePer1m := getInt64Val(cfg, "cache_creation_price_per_1m_tokens")
	if cacheCreatePricePer1m == 0 && inputPricePer1m > 0 {
		// Claude cache write = 1.25x input；OpenAI/Gemini 无写入缓存计费，此处默认也用 1.25x
		cacheCreatePricePer1m = int64(math.Ceil(float64(inputPricePer1m) * 1.25))
	}
	cacheReadPricePer1m := getInt64Val(cfg, "cache_read_price_per_1m_tokens")
	if cacheReadPricePer1m == 0 && inputPricePer1m > 0 {
		// 各协议缓存读取默认倍率不同，不设置时按协议取合理默认值：
		//   Claude  : 0.10x（$0.30/$3，缓存读取大幅折扣）
		//   Gemini  : 0.25x（Context Caching 官方折扣）
		//   OpenAI  : 0.50x（Prompt Caching 官方折扣，如 gpt-4o）
		cacheReadRatio := defaultCacheReadRatio(proto, pricingModel)
		cacheReadPricePer1m = int64(math.Ceil(float64(inputPricePer1m) * cacheReadRatio))
	}
	cacheCreateTokens, _ := getInt64FromData(data, "response.usage.cache_creation_tokens")
	cacheReadTokens, _ := getInt64FromData(data, "response.usage.cache_read_tokens")
	cacheCost := int64(math.Ceil(float64(cacheCreateTokens)*float64(cacheCreatePricePer1m)/1000000)) +
		int64(math.Ceil(float64(cacheReadTokens)*float64(cacheReadPricePer1m)/1000000))

	// calcInputCost 计算基础输入费用：
	// OpenAI/Gemini 协议下，inputTokens 已包含缓存 token，需先扣除再按正常价计费。
	calcInputCost := func(inputTokens int64) int64 {
		base := inputTokens
		if openaiStyleCache && cacheReadTokens > 0 {
			base -= cacheReadTokens
			if base < 0 {
				base = 0
			}
		}
		return int64(math.Ceil(float64(base) * float64(inputPricePer1m) / 1000000))
	}

	if !getBool(cfg, "input_from_response") {
		// 输入 token 数优先从请求侧配置路径获取（如某些 API 在请求中预写 token 数）。
		// 若请求中不存在该字段（GPT/Claude/Gemini 等标准 API 均如此），则降级到响应
		// usage 中的实际 prompt_tokens，最后才使用字符估算兜底。
		// 这确保 GPT 等渠道在结算阶段按实际 prompt_tokens 而非估算值计费，与
		// input_from_response=true 效果相同，但保持对显式设置请求侧路径的渠道的兼容。
		inputPath := getStr(cfg, "metric_paths.input_tokens", "request.input_tokens")
		inputTokens, err := getInt64FromData(data, inputPath)
		if err != nil {
			// 请求中不含精确 token 数时，尝试从响应 usage 读取实际值（更精确）
			if respTokens, respErr := getInt64FromData(data, "response.usage.prompt_tokens"); respErr == nil && respTokens > 0 {
				inputTokens = respTokens
			} else {
				inputTokens = estimateTokensFromMessages(req)
			}
		}
		return calcInputCost(inputTokens) + outputCost + cacheCost, nil
	}

	// input_from_response=true：从响应 usage 中获取实际输入 token 数
	inputPath := getStr(cfg, "metric_paths.input_tokens", "response.usage.prompt_tokens")
	inputTokens, _ := getInt64FromData(data, inputPath)
	return calcInputCost(inputTokens) + outputCost + cacheCost, nil
}

// ---- 各计费类型内部计算函数 ----

// calcToken 计算 LLM token 类型的预扣费用。
// 预扣仅包含输入费用；输出费在结算时按实际 token 数计算。
func calcToken(cfg map[string]interface{}, data map[string]map[string]interface{}) (int64, int64, error) {
	inputPricePer1m := getInt64Val(cfg, "input_price_per_1m_tokens")

	if getBool(cfg, "input_from_response") {
		// 输入费延迟到响应结算，预扣时用消息内容长度估算，避免余额不足风险
		// 输出费不预扣，结算时根据实际 token 数计算
		inputEst := estimateTokensFromMessages(data["request"])
		inputPricePer1m = getInt64Val(ContextPricingConfig(cfg, inputEst), "input_price_per_1m_tokens")
		inputHold := int64(math.Ceil(float64(inputEst) * float64(inputPricePer1m) / 1000000))
		return inputHold, 0, nil
	}

	// 从请求字段精确获取输入 token 数；输出费不预扣，结算时按实际用量扣除
	inputPath := getStr(cfg, "metric_paths.input_tokens", "request.input_tokens")
	inputTokens, err := getInt64FromData(data, inputPath)
	if err != nil {
		// 路径不存在时降级为消息估算
		inputTokens = estimateTokensFromMessages(data["request"])
	}
	inputPricePer1m = getInt64Val(ContextPricingConfig(cfg, inputTokens), "input_price_per_1m_tokens")
	inputCost := int64(math.Ceil(float64(inputTokens) * float64(inputPricePer1m) / 1000000))
	return inputCost, 0, nil
}

// calcImage 根据请求中的 size 档位、宽高比、数量计算图片生成费用。
//
// 支持两种定价模式（billing_config 示例见下）：
//
// 模式一：size_prices（按档位字符串直接定价，推荐用于各档位成本明确的场景）
//
//	{
//	  "size_prices": { "1k": 5000, "2k": 15000, "4k": 50000 },
//	  "default_size_price": 50000,   // size 不在映射中时的兜底价
//	  "metric_paths": { "size": "request.size", "count": "request.n" }
//	}
//
// 模式二：base_price + resolution_tiers（按像素总数分档乘以倍率）
//
//	{
//	  "base_price": 10000,
//	  "resolution_tiers": [{"max_pixels":1048576,"multiplier":1.0}, ...],
//	  "metric_paths": { "size": "request.size", "aspect_ratio": "request.aspect_ratio", "count": "request.n" }
//	}
func calcImage(cfg map[string]interface{}, data map[string]map[string]interface{}) (int64, error) {
	sizePath := getStr(cfg, "metric_paths.size", "request.size")
	countPath := getStr(cfg, "metric_paths.count", "request.n")

	sizeStr := getStrFromData(data, sizePath)
	count, err := getInt64FromData(data, countPath)
	if err != nil || count == 0 {
		count = 1
	}

	// 模式一：size_prices 映射表（按 size 字符串直接定价）
	if sizePricesRaw, ok := cfg["size_prices"]; ok {
		b, _ := json.Marshal(sizePricesRaw)
		var sizePrices map[string]int64
		if json.Unmarshal(b, &sizePrices) == nil {
			sizeKey := strings.ToLower(strings.TrimSpace(sizeStr))
			if price, found := sizePrices[sizeKey]; found {
				return price * count, nil
			}
			// 兜底：default_size_price
			if def := getInt64Val(cfg, "default_size_price"); def > 0 {
				return def * count, nil
			}
			// 取映射中最大的价格作为最终兜底
			var maxPrice int64
			for _, p := range sizePrices {
				if p > maxPrice {
					maxPrice = p
				}
			}
			return maxPrice * count, nil
		}
	}

	// 模式二：base_price + resolution_tiers（原有逻辑，按像素分档乘倍率）
	ratioPath := getStr(cfg, "metric_paths.aspect_ratio", "request.aspect_ratio")
	ratioStr := getStrFromData(data, ratioPath)
	pixels := ParseSizeToPixels(sizeStr, ratioStr)
	multiplier := resolutionMultiplier(cfg, pixels)
	basePrice := getInt64Val(cfg, "base_price")
	return int64(float64(basePrice) * multiplier * float64(count)), nil
}

// calcVideo 根据请求中的 size 档位、宽高比、时长计算视频生成费用。
// size（"720p"/"1080p"/"2k"/"4k"）与 aspect_ratio（如 "9:16"）共同决定实际像素数，乘以时长和倍率。
func calcVideo(cfg map[string]interface{}, data map[string]map[string]interface{}) (int64, error) {
	sizePath := getStr(cfg, "metric_paths.size", "request.size")
	ratioPath := getStr(cfg, "metric_paths.aspect_ratio", "request.aspect_ratio")
	durPath := getStr(cfg, "metric_paths.duration", "request.duration")

	sizeStr := getStrFromData(data, sizePath)
	ratioStr := getStrFromData(data, ratioPath)
	duration, _ := getInt64FromData(data, durPath)

	pixels := ParseSizeToPixels(sizeStr, ratioStr)
	multiplier := resolutionMultiplier(cfg, pixels)
	pricePerSec := getInt64Val(cfg, "price_per_second")
	return int64(float64(pricePerSec) * float64(duration) * multiplier), nil
}

// calcAudio 根据请求中的时长计算音频生成费用。
func calcAudio(cfg map[string]interface{}, data map[string]map[string]interface{}) (int64, error) {
	durPath := getStr(cfg, "metric_paths.duration", "request.duration")
	duration, _ := getInt64FromData(data, durPath)
	pricePerSec := getInt64Val(cfg, "price_per_second")
	return pricePerSec * duration, nil
}

// calcCount 按次固定收费。
func calcCount(cfg map[string]interface{}) (int64, error) {
	return getInt64Val(cfg, "price_per_call"), nil
}

// ---- 辅助函数 ----

// resolutionMultiplier 根据像素数从分辨率分档配置中匹配倍率。
func resolutionMultiplier(cfg map[string]interface{}, pixels int64) float64 {
	tiersRaw, ok := cfg["resolution_tiers"]
	if !ok {
		return 1.0
	}
	b, _ := json.Marshal(tiersRaw)
	var tiers []struct {
		MaxPixels  int64   `json:"max_pixels"`
		Multiplier float64 `json:"multiplier"`
	}
	if err := json.Unmarshal(b, &tiers); err != nil {
		return 1.0
	}
	for _, t := range tiers {
		if pixels <= t.MaxPixels {
			return t.Multiplier
		}
	}
	if len(tiers) > 0 {
		return tiers[len(tiers)-1].Multiplier
	}
	return 1.0
}

// estimateTokensFromMessages 通过遍历请求 messages（OpenAI/Claude 格式）或 contents（Gemini 格式）
// 字段的字符总长度估算 token 数（约 4 字符 = 1 token）。
// 当无法从请求直接获取 input_tokens 时作为备用估算。
func estimateTokensFromMessages(req map[string]interface{}) int64 {
	if req == nil {
		return 0
	}
	// 优先读 messages（OpenAI / Claude 格式），没有时尝试 contents（Gemini 原生格式），
	// 再没有时尝试 input（OpenAI Responses API / Codex CLI 格式）。
	var payload interface{}
	if msgs, ok := req["messages"]; ok {
		payload = msgs
	} else if contents, ok := req["contents"]; ok {
		payload = contents
	} else if inp, ok := req["input"]; ok {
		payload = inp
	} else {
		return 0
	}
	// Responses API 的 instructions 字段相当于 system message，也需纳入估算。
	if inst, ok := req["instructions"].(string); ok && inst != "" {
		return int64(math.Ceil(float64(countStringLen(payload)+int64(len(inst))) / 4.0 * 1.2))
	}
	totalChars := countStringLen(payload)
	if totalChars == 0 {
		return 0
	}
	// 4 字符估算为 1 token，并乘以 1.2 留出余量
	return int64(math.Ceil(float64(totalChars) / 4.0 * 1.2))
}

// EstimateTokensFromRequest 是 estimateTokensFromMessages 的公开版本，供 handler 层在
// 用户中断时基于请求内容估算 prompt_tokens。
func EstimateTokensFromRequest(req map[string]interface{}) int64 {
	return estimateTokensFromMessages(req)
}

// countStringLen 递归统计任意 JSON 结构中所有字符串值的字节长度。
func countStringLen(v interface{}) int64 {
	switch val := v.(type) {
	case string:
		return int64(len(val))
	case []interface{}:
		var total int64
		for _, item := range val {
			total += countStringLen(item)
		}
		return total
	case map[string]interface{}:
		var total int64
		for key, item := range val {
			if key == "image_url" && inlineImagePart(val) {
				// Budget roughly 1,500 image tokens while upstream usage is unavailable.
				total += 5000
				continue
			}
			total += countStringLen(item)
		}
		return total
	}
	return 0
}

func inlineImagePart(part map[string]interface{}) bool {
	kind, _ := part["type"].(string)
	var url string
	switch kind {
	case "input_image":
		url, _ = part["image_url"].(string)
	case "image_url":
		image, _ := part["image_url"].(map[string]interface{})
		url, _ = image["url"].(string)
	default:
		return false
	}
	return len(url) >= len("data:image/") && strings.EqualFold(url[:len("data:image/")], "data:image/")
}
func getInt64FromData(data map[string]map[string]interface{}, path string) (int64, error) {
	v, err := Extract(data, path)
	if err != nil {
		return 0, err
	}
	return ToInt64(v)
}

// getStrFromData 从 data 的点分隔路径中提取字符串值，路径不存在或类型不符时返回空字符串。
func getStrFromData(data map[string]map[string]interface{}, path string) string {
	v, err := Extract(data, path)
	if err != nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func getInt64Val(cfg map[string]interface{}, key string) int64 {
	v, ok := cfg[key]
	if !ok {
		return 0
	}
	n, _ := ToInt64(v)
	return n
}

// getBool 从 billing_config 中读取布尔值开关。
func getBool(cfg map[string]interface{}, key string) bool {
	v, ok := cfg[key]
	if !ok {
		return false
	}
	b, ok := v.(bool)
	return ok && b
}

// getStr 从 billing_config 中读取字符串（支持点分隔嵌套路径）。
func getStr(cfg map[string]interface{}, key, fallback string) string {
	parts := splitKey(key)
	cur := cfg
	for i, p := range parts {
		val, ok := cur[p]
		if !ok {
			return fallback
		}
		if i == len(parts)-1 {
			if s, ok := val.(string); ok {
				return s
			}
			return fallback
		}
		sub, ok := val.(map[string]interface{})
		if !ok {
			return fallback
		}
		cur = sub
	}
	return fallback
}

func splitKey(key string) []string {
	var parts []string
	start := 0
	for i := 0; i < len(key); i++ {
		if key[i] == '.' {
			parts = append(parts, key[start:i])
			start = i + 1
		}
	}
	return append(parts, key[start:])
}

// CalcUpstreamCost 计算本次请求需要支付给上游供应商的进价成本（预估值）。
//
// BillingConfig 中的进价字段（与售价字段同结构，以 _cost_ 代替 _price_）：
//   - token 类型：input_cost_per_1m_tokens、output_cost_per_1m_tokens
//   - image 类型：base_cost（替代 base_price）
//   - video/audio 类型：cost_per_second（替代 price_per_second）
//   - count 类型：cost_per_call（替代 price_per_call）
//   - custom 类型：不支持，返回 0
//
// 若渠道未配置进价字段，则进价默认为 0（即成本未知）。
func CalcUpstreamCost(ch *model.Channel, req map[string]interface{}) (int64, error) {
	return CalcUpstreamCostWithTier(ch, req, TierStandard)
}

func CalcUpstreamCostWithTier(ch *model.Channel, req map[string]interface{}, tier string) (int64, error) {
	cfg := ChannelContextConfig(ch)
	if NormalizeTier(tier) == TierFast {
		cfg = applyFastRatio(cfg, costRatioKeys)
	}
	data := map[string]map[string]interface{}{"request": req}

	switch ch.BillingType {
	case "token":
		inputHold, outputHold, err := calcUpstreamToken(cfg, data)
		return inputHold + outputHold, err
	case "image":
		return calcUpstreamImage(cfg, data)
	case "video":
		return calcUpstreamVideo(cfg, data)
	case "audio":
		return calcUpstreamAudio(cfg, data)
	case "count":
		return getInt64Val(cfg, "cost_per_call"), nil
	case "custom":
		return 0, nil
	default:
		return 0, nil
	}
}

// CalcActualUpstreamCost 根据响应中的实际用量计算上游真实进价成本（仅用于 token 类型结算）。
// 与 CalcActualCost 逻辑相同，但使用 *_cost_* 进价字段。
func CalcActualUpstreamCost(ch *model.Channel, req, resp map[string]interface{}) (int64, error) {
	return CalcActualUpstreamCostWithTier(ch, req, resp, TierStandard)
}

func CalcActualUpstreamCostWithTier(ch *model.Channel, req, resp map[string]interface{}, tier string) (int64, error) {
	if ch.BillingType != "token" {
		return 0, nil
	}
	cfg := ChannelContextConfig(ch)
	if NormalizeTier(tier) == TierFast {
		cfg = applyFastRatio(cfg, costRatioKeys)
	}
	if getBool(cfg, "gpt_context_pricing") {
		return calcGPTContextCost(cfg, resp, true)
	}
	data := map[string]map[string]interface{}{"request": req, "response": resp}

	outputCostPer1m := getInt64Val(cfg, "output_cost_per_1m_tokens")
	inputCostPer1m := getInt64Val(cfg, "input_cost_per_1m_tokens")

	outputPath := getStr(cfg, "metric_paths.output_tokens", "response.usage.completion_tokens")
	outputTokens, _ := getInt64FromData(data, outputPath)
	outputCost := int64(math.Ceil(float64(outputTokens) * float64(outputCostPer1m) / 1000000))

	proto := ch.Protocol
	if proto == "" {
		proto = "openai"
	}
	pricingModel := modelNameForPricing(ch, req)
	openaiStyleCache := proto == "openai" || proto == "gemini" || proto == "responses"

	// 缓存 token 进价（与售价逻辑相同，字段名用 _cost_ 替代 _price_）
	cacheCreateCostPer1m := getInt64Val(cfg, "cache_creation_cost_per_1m_tokens")
	if cacheCreateCostPer1m == 0 && inputCostPer1m > 0 {
		cacheCreateCostPer1m = int64(math.Ceil(float64(inputCostPer1m) * 1.25))
	}
	cacheReadCostPer1m := getInt64Val(cfg, "cache_read_cost_per_1m_tokens")
	if cacheReadCostPer1m == 0 && inputCostPer1m > 0 {
		cacheReadRatio := defaultCacheReadRatio(proto, pricingModel)
		cacheReadCostPer1m = int64(math.Ceil(float64(inputCostPer1m) * cacheReadRatio))
	}
	cacheCreateTokens, _ := getInt64FromData(data, "response.usage.cache_creation_tokens")
	cacheReadTokens, _ := getInt64FromData(data, "response.usage.cache_read_tokens")
	cacheCost := int64(math.Ceil(float64(cacheCreateTokens)*float64(cacheCreateCostPer1m)/1000000)) +
		int64(math.Ceil(float64(cacheReadTokens)*float64(cacheReadCostPer1m)/1000000))

	calcInputCost := func(inputTokens int64) int64 {
		base := inputTokens
		if openaiStyleCache && cacheReadTokens > 0 {
			base -= cacheReadTokens
			if base < 0 {
				base = 0
			}
		}
		return int64(math.Ceil(float64(base) * float64(inputCostPer1m) / 1000000))
	}

	if !getBool(cfg, "input_from_response") {
		inputPath := getStr(cfg, "metric_paths.input_tokens", "request.input_tokens")
		inputTokens, err := getInt64FromData(data, inputPath)
		if err != nil {
			// 请求中不含精确 token 数时，尝试从响应 usage 读取实际值（与 CalcActualCostForUser 一致）
			if respTokens, respErr := getInt64FromData(data, "response.usage.prompt_tokens"); respErr == nil && respTokens > 0 {
				inputTokens = respTokens
			} else {
				inputTokens = estimateTokensFromMessages(req)
			}
		}
		return calcInputCost(inputTokens) + outputCost + cacheCost, nil
	}

	inputPath := getStr(cfg, "metric_paths.input_tokens", "response.usage.prompt_tokens")
	inputTokens, _ := getInt64FromData(data, inputPath)
	return calcInputCost(inputTokens) + outputCost + cacheCost, nil
}

func calcUpstreamToken(cfg map[string]interface{}, data map[string]map[string]interface{}) (int64, int64, error) {
	inputCostPer1m := getInt64Val(cfg, "input_cost_per_1m_tokens")

	// 输出进价也不预扣，与 calcToken 保持一致
	if getBool(cfg, "input_from_response") {
		inputEst := estimateTokensFromMessages(data["request"])
		inputCostPer1m = getInt64Val(ContextPricingConfig(cfg, inputEst), "input_cost_per_1m_tokens")
		inputHold := int64(math.Ceil(float64(inputEst) * float64(inputCostPer1m) / 1000000))
		return inputHold, 0, nil
	}

	inputPath := getStr(cfg, "metric_paths.input_tokens", "request.input_tokens")
	inputTokens, err := getInt64FromData(data, inputPath)
	if err != nil {
		inputTokens = estimateTokensFromMessages(data["request"])
	}
	inputCostPer1m = getInt64Val(ContextPricingConfig(cfg, inputTokens), "input_cost_per_1m_tokens")
	inputCost := int64(math.Ceil(float64(inputTokens) * float64(inputCostPer1m) / 1000000))
	return inputCost, 0, nil
}

func calcUpstreamImage(cfg map[string]interface{}, data map[string]map[string]interface{}) (int64, error) {
	sizePath := getStr(cfg, "metric_paths.size", "request.size")
	countPath := getStr(cfg, "metric_paths.count", "request.n")

	sizeStr := getStrFromData(data, sizePath)
	count, err := getInt64FromData(data, countPath)
	if err != nil || count == 0 {
		count = 1
	}

	// 模式一：size_costs 映射表（按档位直接定进价）
	if sizeCostsRaw, ok := cfg["size_costs"]; ok {
		b, _ := json.Marshal(sizeCostsRaw)
		var sizeCosts map[string]int64
		if json.Unmarshal(b, &sizeCosts) == nil {
			sizeKey := strings.ToLower(strings.TrimSpace(sizeStr))
			if cost, found := sizeCosts[sizeKey]; found {
				return cost * count, nil
			}
			if def := getInt64Val(cfg, "default_size_cost"); def > 0 {
				return def * count, nil
			}
			var maxCost int64
			for _, p := range sizeCosts {
				if p > maxCost {
					maxCost = p
				}
			}
			return maxCost * count, nil
		}
	}

	// 模式二：base_cost + resolution_tiers（原有逻辑）
	ratioPath := getStr(cfg, "metric_paths.aspect_ratio", "request.aspect_ratio")
	ratioStr := getStrFromData(data, ratioPath)
	pixels := ParseSizeToPixels(sizeStr, ratioStr)
	multiplier := resolutionMultiplier(cfg, pixels)
	baseCost := getInt64Val(cfg, "base_cost")
	return int64(float64(baseCost) * multiplier * float64(count)), nil
}

func calcUpstreamVideo(cfg map[string]interface{}, data map[string]map[string]interface{}) (int64, error) {
	sizePath := getStr(cfg, "metric_paths.size", "request.size")
	ratioPath := getStr(cfg, "metric_paths.aspect_ratio", "request.aspect_ratio")
	durPath := getStr(cfg, "metric_paths.duration", "request.duration")

	sizeStr := getStrFromData(data, sizePath)
	ratioStr := getStrFromData(data, ratioPath)
	duration, _ := getInt64FromData(data, durPath)

	pixels := ParseSizeToPixels(sizeStr, ratioStr)
	multiplier := resolutionMultiplier(cfg, pixels)
	costPerSec := getInt64Val(cfg, "cost_per_second")
	return int64(float64(costPerSec) * float64(duration) * multiplier), nil
}

func calcUpstreamAudio(cfg map[string]interface{}, data map[string]map[string]interface{}) (int64, error) {
	durPath := getStr(cfg, "metric_paths.duration", "request.duration")
	duration, _ := getInt64FromData(data, durPath)
	costPerSec := getInt64Val(cfg, "cost_per_second")
	return costPerSec * duration, nil
}
