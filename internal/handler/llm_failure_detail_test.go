package handler

import (
	"net/http"
	"testing"
)

func TestUpstreamFailureDetail(t *testing.T) {
	for _, c := range []struct{ body, summary string }{
		{"", "上游响应体为空"},
		{"<html><title>Origin timed out</title></html>", "Origin timed out"},
		{`{"error":{"code":"forbidden","message":"access denied"}}`, "access denied"},
		{`{"error":{"message":"Authorization: Bearer example"}}`, "敏感内容已省略"},
	} {
		d := upstreamFailureDetail(&http.Response{StatusCode: 403, Header: http.Header{"Cf-Ray": {"abc-123"}}}, []byte(c.body), 125)
		if d["summary"] != c.summary || d["ray_id"] != "abc-123" || d["elapsed_ms"] != int64(125) {
			t.Fatal(d)
		}
	}
}
