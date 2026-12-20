package assembly

import (
	"context"
	"fmt"
	"go/format"
	"strings"

	"github.com/forgeplex/appkit/internal/gen"
	"github.com/forgeplex/appkit/internal/workspace"
)

// PlanAdd derives a use case from the resolved application. The user-owned
// pair is create-only and participates in the same plan as generated wiring.
func PlanAdd(ctx context.Context, dir, name string) (workspace.Plan, error) {
	if !gen.ValidOperationName(name) {
		return workspace.Plan{}, fmt.Errorf("需要契约操作名")
	}
	return inspectPlan(ctx, dir, false, name)
}

func (u UseCase) Base(domain string) string {
	return "internal/" + domain + "/usecase_" + strings.ToLower(u.Name)
}

func starter(o operation, domain string) ([]workspace.Change, error) {
	base := UseCase{Name: o.Name, Write: o.Write()}.Base(domain)
	var src strings.Builder
	fmt.Fprintf(&src, "package %s\nimport \"errors\"\n", domain)
	if !o.Intake() {
		src.WriteString("import \"context\"\n")
	}
	if o.Declaration != nil || o.ReplayWrite() || o.Dispatch() {
		if o.LookupTenant() {
			fmt.Fprintf(&src, "func(s *Service) Authorize%[1]s(ctx context.Context,in %[1]sInput)(string,error){return \"\",errors.New(\"implement %[1]s ownership check\")}\n", o.Name)
		} else {
			fmt.Fprintf(&src, "func(s *Service) Authorize%[1]s(ctx context.Context,in %[1]sInput)error{return errors.New(\"implement %[1]s authorization\")}\n", o.Name)
		}
	}
	if o.Intake() {
		fmt.Fprintf(&src, "func %s(in %sInput)(%sInput,error){return %sInput{},errors.New(\"implement %s\")}\n", o.Command(), o.Name, o.Name, o.Name, o.Name)
	} else if o.Redemption() {
		fmt.Fprintf(&src, "type %[1]sGrant struct{}\nfunc(s *Service)resolve%[2]sGrant(ctx context.Context,token string)(*%[1]sGrant,error){return nil,errors.New(\"implement grant resolution\")}\nfunc(s *Service)%[1]s(ctx context.Context,grant *%[1]sGrant,in %[2]sInput)", o.Command(), o.Name)
	} else if o.Write() {
		if o.Guarded {
			fmt.Fprintf(&src, "func(s *Service) guard%[1]s(ctx context.Context,in %[1]sInput,apply func()error)error{return errors.New(\"implement %[1]s guard\")}\n", o.Name)
		}
		extra := ""
		if len(o.Snapshot) > 0 {
			fmt.Fprintf(&src, "func(s *Service) load%[1]sSnapshot(ctx context.Context,in %[1]sInput)(%[2]sSnapshot,error){return %[2]sSnapshot{},errors.New(\"implement %[1]s snapshot\")}\n", o.Name, o.Command())
			extra = ",snapshot " + o.Command() + "Snapshot"
		}
		fmt.Fprintf(&src, "func %s(ctx context.Context,w %s,in %sInput%s)", o.Command(), o.CommandScope(), o.Name, extra)
	} else {
		fmt.Fprintf(&src, "func (s *Service) %s(ctx context.Context,in %sInput)", o.Command(), o.Name)
	}
	if o.AwaitJob != "" {
		fmt.Fprintf(&src, `(string,error){return "",errors.New("implement %[1]s admission")}
 func(s *Service)load%[1]sWork(ctx context.Context,key string)(*JobWork,error){return nil,errors.New("implement %[1]s job lookup")}
 func(s *Service)read%[1]sResult(ctx context.Context,key string)(%[1]sOutput,error){return %[1]sOutput{},errors.New("implement %[1]s result")}
 `, o.Name)
	} else if !o.Intake() {
		fmt.Fprintf(&src, "(%[1]sOutput,error){return %[1]sOutput{},errors.New(\"implement %[1]s\")}\n", o.Name)
	}
	impl, err := format.Source([]byte(src.String()))
	if err != nil {
		return nil, err
	}
	test, err := format.Source([]byte(fmt.Sprintf("package %s\nimport \"testing\"\nfunc Test%s(t *testing.T){t.Fatal(\"replace with a business assertion\")}\n", domain, o.Name)))
	if err != nil {
		return nil, err
	}
	return []workspace.Change{{Path: base + ".go", Operation: workspace.OperationCreate, Mode: 0644, Content: impl}, {Path: base + "_test.go", Operation: workspace.OperationCreate, Mode: 0644, Content: test}}, nil
}
