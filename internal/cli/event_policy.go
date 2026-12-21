package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"github.com/forgeplex/appkit/internal/viz"
	"github.com/forgeplex/appkit/internal/workspace"
)

// The policy is an explicit input. A project cannot enable, replace or
// relax a CI policy by adding a file to its own checkout.
func reportEventPolicy(out io.Writer, inventory viz.EventInventory, file string, machine bool, now time.Time) error {
	fail := func(err error) error {
		if !machine {
			return err
		}
		if err := json.NewEncoder(out).Encode(map[string]string{"error": err.Error()}); err != nil {
			return err
		}
		return &agentExit{code: 1}
	}
	data, st, err := workspace.ReadFile(filepath.Dir(file), filepath.Base(file), 1<<20)
	if err != nil || !st.Exists {
		return fail(fmt.Errorf("无法读取事件策略，请检查路径、大小及文件类型"))
	}
	findings, err := viz.CheckEventPolicy(inventory, data, now)
	if err != nil {
		return fail(err)
	}
	if machine {
		result := struct {
			Inventory viz.EventInventory `json:"inventory"`
			Findings  []viz.EventFinding `json:"findings"`
		}{inventory, findings}
		if err := json.NewEncoder(out).Encode(result); err != nil {
			return err
		}
	} else {
		if _, err := io.WriteString(out, inventory.Text()); err != nil {
			return err
		}
		for _, v := range findings {
			if _, err := fmt.Fprintf(out, "requirements[%d] %s target=%s topic=%s producer=%s (%s) subscriber=%s (%s) field=%s\n", v.Requirement, v.Kind, v.Target, v.Topic, v.Producer, v.From, v.Subscriber, v.To, v.Field); err != nil {
				return err
			}
		}
		if len(findings) == 0 {
			_, err := fmt.Fprintln(out, "已满足声明的静态消费要求，运行时注册和实际效果仍需独立验证。")
			return err
		}
	}
	if len(findings) > 0 {
		return &agentExit{code: 1}
	}
	return nil
}
