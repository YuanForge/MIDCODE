package handler

import (
	"bytes"
	"encoding/json"
	"html"
	"net/http"
	"regexp"
	"strings"
	"unicode"

	"fanapi/internal/model"
)

var errorTitle = regexp.MustCompile(`(?is)<title(?:\s[^>]*)?>([^<>]{1,512})</title>`)
var diagnosticID = regexp.MustCompile(`^[a-zA-Z0-9_.:-]{1,128}$`)
var sensitiveDiagnostic = regexp.MustCompile(`(?i)(authorization|bearer\s|cookie|password|sk-[a-z0-9]|api[_ -]?key\s*[:=]|token\s*[:=]|prompt\s*[:=]|https?://[^ ]*\?)`)

func boundedDiagnostic(value string) string {
	if sensitiveDiagnostic.MatchString(value) {
		return "敏感内容已省略"
	}
	value = strings.Join(strings.FieldsFunc(value, unicode.IsSpace), " ")
	chars := []rune(value)
	if len(chars) > 256 {
		return string(chars[:256]) + "…"
	}
	return strings.ToValidUTF8(strings.ReplaceAll(value, "\x00", ""), "")
}

func upstreamFailureDetail(resp *http.Response, body []byte, elapsed int64) model.JSON {
	d := model.JSON{"stage": "上游 HTTP 响应", "elapsed_ms": elapsed, "upstream_status": resp.StatusCode}
	for key, header := range map[string]string{"trace_id": "X-Request-Id", "ray_id": "CF-Ray"} {
		if id := resp.Header.Get(header); diagnosticID.MatchString(id) && !sensitiveDiagnostic.MatchString(id) {
			d[key] = id
		}
	}
	var data struct {
		Message string
		Error   struct {
			Code    interface{}
			Message string
			Type    string
		}
	}
	switch {
	case len(bytes.TrimSpace(body)) == 0:
		d["summary"] = "上游响应体为空"
	case json.Unmarshal(body, &data) == nil:
		message := data.Error.Message
		if message == "" {
			message = data.Message
		}
		d["summary"] = "JSON 响应未提供错误消息"
		if message != "" {
			d["summary"] = boundedDiagnostic(message)
		}
		code, _ := data.Error.Code.(string)
		if code == "" {
			code = data.Error.Type
		}
		if diagnosticID.MatchString(code) {
			d["code"] = boundedDiagnostic(code)
		}
	default:
		d["summary"] = "上游返回非结构化错误"
		if m := errorTitle.FindSubmatch(body); len(m) > 1 {
			d["summary"] = boundedDiagnostic(html.UnescapeString(string(m[1])))
		}
	}
	return d
}
