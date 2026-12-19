package assembly

import (
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/manifest"
)

const replyJob = `jobs:
 - {name: Decide, intervalSeconds: 1, timeoutSeconds: 3, backoffSeconds: 1, maxAttempts: 3}
`

func replyAPI() string {
	return strings.NewReplacer("code: query.code", "command_id: body.command_id", "inbox: catalog.item.create.v1", "awaitJob: Decide\n    rules: {command_id: {format: uuid}, title: {max_length: 8}}").Replace(ops + readOp + writeOp + typedRoutes)
}

func TestAwaitJobDeclaration(t *testing.T) {
	p, e := manifest.ParseV2([]byte(tenantProject + replyJob))
	if e != nil {
		t.Fatal(e)
	}
	api := replyAPI()
	if _, e = Render(p, []byte(api)); e != nil {
		t.Fatal(e)
	}
	for _, change := range [][2]string{{"Decide", "Missing"}, {"format: uuid", "format: uuid, optional: true"}, {"format: uuid", "max_length: 20"}, {"command_id: body.command_id", "command_id: query.command_id"}, {"awaitJob: Decide", "awaitJob: Decide\n    snapshot: {value: string}"}, {"awaitJob: Decide", "awaitJob: Decide\n    inbox: catalog.item.create.v1"}, {"action: read", "action: read\n    awaitJob: Decide"}} {
		if _, e = Render(p, []byte(strings.Replace(api, change[0], change[1], 1))); e == nil {
			t.Fatalf("accepted %v", change)
		}
	}
	for _, src := range []string{typedProject + replyJob, tenantProject} {
		p, e := manifest.ParseV2([]byte(src))
		if e != nil {
			t.Fatal(e)
		}
		if _, e = Render(p, []byte(api)); e == nil {
			t.Fatal("missing job or tenant accepted")
		}
	}
}

