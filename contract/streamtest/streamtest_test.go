package streamtest_test

// streamtest 是公开的行为一致性套件，约束着 DESIGN §7 里「Local/SSE/WSS 共同
// 接收语义」的证据效力——套件自身必须先被验证：本文件用参考实现 OpenLocal
// 独立驱动 Verify/VerifyServer，保证套件回归会在本包测试中暴露，而不是只
// 依赖 contract 包的测试顺带覆盖。这同时是适配器作者的最小用法示例。

import (
	"context"
	"testing"
	"time"

	"github.com/forgeplex/appkit/contract"
	"github.com/forgeplex/appkit/contract/streamtest"
)

type echoRequest struct{ Sequence int }
type echoResponse struct{ Sequence int }

func TestVerifyAgainstLocalReference(t *testing.T) {
	streamtest.Verify(t,
		func(ctx context.Context, cfg contract.StreamConfig,
			handler contract.StreamHandler[echoRequest, echoResponse],
		) (contract.ClientStream[echoRequest, echoResponse], error) {
			return contract.OpenLocal(ctx, "selftest", "Echo", cfg, handler)
		},
		contract.StreamConfig{MaxDuration: 2 * time.Second, CloseTimeout: time.Second, QueueSize: 2},
		[]echoRequest{{Sequence: 1}, {Sequence: 2}},
		func(r echoRequest) echoResponse { return echoResponse{Sequence: r.Sequence} },
	)
}

func TestVerifyServerAgainstLocalReference(t *testing.T) {
	streamtest.VerifyServer(t,
		func(ctx context.Context, cfg contract.StreamConfig,
			produce func(context.Context, func(context.Context, string) error) error,
		) (contract.ServerStream[string], error) {
			return contract.OpenLocal[struct{}, string](ctx, "selftest", "Watch", cfg,
				func(ctx context.Context, peer contract.Stream[string, struct{}]) error {
					return produce(ctx, peer.Send)
				})
		},
		contract.StreamConfig{MaxDuration: 3 * time.Second, CloseTimeout: time.Second, QueueSize: 2},
		[]string{"a", "b"},
	)
}
