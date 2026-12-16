package apperr

import (
	"encoding/json"
	"maps"
	"net/http"
	"strconv"
	"time"
)

// Problem 是 RFC 9457 (application/problem+json) 响应体。
// code 是扩展成员，承载错误身份；跨网络重建后 apperr.Is 行为不变。
type Problem struct {
	Type    string         `json:"type,omitempty"`
	Title   string         `json:"title"`
	Status  int            `json:"status"`
	Detail  string         `json:"detail,omitempty"`
	Code    string         `json:"code"`
	Details map[string]any `json:"details,omitempty"`
}

// Problem 把错误转为 RFC 9457 形态。内部错误链（cause）不出现在结果里。
func (e *Error) Problem() Problem {
	return Problem{
		Title:   http.StatusText(e.status),
		Status:  e.status,
		Detail:  e.message,
		Code:    e.code,
		Details: maps.Clone(e.details),
	}
}

const retryAfterKey = "retry_after_seconds"

// WithRetryAfter 在 429 错误副本中记录等待时间，向上取整到秒。
// 非正时长清除该提示。其他 HTTP 状态保持原样。
func (e *Error) WithRetryAfter(delay time.Duration) *Error {
	if e.status != http.StatusTooManyRequests {
		return e
	}
	if delay <= 0 {
		c := e.clone()
		delete(c.details, retryAfterKey)
		return c
	}
	return e.WithDetail(retryAfterKey, int64((delay-1)/time.Second)+1)
}

func retryAfterSeconds(value any) int64 {
	// WithRetryAfter 写入 int64，通过 FromProblem 解码后为 float64。
	const maxSeconds = int64((1<<63-1)/time.Second) + 1
	switch n := value.(type) {
	case int64:
		if n > 0 && n <= maxSeconds {
			return n
		}
	case float64:
		if n > 0 && n <= float64(maxSeconds) && float64(int64(n)) == n {
			return int64(n)
		}
	}
	return 0
}

// WriteProblem 把 err 规范化后写为 problem+json 响应。
// 服务端出口统一走这里，保证响应形态唯一。
func WriteProblem(w http.ResponseWriter, err error) {
	p := From(err).Problem()
	w.Header().Set("Content-Type", "application/problem+json")
	if p.Status == http.StatusTooManyRequests && w.Header().Get("Retry-After") == "" {
		if seconds := retryAfterSeconds(p.Details[retryAfterKey]); seconds > 0 {
			w.Header().Set("Retry-After", strconv.FormatInt(seconds, 10))
		}
	}
	w.WriteHeader(p.Status)
	_ = json.NewEncoder(w).Encode(p)
}

// FromProblem 在客户端把 problem+json 响应体重建为 *Error。
// 解析失败时折叠为对应 HTTP 状态的 CodeInternal/CodeUnavailable。
func FromProblem(status int, body []byte) *Error {
	var p Problem
	if err := json.Unmarshal(body, &p); err != nil || p.Code == "" {
		code := CodeInternal
		if status >= 502 && status <= 504 {
			code = CodeUnavailable
		}
		return New(code, status, http.StatusText(status))
	}
	e := New(p.Code, statusOr(p.Status, status), p.Detail)
	e.details = maps.Clone(p.Details)
	return e
}

func statusOr(v, fallback int) int {
	if v != 0 {
		return v
	}
	return fallback
}