func TestAwaitJobGeneratedService(t *testing.T) {
	files := typedFixture(t)
	files[declaration] = tenantProject + replyJob
	files[APIFile] = replyAPI()
	delete(files, "catalog_test.go")
	const ports = "internal/module/ports.go"
	files[ports] = strings.Replace(files[ports], "type Options struct{", "type Options struct{LockPool *pgxpool.Pool;", 1)
	const logic = "internal/catalog/logic.go"
	files[logic] = strings.Split(files[logic], "func createItem(")[0] + `
 func createItem(_ context.Context,_ CommandScope,in CreateItemInput)(string,error){return in.ID,nil}
 func(*Service)NextDecide(context.Context)(*JobWork,error){return nil,nil}
 func(s *Service)loadCreateItemWork(ctx context.Context,key string)(*JobWork,error){return s.load(ctx,key),nil}
 func(s *Service)readCreateItemResult(ctx context.Context,key string)(CreateItemOutput,error){return CreateItemOutput{ID:key,Title:s.result},nil}
 `
	files[logic] = strings.Replace(files[logic], "type state struct{}", "type state struct{load func(context.Context,string)*JobWork; result string}", 1)
	files["internal/catalog/decision_test.go"] = `package catalog
 import ("context";"testing";"errors";"time";"github.com/forgeplex/appkit/job";"github.com/forgeplex/appkit";"github.com/forgeplex/appkit/callctx";"github.com/forgeplex/appkit/tx")
 func TestDecision(t *testing.T){
 ctx:=appkit.WithActor(callctx.With(t.Context(),callctx.Meta{TenantID:"tenant"}),appkit.Actor{TenantID:"tenant",UserID:"actor",Perms:[]string{"catalog:create"}})
 const id="0194f3a8-7d21-7000-8b21-1a9e0f204111"
 in:=CreateItemInput{ID:"row",CommandID:id,Title:"new"}
 for _,mode:=range []string{"ok","invalid-key","rollback","other","checking","unknown","cas","worker-first","lost","invalid-output","canceled","retry","complete"}{
 t.Run(mode,func(t *testing.T){
  ctx,cancel:=context.WithCancel(ctx);defer cancel()
  var calls,loads,writes,workerCalls,conflicts int
  var committed bool
  sentinel:=errors.New("storage unavailable")
  state:=JobExecution{Key:"row",Phase:JobReady}
  switch mode{case "checking":state.Phase=JobChecking;state.Attempts=1;case "other":state.Key="other";case "retry":state.Attempts=1;case "complete":state.Phase=JobComplete}
  svc:=new(Service)
  svc.result="approved"
  if mode=="invalid-output"{svc.result="too long for the contract"}
  svc.BindWrites(func(ctx context.Context,fn func(context.Context,Writes)error)error{
    writes++
    if e:=fn(tx.With(ctx,new(int)),nil);e!=nil{return e}
    if mode=="rollback"{return sentinel}
    committed=true
    if mode=="canceled"{cancel()}
    return nil
  })
  svc.load=func(ctx context.Context,key string)*JobWork{
   loads++
   if tx.HasTx(ctx)||!committed||key!="row"{t.Fatal("load outside committed scope")}
   snapshot:=state
   if mode=="worker-first"&&loads==1 {
     // Both replicas read the same Ready revision. The worker completes
     // before the request can persist its claim against that revision.
     worker:=job.Policy{Timeout:time.Second,Backoff:time.Second,MaxAttempts:2,
       Save:func(_ context.Context,next JobExecution,rev int64)error{
         if state.Revision!=rev{return sentinel}
         state=next
         return nil
       },
       Dispatch:func(context.Context,string)JobVerdict{workerCalls++;return JobSucceeded},
       Verify:func(context.Context,string)JobVerdict{t.Fatal("worker verified a fresh job");return JobUnknown},
     }
     if e:=worker.Advance(ctx,snapshot,time.Now());e!=nil{t.Fatal(e)}
   }
   return &JobWork{Execution:snapshot,Save:func(_ context.Context,next JobExecution,rev int64)error{
    if mode=="cas"||mode=="lost"&&next.Phase==JobComplete{return sentinel}
    if state.Revision!=rev{conflicts++;return sentinel}
    state=next;return nil
   },Verify:func(context.Context,string)JobVerdict{t.Fatal("HTTP attempted recovery");return JobUnknown},
   Dispatch:func(ctx context.Context,key string)JobVerdict{
     calls++
     if state.Phase!=JobChecking||!committed||tx.HasTx(ctx)||key!="row"{t.Fatal("unclaimed send")}
     if mode=="unknown"{return JobUnknown}
     return JobSucceeded
   }}
  }
  for _,bad:=range []context.Context{t.Context(),tx.WithReadAllTenants(ctx),tx.With(ctx,new(int))}{
   if _,e:=svc.CreateItem(bad,in);e==nil||writes!=0{t.Fatal("invalid scope")}
  }
  input:=in
  if mode=="invalid-key"{input.ID=" "}
  out,err:=svc.CreateItem(ctx,input)
  if mode=="ok"||mode=="complete"{
   if err!=nil||out.ID!="row"||out.Title!="approved"{t.Fatal("missing result",out,err)}
   again,e:=svc.CreateItem(ctx,input);if e!=nil||again!=out{t.Fatal("lost reply",e)}
  }else if err==nil||out!=(CreateItemOutput{}){t.Fatal("false success",out,err)}
  if mode=="rollback"||mode=="invalid-key"||mode=="canceled"{if loads!=0{t.Fatal("load on failure")}}
  want:=0
  switch mode{case "ok","unknown","lost","invalid-output":want=1}
  if mode=="worker-first"{
    if workerCalls!=1||conflicts!=1||state.Phase!=JobComplete||state.Revision!=2{t.Fatal("worker did not win",state,workerCalls,conflicts)}
    again,e:=svc.CreateItem(ctx,input)
    if e!=nil||again.Title!="approved"{t.Fatal("failed to read worker result",e)}
  }
  if calls!=want{t.Fatal("sends",calls,want,err)}
  if mode=="unknown"||mode=="lost"{if _,e:=svc.CreateItem(ctx,input);e==nil||calls!=1{t.Fatal("unverified resend")}}
 })
 }
 }
 `
	d := t.TempDir()
	for name, src := range files {
		write(t, d, name, []byte(src))
	}
	for _, check := range []bool{false, true} {
		if err := Generate(t.Context(), d, check); err != nil {
			t.Fatal(err)
		}
	}
	run(t, d, "test", "-mod=mod", "./...")
}
