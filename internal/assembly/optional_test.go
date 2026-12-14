package assembly

import (
	"strings"
	"testing"
)

// Compile the emitted handler, service, and SDK in the same application.
func TestOptionalProjection(t *testing.T) {
	dir := t.TempDir()
	files := typedFixture(t)
	files[APIFile] = strings.Replace(files[APIFile], typedRoutes, `  - name: ReadReview
    resource: catalog/v1/reviews
    action: read
    input: {id: path.id}
    output: [id, outcome]
    public: true
    rules:
      outcome: {optional: true, enum: [accepted]}
  - name: ListReviews
    resource: catalog/v1/reviews
    action: list
    input: {}
    output: [id, outcome]
    public: true
    rules:
      outcome: {optional: true, enum: [accepted]}
`+typedRoutes, 1)
	files["internal/catalog/logic.go"] += `
 func (*Service) readReview(_ context.Context,in ReadReviewInput)(ReadReviewOutput,error){
  out:=ReadReviewOutput{ID:in.ID}
  if in.ID!="pending"{out.Outcome=&in.ID}
  return out,nil
 }
 func (*Service) listReviews(context.Context,ListReviewsInput)(ListReviewsOutput,error){
  s:="accepted"
  return ListReviewsOutput{Items:[]ListReviewsRow{{ID:"one"},{ID:"two",Outcome:&s}}},nil
 }
 `
	files["catalog_test.go"] += `
 func TestOptional(t *testing.T){
  a:=appkit.New([]appkit.Module{Module(Options{Pool:new(pgxpool.Pool)})},
   appkit.ExposeOperations(appkit.OperationBinding{Operation:"catalog.ReadReview",Audience:"public"},appkit.OperationBinding{Operation:"catalog.ListReviews",Audience:"public"}),
   appkit.SkipMigrations(),appkit.Security(appkit.SecurityMixed))
  if err:=a.BuildHandlers(t.Context());err!=nil{t.Fatal(err)}
  for _,tc:=range []struct{path string;status int; count int}{
   {"/pending",200,0},{"/accepted",200,1},{"/bad",500,0},{"",200,1},
  }{
   w:=httptest.NewRecorder()
   a.Handler().ServeHTTP(w,httptest.NewRequest("GET","/catalog/v1/reviews"+tc.path,nil))
   body:=w.Body.String()
   if tc.path=="" && !strings.Contains(body,"\"data\":[{\"id\":\"one\"},{\"id\":\"two\",\"outcome\":\"accepted\"}]"){t.Fatalf("unexpected rows: %s",body)}
   if w.Code!=tc.status||strings.Count(body,"\"outcome\"")!=tc.count||strings.Count(body,"\"accepted\"")<tc.count{t.Fatalf("%s: %d %s",tc.path,w.Code,body)}
  }
 }
 `
	for name, data := range files {
		write(t, dir, name, []byte(data))
	}
	if err := Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "test", "-mod=mod", "./...")
}
