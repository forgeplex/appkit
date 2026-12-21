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

// An ordinary JSON command must not need a dummy protocol adapter to await
// its own durable result. Exercise the generated service and command scope.
func TestAwaitJobOrdinaryDomain(t *testing.T) {
	dir := t.TempDir()
	base := typedFixture(t)
	for _, name := range []string{"go.mod", "db/migrations/0001_catalog.sql", "sqlc.yaml"} {
		write(t, dir, name, []byte(base[name]))
	}
	write(t, dir, declaration, []byte(project+"tenant: true\n"+replyJob))
	api := strings.TrimSuffix(replyAPI(), typedRoutes)
	write(t, dir, APIFile, []byte(api))
	write(t, dir, "internal/catalog/ordinary.go", []byte(`package catalog
import "context"
type Store interface{ Ping(context.Context) error; Load() *JobWork }
type Writes interface{}
func(*Service)AuthorizeCreateItem(context.Context,CreateItemInput)error{return nil}
func(*Service)getItem(context.Context,GetItemInput)(GetItemOutput,error){return GetItemOutput{},nil}
func createItem(_ context.Context,_ CommandScope,in CreateItemInput)(string,error){return in.ID,nil}
func(s *Service)NextDecide(context.Context)(*JobWork,error){return s.store.Load(),nil}
func(s *Service)loadCreateItemWork(_ context.Context,key string)(*JobWork,error){return s.store.Load(),nil}
func(s *Service)readCreateItemResult(_ context.Context,key string)(CreateItemOutput,error){return CreateItemOutput{ID:key,Title:"done"},nil}
`))
	write(t, dir, "internal/postgres/work.go", []byte(`package postgres
import "example.org/catalog/internal/catalog"
func(*Store)Load()*catalog.JobWork{return nil}
`))
	write(t, dir, "internal/catalog/ordinary_test.go", []byte(`package catalog
import (
 "context"
 "testing"
 "github.com/forgeplex/appkit"
 "github.com/forgeplex/appkit/callctx"
 "github.com/forgeplex/appkit/tx"
 "go.opentelemetry.io/otel"
 sdkmetric "go.opentelemetry.io/otel/sdk/metric"
 "go.opentelemetry.io/otel/sdk/metric/metricdata"
 "maps"
)
type memory struct{Store;work JobWork}
func(m *memory)Load()*JobWork{w:=m.work;return &w}
func TestFirstAttempt(t *testing.T){
 reader:=sdkmetric.NewManualReader()
 otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
 ctx:=appkit.WithActor(callctx.With(t.Context(),callctx.Meta{TenantID:"tenant"}),appkit.Actor{TenantID:"tenant",UserID:"actor",Perms:[]string{"catalog:create"}})
 var committed bool
 sends:=0
 m:=new(memory)
 m.work.Execution=JobExecution{Key:"row",Phase:JobReady}
 m.work.Save=func(_ context.Context,next JobExecution,rev int64)error{
  if !committed||rev!=m.work.Execution.Revision{t.Fatal("save before commit or stale revision")}
  m.work.Execution=next
  return nil
 }
 m.work.Dispatch=func(ctx context.Context,key string)JobVerdict{
  if tx.HasTx(ctx)||key!="row"||m.work.Execution.Phase!=JobChecking{t.Fatal("invalid dispatch")}
  sends++
  return JobSucceeded
 }
 m.work.Verify=func(context.Context,string)JobVerdict{t.Fatal("unexpected verification");return JobUnknown}
 s:=NewService(Dependencies{},m,func(ctx context.Context,fn func(context.Context,Writes)error)error{
  if err:=fn(tx.With(ctx,new(int)),nil);err!=nil{return err}
  committed=true
  return nil
 })
 for range 2{
  out,err:=s.CreateItem(ctx,CreateItemInput{ID:"row",Title:"item",CommandID:"11223344-5566-4788-99aa-bbccddeeff00"})
  if err!=nil||out.Title!="done"||sends!=1{t.Fatal(out,err,sends)}
 }
 // The second request only reads the persisted response. It must not add
 // another job step, even as a scheduler round or a terminal decision.
 var data metricdata.ResourceMetrics
 if err:=reader.Collect(ctx,&data);err!=nil{t.Fatal(err)}
 got:=map[string]int64{}
 for _,scope:=range data.ScopeMetrics{
  for _,m:=range scope.Metrics{
   if m.Name=="appkit.job.run.duration"{t.Fatal("unexpected scheduler run")}
   if m.Name!="appkit.job.execution"{continue}
   for _,pt:=range m.Data.(metricdata.Sum[int64]).DataPoints{
    source,_:=pt.Attributes.Value("appkit.job.source")
    stage,_:=pt.Attributes.Value("appkit.job.stage")
    outcome,_:=pt.Attributes.Value("appkit.outcome")
    if source.AsString()!="caller" || pt.Attributes.Len()!=3 {t.Fatal(pt.Attributes)}
    got[stage.AsString()+"/"+outcome.AsString()]+=pt.Value
   }
  }
 }
 if !maps.Equal(got,map[string]int64{"claim/checking":1,"dispatch/succeeded":1,"save/complete":1}){t.Fatal(got)}
}
`))
	for _, check := range []bool{false, true} {
		if err := Generate(t.Context(), dir, check); err != nil {
			t.Fatal(err)
		}
	}
	run(t, dir, "test", "-mod=mod", "./...")
}
