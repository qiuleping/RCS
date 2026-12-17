package api

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/qiuleping/RCS/internal/platform/httpx"
)

func decodeLoose(r *http.Request, dst any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 20<<20))
	if err := dec.Decode(dst); err != nil {
		return httpx.BadRequest("请求体不是合法 JSON: " + err.Error())
	}
	return nil
}

// failDetail 输出带 detail 的错误（契约 7.2：校验清单/当前版本等结构化信息）。
func failDetail(w http.ResponseWriter, r *http.Request, status int, code, message string, detail any) {
	httpx.Fail(w, r, &httpx.APIError{Status: status, Code: code, Message: message, Detail: detail})
}

func queryList(r *http.Request, key string) []string {
	var out []string
	for _, v := range r.URL.Query()[key] {
		for _, part := range strings.Split(v, ",") {
			if p := strings.TrimSpace(part); p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

func queryInt(r *http.Request, key string, def int) int {
	if v := r.URL.Query().Get(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

func queryTime(r *http.Request, key string) time.Time {
	v := r.URL.Query().Get(key)
	if v == "" {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, v, time.Local); err == nil {
			return t
		}
	}
	return time.Time{}
}
