package appkit_test

import (
	"os"
	"strings"
	"testing"
)

// TestRootModuleExcludesBrokerDrivers 守住「事件总线驱动不进 appkit 主模块」。
//
// appkit 经 MVS 给全部域仓库定依赖下限：一旦 nats.go / Kafka 客户端出现在
// 根 go.mod，每个域仓库都会背上它，哪怕根本不连消息中间件。驱动因此住在
// 独立仓库 github.com/forgeplex/bus，按已发布版本引用。
//
// 这条护栏同时挡住「图省事把驱动搬回来」和「某个间接依赖把 broker 客户端
// 拖进主模块」——两者都会让只需要 DirectBus 的仓库被迫升级中间件依赖。
func TestRootModuleExcludesBrokerDrivers(t *testing.T) {
	data, err := os.ReadFile("go.mod")
	if err != nil {
		t.Fatal(err)
	}
	drivers := []string{
		"github.com/nats-io/",
		"github.com/segmentio/kafka-go",
		"github.com/confluentinc/",
		"github.com/IBM/sarama",
		"github.com/twmb/franz-go",
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "//") {
			continue
		}
		for _, driver := range drivers {
			if strings.Contains(line, driver) {
				t.Errorf("appkit 主模块不得依赖事件总线驱动 %q（%s）：驱动住在 github.com/forgeplex/bus，按已发布版本引用（DESIGN §7）", driver, line)
			}
		}
	}
}
