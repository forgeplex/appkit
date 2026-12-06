// 指标包：只处理延迟、速率、分位数，不是金额。
// 无 want 注释 = 预期零报告（由 -skip 排除）。
package metrics

type Latency struct {
	P50Ms float64
	P95Ms float64
	RPS   float64
}

func Observe(v float64) {}

func Track(rate float64) float64 { return rate * 2 }
