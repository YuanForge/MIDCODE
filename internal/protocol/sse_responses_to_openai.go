package protocol

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
)

type responsesToOpenAISSE struct {
	lastEvent  string
	respID     string
	model      string
	doneSent   bool
	roleSent   bool
	calls      map[int]map[string]interface{}
	incomplete bool
}

func (r *responsesToOpenAISSE) Convert(line string) []string {
	if line == "" || r.doneSent {
		return nil
	}
	if strings.HasPrefix(line, "event: ") {
		r.lastEvent = strings.TrimPrefix(line, "event: ")
		return nil
	}
	if !strings.HasPrefix(line, "data:") {
		return nil
	}

	payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
	var chunk map[string]interface{}
	if json.Unmarshal([]byte(payload), &chunk) != nil {
		return nil
	}

	if evType, _ := chunk["type"].(string); evType != "" {
		r.lastEvent = evType
	}

	if responseObj, ok := chunk["response"].(map[string]interface{}); ok {
		if id, ok := responseObj["id"].(string); ok && id != "" {
			r.respID = id
		}
		if m, ok := responseObj["model"].(string); ok && m != "" {
			r.model = m
		}
	}

	switch r.lastEvent {
	case "response.output_text.delta":
		delta, _ := chunk["delta"].(string)
		if delta == "" {
			return nil
		}
		if !r.roleSent {
			r.roleSent = true
			return r.emitDeltaWithRole(delta)
		}
		return r.emitDelta(delta)

	case "response.output_item.added", "response.output_item.done":
		item, _ := chunk["item"].(map[string]interface{})
		r.recordCall(intFromJSON(chunk["output_index"]), item)
	case "response.function_call_arguments.delta", "response.function_call_arguments.done":
		if item := r.calls[intFromJSON(chunk["output_index"])]; item != nil {
			if args, ok := chunk["arguments"].(string); ok {
				item["arguments"] = args
			} else if delta, ok := chunk["delta"].(string); ok {
				args, _ := item["arguments"].(string)
				item["arguments"] = args + delta
			}
		}
	case "response.completed", "response.incomplete":
		if r.doneSent {
			return nil
		}
		r.doneSent = true

		prompt := int64(0)
		completion := int64(0)
		if responseObj, ok := chunk["response"].(map[string]interface{}); ok {
			r.incomplete = r.lastEvent == "response.incomplete" || responseObj["status"] == "incomplete"
			output, _ := responseObj["output"].([]interface{})
			for idx, raw := range output {
				item, _ := raw.(map[string]interface{})
				r.recordCall(idx, item)
			}
			if usg, ok := responseObj["usage"].(map[string]interface{}); ok {
				if n, _ := usg["input_tokens"].(float64); n > 0 {
					prompt = int64(n)
				}
				if n, _ := usg["output_tokens"].(float64); n > 0 {
					completion = int64(n)
				}
			}
		}

		return r.emitFinish(prompt, completion)
	}

	return nil
}

func (r *responsesToOpenAISSE) Flush() []string {
	if r.doneSent {
		return nil
	}
	r.doneSent = true
	return []string{"data: [DONE]", ""}
}

func (r *responsesToOpenAISSE) emitDeltaWithRole(delta string) []string {
	out := map[string]interface{}{
		"id":     r.chunkID(),
		"object": "chat.completion.chunk",
		"model":  r.model,
		"choices": []interface{}{map[string]interface{}{
			"index": 0,
			"delta": map[string]interface{}{
				"role":    "assistant",
				"content": delta,
			},
			"finish_reason": nil,
		}},
	}
	b, _ := json.Marshal(out)
	return []string{"data: " + string(b), ""}
}

func (r *responsesToOpenAISSE) emitDelta(delta string) []string {
	out := map[string]interface{}{
		"id":     r.chunkID(),
		"object": "chat.completion.chunk",
		"model":  r.model,
		"choices": []interface{}{map[string]interface{}{
			"index":         0,
			"delta":         map[string]interface{}{"content": delta},
			"finish_reason": nil,
		}},
	}
	b, _ := json.Marshal(out)
	return []string{"data: " + string(b), ""}
}

// A call can appear in deltas, output_item.done and the final response.
// Preserve partial arguments and emit each call once in output order.
func (r *responsesToOpenAISSE) recordCall(idx int, item map[string]interface{}) {
	if item["type"] != "function_call" {
		return
	}
	if r.calls == nil {
		r.calls = make(map[int]map[string]interface{})
	}
	if old := r.calls[idx]; old != nil {
		for _, k := range []string{"name", "call_id", "arguments"} {
			if s, _ := item[k].(string); s == "" {
				item[k] = old[k]
			}
		}
	}
	r.calls[idx] = item
}

func (r *responsesToOpenAISSE) emitFinish(prompt, completion int64) []string {
	delta := map[string]interface{}{}
	finish := "stop"
	if len(r.calls) > 0 {
		var calls []interface{}
		for _, idx := range slices.Sorted(maps.Keys(r.calls)) {
			call := responseToolCall(r.calls[idx])
			call["index"] = len(calls)
			calls = append(calls, call)
		}
		delta["tool_calls"] = calls
		finish = "tool_calls"
	}
	if r.incomplete {
		finish = "length"
	}
	out := map[string]interface{}{
		"id":     r.chunkID(),
		"object": "chat.completion.chunk",
		"model":  r.model,
		"choices": []interface{}{map[string]interface{}{
			"index":         0,
			"delta":         delta,
			"finish_reason": finish,
		}},
		"usage": map[string]interface{}{
			"prompt_tokens":     prompt,
			"completion_tokens": completion,
			"total_tokens":      prompt + completion,
		},
	}
	b, _ := json.Marshal(out)
	return []string{"data: " + string(b), "", "data: [DONE]", ""}
}

func (r *responsesToOpenAISSE) chunkID() string {
	if r.respID != "" {
		return r.respID
	}
	return "chatcmpl-" + newShortID()
}

// ─────────────────────────────────────────────
// OpenAI SSE → Claude SSE
// ─────────────────────────────────────────────
