package appkit

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/forgeplex/appkit/health"
)

// TestRegistryFreezeRejectsWrites 锁住并发契约的守卫半边：装配完成（frozen）
// 之后的一切写入都必须 panic，而不是留下一个未来某个运行期 goroutine 才会
// 触发的 data race。
func TestRegistryFreezeRejectsWrites(t *testing.T) {
	reg := newRegistry()
	reg.current = "unit"
	reg.frozen = true

	ops := map[string]func(){
		"Provide":       func() { Provide(reg, func(*Registry) (greeter, error) { return nil, nil }) },
		"ProvideNamed":  func() { ProvideNamed[greeter](reg, "x", func(*Registry) (greeter, error) { return nil, nil }) },
		"MountPublic":   func() { reg.MountPublic("/x", http.NotFoundHandler()) },
		"Setup":         func() { reg.Setup(func(context.Context) error { return nil }) },
		"Migrations":    func() { reg.Migrations("schema", nil) },
		"Consumer":      func() { reg.Consumer("topic", func(context.Context, Event) error { return nil }) },
		"NamedConsumer": func() { reg.NamedConsumer("n", "topic", func(context.Context, Event) error { return nil }) },
		"Health":        func() { reg.Health("h", health.CheckFunc(func(context.Context) error { return nil })) },
		"OnStart":       func() { reg.OnStart(StageWorker, func(context.Context) error { return nil }) },
		"OnStop":        func() { reg.OnStop(func(context.Context) error { return nil }) },
		"Require":       func() { reg.Require("some.code", http.NotFoundHandler()) },
	}
	for name, op := range ops {
		func() {
			defer func() {
				if p := recover(); p == nil {
					t.Errorf("%s：装配完成后的写入应 panic，实际静默通过", name)
				}
			}()
			op()
		}()
	}
}

// TestRegistryFreezeReadsAndLazyReject 锁住契约的读半边：冻结后 Resolve
// 已实例化的绑定仍然安全；对尚未实例化的绑定返回错误（而不是静默构造——
// 那会在运行期写 Registry）。
func TestRegistryFreezeReadsAndLazyReject(t *testing.T) {
	reg := newRegistry()
	ProvideValue[greeter](reg, localGreeter{from: "frozen"})
	lazyCalls := 0
	Provide(reg, func(*Registry) (io.Closer, error) {
		lazyCalls++
		return nil, nil
	})
	// 先实例化 greeter，再冻结——模拟装配完成后的状态。
	_ = MustResolve[greeter](reg)
	reg.frozen = true

	if got := MustResolve[greeter](reg).Greet(); got != "hello from frozen" {
		t.Fatalf("冻结后读取已实例化绑定失败: %q", got)
	}
	if _, err := Resolve[io.Closer](reg); err == nil || !strings.Contains(err.Error(), "只读") {
		t.Fatalf("冻结后惰性解析未实例化绑定应报错，实际: %v", err)
	}
	if lazyCalls != 0 {
		t.Fatalf("冻结后被拒绝的解析不应执行构造函数，实际执行 %d 次", lazyCalls)
	}
}

// TestRegistryFrozenDuringRun 是端到端验证：应用运行期（Worker 内）读取
// 已实例化依赖正常；对只有 Remote 绑定、从未被消费的类型发起 Resolve，
// 得到「只读」错误而不是运行期静默构造远程客户端。
func TestRegistryFrozenDuringRun(t *testing.T) {
	type lateOnly struct{}

	ready := make(chan struct{})
	probed := make(chan struct{})
	result := make(chan error, 1)
	reg := (*Registry)(nil)
	m := &testModule{name: "frozen", register: func(r *Registry) error {
		reg = r
		ProvideValue[greeter](r, localGreeter{from: "run"})
		r.Worker("probe", func(ctx context.Context) error {
			if got := MustResolve[greeter](reg).Greet(); got != "hello from run" {
				result <- errors.New("运行期读取已实例化依赖失败: " + got)
				close(probed)
				return nil
			}
			_, err := Resolve[lateOnly](reg)
			result <- err
			close(probed)
			return nil
		})
		return nil
	}}

	// The worker may finish before StageServer. Cancel only once both the
	// registry probe and listener startup have completed.
	app := newTestApp([]Module{m, gateModule(ready)}, HTTPAddr("127.0.0.1:0"), ShutdownTimeout(2*time.Second),
		Remote[lateOnly](func(*Registry) (lateOnly, error) {
			result <- errors.New("Remote 构造函数不应在运行期执行")
			return lateOnly{}, nil
		}))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- app.Run(ctx) }()

	select {
	case <-ready:
	case <-time.After(3 * time.Second):
		t.Fatal("启动超时")
	}
	select {
	case <-probed:
	case <-time.After(3 * time.Second):
		t.Fatal("等待 Registry 读取超时")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run 返回错误: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("关停超时")
	}

	if err := <-result; err == nil || !strings.Contains(err.Error(), "只读") {
		t.Fatalf("运行期解析未实例化的 Remote 绑定应报只读错误，实际: %v", err)
	}
}
