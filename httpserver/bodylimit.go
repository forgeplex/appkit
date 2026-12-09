package httpserver

import "net/http"

// MaxBodyBytes 限制单个 HTTP 请求体的最大读取字节数。
//
// 当 limit > 0 时：
//   - 若请求声明的 Content-Length 已超过 limit，立即返回 413 Request Entity Too Large，
//     不进入下游 handler；
//   - 否则用 http.MaxBytesReader 包装 r.Body，对分块传输（chunked）或未诚实声明长度的
//     请求体在读取阶段强制截断并返回 *http.MaxBytesError。
//
// 当 limit <= 0 时不施加限制（直接透传），方便配置驱动场景按 0 关闭。
func MaxBodyBytes(limit int64) func(http.Handler) http.Handler {
	if limit <= 0 {
		return func(next http.Handler) http.Handler {
			return next
		}
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.ContentLength > limit {
				w.WriteHeader(http.StatusRequestEntityTooLarge)
				return
			}
			if r.Body != nil {
				r.Body = http.MaxBytesReader(w, r.Body, limit)
			}
			next.ServeHTTP(w, r)
		})
	}
}
